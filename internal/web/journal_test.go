package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/journal"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// TestJobIsJournaled: the web page's job is on the disk while it runs and marked done at the end, so a cut
// in between is found later.
func TestJobIsJournaled(t *testing.T) {
	s := testServer(t)
	canInstall = func() (bool, string) { return true, "" }
	defer func() { canInstall = func() (bool, string) { return false, "tests never install" } }()
	release := make(chan struct{})
	stepped := make(chan struct{})
	s.startJob([]string{"jellyfin"}, "apply", func(_ context.Context, progress func(ops.StepResult)) []ops.StepResult {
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
	j, err := journal.Start(s.statePath(), journal.Apply, nil, []string{"--prune"}, "terminal")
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
