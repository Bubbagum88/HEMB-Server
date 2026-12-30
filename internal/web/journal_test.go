package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/journal"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/verbs"

	"github.com/Bubbagum88/hemb-server/internal/events"
)

// TestJobIsJournaled: the web page's job is on the disk while it runs and marked done at the end, so a cut
// in between is found later.
func TestJobIsJournaled(t *testing.T) {
	s := testServer(t)
	canInstall = func() (bool, string) { return true, "" }
	defer func() { canInstall = func() (bool, string) { return false, "tests never install" } }()
	release := make(chan struct{})
	stepped := make(chan struct{})
	s.startJob(events.Me, []string{"jellyfin"}, "apply", func(_ context.Context, progress func(ops.StepResult)) []ops.StepResult {
		progress(ops.StepResult{Component: "jellyfin", Label: "install step 1 (install)", Outcome: verbs.Outcome{Status: verbs.Done}})
		close(stepped)
		<-release
		return nil
	})
	<-stepped
	job, ok := journal.Last(s.statePath())
	if !ok || job.Status != journal.Running || job.By != "web" || job.LastStep() != "jellyfin: install step 1 (install)" {
		t.Fatalf("while running: %+v", job)
	}
	if s.interrupted() != nil {
		t.Error("a job running now isn't offered to finish")
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if job, _ := journal.Last(s.statePath()); job.Status == journal.Done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the journal wasn't marked done")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestInterruptedJobIsOffered: a job cut off before (here: stopped from a terminal) shows on the dashboard with
// what it was and where it stopped, and can be finished or left.
func TestInterruptedJobIsOffered(t *testing.T) {
	s := testServer(t)
	saveConfig(t, s, config.Instance{ID: "jellyfin", Install: true})
	h := s.Handler()
	if w := do(h, "POST", "/api/apply/resume", "127.0.0.1:1", jsonHdr, "{}"); w.Code != http.StatusConflict {
		t.Fatalf("nothing to resume: %d", w.Code)
	}
	j, err := journal.Start(s.statePath(), journal.Apply, nil, []string{"--prune"}, "terminal", events.Me)
	if err != nil {
		t.Fatal(err)
	}
	j.Step(journal.Step{Component: "jellyfin", Label: "install step 2 (wait-for)", Status: "failed"})
	j.Finish(true) // Ctrl-C

	m := decode(t, do(h, "GET", "/api/apply", "127.0.0.1:1", nil, ""))
	in, _ := m["interrupted"].(map[string]any)
	if in == nil || in["kind"] != "apply" || in["last_step"] != "jellyfin: install step 2 (wait-for)" ||
		!strings.HasPrefix(in["what"].(string), "the install in a terminal") {
		t.Fatalf("interrupted: %v", m["interrupted"])
	}

	// finishing it: this test server can't install, so it hands over to the terminal, and the offer stays
	m = decode(t, do(h, "POST", "/api/apply/resume", "127.0.0.1:1", jsonHdr, "{}"))
	if m["mode"] != "terminal" {
		t.Fatalf("resume: %v", m)
	}
	if s.interrupted() == nil {
		t.Fatal("a resume that didn't start keeps the offer")
	}
	if w := do(h, "POST", "/api/apply/dismiss", "127.0.0.1:1", jsonHdr, "{}"); w.Code != http.StatusOK {
		t.Fatalf("dismiss: %d %s", w.Code, w.Body.String())
	}
	if s.interrupted() != nil {
		t.Fatal("a dismissed job is offered again")
	}
	if w := do(h, "POST", "/api/apply/dismiss", "127.0.0.1:1", jsonHdr, "{}"); w.Code != http.StatusConflict {
		t.Fatalf("dismiss twice: %d", w.Code)
	}
}

// TestStopAndRetry: Stop ends the running step, the page says it was stopped and what ran, and Try again starts
// the same job over.
func TestStopAndRetry(t *testing.T) {
	s := testServer(t)
	saveConfig(t, s, config.Instance{ID: "jellyfin", Install: true})
	canInstall = func() (bool, string) { return true, "" }
	defer func() { canInstall = func() (bool, string) { return false, "tests never install" } }()
	h := s.Handler()
	post := func(path string) *httptest.ResponseRecorder { return do(h, "POST", path, "127.0.0.1:1", jsonHdr, "{}") }
	if w := post("/api/apply/stop"); w.Code != http.StatusConflict {
		t.Fatalf("stop with nothing running: %d", w.Code)
	}
	if w := post("/api/apply/retry"); w.Code != http.StatusConflict {
		t.Fatalf("retry with no job: %d", w.Code)
	}
	running := make(chan struct{})
	s.startJob(events.Me, []string{"jellyfin"}, "apply", func(ctx context.Context, progress func(ops.StepResult)) []ops.StepResult {
		ctx, end := live.Begin(ctx, "jellyfin", "install step 1 (install)", "downloading and starting it", live.Limits{Quiet: time.Hour})
		defer func() { _ = end() }()
		live.Say(ctx, "downloading: 1 of 3 parts done")
		live.Send(ctx, live.Event{Kind: live.Line, Text: "Image jellyfin Pulling"})
		close(running)
		<-ctx.Done()
		return nil
	})
	<-running
	m := decode(t, do(h, "GET", "/api/apply", "127.0.0.1:1", nil, ""))
	now, _ := m["now"].(map[string]any)
	if now == nil || now["component"] != "jellyfin" || now["note"] != "downloading: 1 of 3 parts done" || now["quiet_sec"] != 3600.0 || len(now["lines"].([]any)) != 1 {
		t.Fatalf("now: %v", m["now"])
	}
	if w := post("/api/apply/retry"); w.Code != http.StatusConflict {
		t.Fatalf("retry while it runs: %d", w.Code)
	}
	if m := decode(t, post("/api/apply/stop")); m["stopping"] != true {
		t.Fatalf("stop: %v", m)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if m = decode(t, do(h, "GET", "/api/apply", "127.0.0.1:1", nil, "")); m["done"] == true {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("it didn't stop")
		}
	}
	if m["stopped"] != true || m["interrupted"] == nil || m["now"] != nil {
		t.Fatalf("after stop: %v", m)
	}
	canInstall = func() (bool, string) { return false, "tests never install" }
	if m := decode(t, post("/api/apply/retry")); m["mode"] != "terminal" || m["kind"] != "apply" {
		t.Fatalf("retry: %v", m)
	}
}
