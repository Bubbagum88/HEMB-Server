package web

import (
	"context"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/changelock"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/verbs"

	"github.com/Bubbagum88/hemb-server/internal/events"
)

func skipNoFlock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no flock on Windows")
	}
}

// TestEditRefusedWhileTerminalApplies: a dashboard change while sudo hemb apply runs in a terminal is refused, and
// says why, instead of being saved under the apply's feet.
func TestEditRefusedWhileTerminalApplies(t *testing.T) {
	skipNoFlock(t)
	s := testServer(t)
	saveConfig(t, s, config.Instance{ID: "jellyfin", Install: true})
	held, err := changelock.Acquire(s.lockPath(), "hemb apply in a terminal")
	if err != nil {
		t.Fatal(err)
	}
	w := do(s.Handler(), "POST", "/api/apps/add", "127.0.0.1:1", jsonHdr, `{"id":"mealie"}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "hemb apply in a terminal") {
		t.Fatalf("add while busy: %d %s", w.Code, w.Body.String())
	}
	if cfg, _ := config.Load(s.ConfigPath); len(cfg.Components) != 1 {
		t.Fatalf("the config changed while busy: %+v", cfg.Components)
	}
	held.Release()
	if w := do(s.Handler(), "POST", "/api/apps/add", "127.0.0.1:1", jsonHdr, `{"id":"mealie"}`); w.Code != http.StatusOK {
		t.Fatalf("add after the terminal finished: %d %s", w.Code, w.Body.String())
	}
}

// TestJobHoldsTheLock: the web page's apply doesn't start while a terminal holds the lock, holds it while it runs
// (so a terminal apply is refused), and lets go when it ends.
func TestJobHoldsTheLock(t *testing.T) {
	skipNoFlock(t)
	s := testServer(t)
	canInstall = func() (bool, string) { return true, "" }
	defer func() { canInstall = func() (bool, string) { return false, "tests never install" } }()
	ran := make(chan struct{})
	release := make(chan struct{})
	job := func(context.Context, func(ops.StepResult)) []ops.StepResult {
		close(ran)
		<-release
		return nil
	}

	held, _ := changelock.Acquire(s.lockPath(), "hemb remove in a terminal")
	m := s.startJob(events.Me, []string{"jellyfin"}, "apply", job)
	held.Release()
	steps, _ := m["steps"].([]ops.StepResult)
	if m["mode"] != "busy" || m["running"] != false || len(steps) != 1 || steps[0].Outcome.Status != verbs.Failed ||
		!strings.Contains(steps[0].Outcome.Detail, "hemb remove in a terminal") {
		t.Fatalf("start while busy: %+v", m)
	}

	s.startJob(events.Me, []string{"jellyfin"}, "apply", job)
	<-ran
	if _, err := changelock.Acquire(s.lockPath(), "hemb apply in a terminal"); !changelock.IsBusy(err) ||
		!strings.Contains(err.Error(), "the web page's install") {
		t.Fatalf("a terminal apply during the web job: %v", err)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		l, err := changelock.Acquire(s.lockPath(), "hemb apply in a terminal")
		if err == nil {
			l.Release()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the lock wasn't let go after the job: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The file lock says the job is over, but Go's race detector can't see that: read the job's state, which its
	// goroutine wrote last under the mutex, so the next test may change what the job was reading.
	if m := s.apply.snapshot(); m["running"] != false {
		t.Fatalf("the job let go of the lock before it was done: %+v", m)
	}
}
