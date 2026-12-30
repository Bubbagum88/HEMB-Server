package web

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/journal"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

func history(t *testing.T, h http.Handler, query string) []events.Event {
	t.Helper()
	w := do(h, "GET", "/api/history?"+query, "192.168.1.20:5000", nil, "")
	var got struct{ Events []events.Event }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %v %s", w.Code, err, w.Body)
	}
	return got.Events
}

// A job's start, steps and end carry its ID and who asked, and a restarted page still has them.
func TestJobHistory(t *testing.T) {
	s := testServer(t)
	events.KeepIn(filepath.Join(t.TempDir(), "events.jsonl"))
	canInstall = func() (bool, string) { return true, "" }
	defer func() { events.KeepIn(""); canInstall = func() (bool, string) { return false, "tests never install" } }()
	saveConfig(t, s, config.Instance{ID: "jellyfin", Install: true})
	if err := SetAccount(s.authDir(), "isaac", "hunter22"); err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	in := do(s.guard(h), "POST", "/signin", "192.168.1.20:5000", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, "user=isaac&password=hunter22")
	r, _ := http.NewRequest("POST", "/", nil)
	r.RemoteAddr = "192.168.1.20:5000"
	for _, c := range in.Result().Cookies() {
		r.AddCookie(c)
	}
	s.startJob(s.who(r), []string{"jellyfin"}, "apply", func(_ context.Context, step func(ops.StepResult)) []ops.StepResult {
		step(ops.StepResult{Component: "jellyfin", Label: "install", Outcome: verbs.Outcome{Status: verbs.Done, Detail: "started"}})
		step(ops.StepResult{Component: "jellyfin", Label: "wait", Outcome: verbs.Outcome{Status: verbs.Failed, Detail: "http://a:hunter22@x refused"}})
		return nil
	})
	var end events.Event
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until) && end.Job == ""; time.Sleep(10 * time.Millisecond) {
		if l := history(t, h, "kind=job&limit=1"); len(l) == 1 && strings.Contains(l[0].Text, "finished") {
			end = l[0]
		}
	}
	if end.By != "isaac (web page)" || end.From != "192.168.1.20" || end.Level != "failed" || !strings.Contains(end.Text, "1 steps done, 1 failed") {
		t.Fatalf("the end: %+v", end)
	}
	job := history(t, h, "job="+end.Job)
	if len(job) != 4 || !strings.HasPrefix(job[3].Text, "the install started: jellyfin") || job[2].Text != "jellyfin: install: started" {
		t.Fatalf("the job: %+v", job)
	}
	if l := history(t, h, "q=signed+in&kind=access"); len(l) != 1 || l[0].By != "isaac (web page)" {
		t.Errorf("the sign-in: %+v", l)
	}
	csv := do(h, "GET", "/api/history/export", "192.168.1.20:5000", nil, "")
	if !strings.Contains(csv.Header().Get("Content-Disposition"), ".csv") || strings.Count(csv.Body.String(), end.Job) != 4 || strings.Contains(csv.Body.String(), "hunter22") {
		t.Errorf("the export: %s", csv.Body)
	}
	if w := do(h, "GET", "/api/history?before=yesterday", "192.168.1.20:5000", nil, ""); w.Code != http.StatusBadRequest {
		t.Errorf("a bad date: %d", w.Code)
	}
}

// A job that a power cut ended is written down as cut off, once.
func TestCutOffJobIsNoted(t *testing.T) {
	s := testServer(t)
	events.KeepIn(filepath.Join(t.TempDir(), "events.jsonl"))
	defer func() { events.KeepIn("") }()
	b := `{"kind":"apply","by":"web","id":"j9","started":"2026-12-30T07:00:00Z","pid":999999999,"status":"running","steps":[{"component":"jellyfin","label":"install","status":"done"}]}`
	if err := atomicfile.Write(journal.Path(s.statePath()), []byte(b), 0o600); err != nil {
		t.Fatal(err)
	}
	journal.NoteCut(s.statePath())
	journal.NoteCut(s.statePath())
	l := history(t, s.Handler(), "job=j9")
	if len(l) != 1 || !strings.Contains(l[0].Text, "was cut off") || !strings.Contains(l[0].Text, "jellyfin: install") {
		t.Fatalf("%+v", l)
	}
	if s.interrupted() == nil {
		t.Error("it's still offered to finish")
	}
}
