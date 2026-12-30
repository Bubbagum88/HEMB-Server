package web

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/changelock"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/selfupdate"
)

// The dashboard's Update HEMB button: the same update as `sudo hemb update` (internal/selfupdate), run in the
// background. The page restarts itself with the new build at the end, so the browser polls until the version
// it reads changes.

type hembUpdate struct {
	mu      sync.Mutex
	Running bool      `json:"running"`
	Done    bool      `json:"done"`
	Log     []string  `json:"log"`
	Error   string    `json:"error,omitempty"`
	Changed bool      `json:"changed"`
	New     string    `json:"new,omitempty"`
	Note    string    `json:"note,omitempty"`
	Started time.Time `json:"started"`
}

var hembUpdates hembUpdate // one per process: the page restarts after an update anyway

// updateRun is selfupdate.Update; tests replace it so they never build or restart anything.
var updateRun = selfupdate.Update

// exePath is the running program (tests replace it).
var exePath = func() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

// updateSource is where the button's update builds from: what the last update used, $HEMB_SRC or /opt/hemb.
func (s *Server) updateSource() string { return selfupdate.Source(s.statePath(), "") }

// canUpdate says whether the button can update HEMB here, and why not.
func (s *Server) canUpdate() (src string, ok bool, why string) {
	if can, why := canInstall(); !can {
		return "", false, why
	}
	src = s.updateSource()
	if src == "" {
		return "", false, "HEMB's source code isn't on this machine (looked at $HEMB_SRC and " + selfupdate.DefaultSource +
			"). Run sudo hemb update --src DIR once, or put a build from another computer in place with sudo hemb update --file PATH"
	}
	if selfupdate.FindGo() == "" {
		return src, false, "Go isn't installed here, so HEMB can't be built (docs/install-by-hand.md section 5b)"
	}
	return src, true, ""
}

func (s *Server) handleHEMBUpdate(w http.ResponseWriter, r *http.Request) {
	u := &hembUpdates
	if r.Method == http.MethodPost {
		var req struct {
			Force bool `json:"force"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req)
		if err := s.startHEMBUpdate(s.who(r), req.Force); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
	}
	src, ok, why := s.canUpdate()
	u.mu.Lock()
	defer u.mu.Unlock()
	writeJSON(w, map[string]any{"version": s.Version, "source": src, "can": ok, "why": why, "running": u.Running, "done": u.Done,
		"log": append([]string{}, u.Log...), "error": u.Error, "changed": u.Changed, "new": u.New, "note": u.Note})
}

// startHEMBUpdate starts the update in the background, under the change lock: an apply mustn't run while the
// program it runs in is swapped and restarted.
func (s *Server) startHEMBUpdate(who events.Who, force bool) error {
	src, ok, why := s.canUpdate()
	if !ok {
		return fmt.Errorf("can't update here: %s", why)
	}
	exe, err := exePath()
	if err != nil {
		return fmt.Errorf("can't tell where this program is: %v", err)
	}
	u := &hembUpdates
	u.mu.Lock()
	if u.Running {
		u.mu.Unlock()
		return nil
	}
	lock, err := changelock.Acquire(s.lockPath(), "the web page's update of HEMB")
	if changelock.IsBusy(err) {
		u.mu.Unlock()
		return err
	} else if err != nil {
		log.Printf("the change lock: %v (going on without it)", err)
	}
	u.Running, u.Done, u.Started, u.Log, u.Error, u.Changed, u.New, u.Note = true, false, time.Now(), []string{}, "", false, "", ""
	u.mu.Unlock()
	go func() {
		defer lock.Release()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
		defer cancel()
		say := func(line string) {
			u.mu.Lock()
			u.Log = append(u.Log, line)
			u.mu.Unlock()
		}
		state := s.statePath()
		o := selfupdate.Options{Exe: exe, Src: src, Current: s.Version, Force: force, Cache: selfupdate.CacheDir(state),
			LowRAM: s.Sys.RAMMB > 0 && s.Sys.RAMMB < 1536, Restart: true, NoWait: true}
		var res selfupdate.Result
		err := func() (err error) {
			defer func() { // a bug in an update mustn't take the page down with it
				if v := recover(); v != nil {
					err = fmt.Errorf("HEMB hit a bug while updating: %v", v)
				}
			}()
			res, err = updateRun(ctx, o, say)
			return err
		}()
		u.mu.Lock()
		defer u.mu.Unlock()
		u.Running, u.Done, u.Changed, u.New, u.Note = false, true, res.Changed, res.New, res.Note
		if err != nil {
			u.Error = err.Error()
			events.Record(who, events.Event{Kind: events.Job, Level: "failed", Text: "updating HEMB failed: " + err.Error()})
			return
		}
		_ = selfupdate.Remember(state, src)
		if res.Changed {
			events.Record(who, events.Event{Kind: events.Job, Level: "done", Text: "HEMB updated from " + res.Old + " to " + res.New})
		}
	}()
	return nil
}
