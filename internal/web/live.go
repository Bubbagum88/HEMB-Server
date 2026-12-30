package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/journal"
)

// Keeping the dashboard true: it says when its statuses were checked, hears at once when something changed, and a
// change made in a terminal is checked like one made here.

const (
	watchEvery = 3 * time.Second  // how often the config and the last job are looked at for a terminal's change
	liveEvery  = time.Second      // how often a connected page's news is looked for
	liveBeat   = 15 * time.Second // a sign of life, so the page can tell a quiet HEMB from one that's gone
	liveFor    = 10 * time.Minute // then the page connects again, which checks its sign-in again
)

// setChecking marks a check's start, with what the setup was then, and its end.
func (s *Server) setChecking(on bool, stamp string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checking = on
	if on {
		s.looked = stamp
	}
}

// changedSinceCheck: the setup was saved, or a job ran, after the last check looked.
func (s *Server) changedSinceCheck() bool {
	now := s.changeStamp()
	s.mu.Lock()
	defer s.mu.Unlock()
	return now != s.looked
}

// checkFailed keeps why a check gave no result; news is false when the last one failed the same way.
func (s *Server) checkFailed(why string) (news bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	news = s.checkErr != why
	s.checkErr = why
	return news
}

// checkView is how old the report is. The age is reckoned here: the browser's clock may be wrong. s.mu is held.
func (s *Server) checkView() map[string]any {
	m := map[string]any{"running": s.checking, "error": s.checkErr, "every_sec": int(s.every.Seconds())}
	if s.report != nil {
		m["at"], m["age_sec"] = s.report.Time, int(time.Since(s.report.Time).Seconds())
	}
	return m
}

func fileStamp(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return "-"
	}
	return fmt.Sprintf("%d.%d", st.ModTime().UnixNano(), st.Size())
}

// changeStamp differs after the setup was saved or a job ran, by any HEMB process on this machine.
func (s *Server) changeStamp() string {
	return fileStamp(s.ConfigPath) + " " + fileStamp(journal.Path(s.statePath()))
}

// jobRunning: a job is changing this home now, from this page or a terminal.
func (s *Server) jobRunning() bool {
	s.apply.mu.Lock()
	running := s.apply.Running
	s.apply.mu.Unlock()
	if running {
		return true
	}
	job, ok := journal.Last(s.statePath())
	if !ok || job.Status != journal.Running {
		return false
	}
	cut, _ := job.Interrupted()
	return !cut
}

// liveStamp differs when the dashboard has something new to show.
func (s *Server) liveStamp() string {
	s.mu.Lock()
	var at int64
	if s.report != nil {
		at = s.report.Time.UnixNano()
	}
	check := fmt.Sprint(at, s.checking, s.checkErr)
	s.mu.Unlock()
	s.apply.mu.Lock()
	job := fmt.Sprint(s.apply.Running, s.apply.Stopping, len(s.apply.Steps), s.apply.Started.UnixNano())
	s.apply.mu.Unlock()
	return strings.Join([]string{check, job, s.changeStamp(), fileStamp(LastApplyFile), events.Stamp()}, "|")
}

// handleLive tells the page, as it happens, that there is something new (server-sent events); the page then asks for
// the state as usual. Nothing about the home is in the messages themselves.
func (s *Server) handleLive(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "no live updates here", http.StatusNotImplemented)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no") // behind a proxy such as nginx: pass each message on at once
	say := func(what string) bool {
		_, err := fmt.Fprintf(w, "event: %s\ndata: {}\n\n", what)
		fl.Flush()
		return err == nil
	}
	last := s.liveStamp()
	if !say("changed") {
		return
	}
	t := time.NewTicker(liveEvery)
	defer t.Stop()
	beat, end := time.Now(), time.After(liveFor)
	for {
		select {
		case <-r.Context().Done():
			return
		case <-end:
			return
		case <-t.C:
		}
		what := ""
		if now := s.liveStamp(); now != last {
			last, what = now, "changed"
		} else if time.Since(beat) >= liveBeat {
			what = "beat"
		}
		if what != "" {
			beat = time.Now()
			if !say(what) {
				return
			}
		}
	}
}

func hashOf(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// revOf names a state of the setup's answers. A page sends back the one it was opened with, so its answers can't
// silently undo what another tab, person or terminal saved since.
func revOf(configured bool, ans wizAnswers) string {
	b, _ := json.Marshal(ans)
	return hashOf(fmt.Sprint(configured), string(b))
}

// lastChange says who changed the setup last, for the page that was too late.
func lastChange() string {
	list, _, _ := events.Find(events.Query{Kind: events.Setting, Limit: 1})
	if len(list) == 0 {
		return ""
	}
	e := list[0]
	return fmt.Sprintf(" (%s, by %s at %s)", e.Text, e.By, e.Time.Local().Format("15:04"))
}
