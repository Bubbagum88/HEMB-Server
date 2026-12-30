package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/journal"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

func planned(s *Server) {
	s.Runner = verbs.New(nil, "", false)
	s.Runner.NoWait = true
	s.Plan = func() (*engine.Plan, error) {
		c, err := config.Load(s.ConfigPath)
		if err != nil {
			return nil, err
		}
		return engine.Build(c, s.Catalog, s.Sys), nil
	}
}

func checkState(t *testing.T, s *Server) map[string]any {
	t.Helper()
	c, _ := decode(t, do(s.Handler(), "GET", "/api/state", "127.0.0.1:1", nil, ""))["check"].(map[string]any)
	return c
}

// The page is told how old its statuses are, and why they aren't newer: a check that gave no result never replaces
// a good one, and never passes for a new one.
func TestStateSaysHowOldItIs(t *testing.T) {
	s := testServer(t)
	planned(s)
	if c := checkState(t, s); c["age_sec"] != nil {
		t.Fatalf("nothing was checked yet: %v", c)
	}
	saveConfig(t, s)
	s.check(t.Context())
	s.mu.Lock()
	first := s.report
	s.report.Time = time.Now().Add(-10 * time.Minute)
	s.mu.Unlock()
	if c := checkState(t, s); c["age_sec"].(float64) < 599 || c["error"] != "" {
		t.Fatalf("after a check: %v", c)
	}

	gone, cancel := context.WithCancel(t.Context())
	plan := s.Plan
	s.Plan = func() (*engine.Plan, error) { cancel(); return plan() }
	s.check(gone)
	if c := checkState(t, s); s.report != first || !strings.Contains(c["error"].(string), "cut off") {
		t.Fatalf("a check that was cut off: %v", c)
	}
	began := time.Now() // the events in memory are every test's
	s.Plan = func() (*engine.Plan, error) { return nil, errors.New("bad json") }
	s.check(t.Context())
	s.check(t.Context())
	n := 0
	for _, e := range events.Recent(50) {
		if e.Text == "config: bad json" && !e.Time.Before(began) {
			n++
		}
	}
	if c := checkState(t, s); !strings.Contains(c["error"].(string), "bad json") || c["age_sec"].(float64) < 599 || n != 1 {
		t.Fatalf("a setup that can't be read: %v, written %d times", c, n)
	}
	s.Plan = plan
	s.check(t.Context())
	if c := checkState(t, s); c["error"] != "" || c["age_sec"].(float64) > 60 {
		t.Fatalf("working again: %v", c)
	}
}

// A change made by another HEMB process is noticed, but not in the middle of its job.
func TestTerminalChangesAreNoticed(t *testing.T) {
	s := testServer(t)
	planned(s)
	saveConfig(t, s)
	s.check(t.Context())
	if s.changedSinceCheck() {
		t.Fatal("nothing changed")
	}
	j, err := journal.Start(s.statePath(), journal.Apply, nil, nil, "terminal", events.Me)
	if err != nil {
		t.Fatal(err)
	}
	if !s.changedSinceCheck() || !s.jobRunning() {
		t.Fatal("a terminal's job isn't noticed")
	}
	j.Finish(false)
	if !s.changedSinceCheck() || s.jobRunning() {
		t.Fatal("the job's end isn't noticed")
	}
	s.check(t.Context())
	if s.changedSinceCheck() {
		t.Fatal("checked again: nothing is newer")
	}
}

func TestLiveUpdates(t *testing.T) {
	s := testServer(t)
	saveConfig(t, s)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/live", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	next := func() string {
		for sc.Scan() {
			if e, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				return e
			}
		}
		return "ended"
	}
	if e := next(); e != "changed" { // whatever happened while the page wasn't connected
		t.Fatal(e)
	}
	start := time.Now()
	events.Add("info", "something")
	if e := next(); e != "changed" || time.Since(start) > 10*time.Second {
		t.Fatalf("%s after %v", e, time.Since(start))
	}
}

// Two pages open on the setup: the second to save is told, and nothing is lost until it says so.
func TestASecondTabDoesntOverwrite(t *testing.T) {
	s := testServer(t)
	saveConfig(t, s, config.Instance{ID: "jellyfin", Install: true})
	h := s.Handler()
	open := func() (rev string, ans map[string]any) {
		m := decode(t, do(h, "GET", "/api/setup", "127.0.0.1:1", nil, ""))
		return m["rev"].(string), m["answers"].(map[string]any)
	}
	save := func(rev string, ans map[string]any, apps ...string) *httptest.ResponseRecorder {
		ans["rev"], ans["apps"] = rev, apps
		b, _ := json.Marshal(ans)
		return do(h, "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, string(b))
	}
	rev1, a1 := open()
	rev2, a2 := open()
	w := save(rev1, a1, "jellyfin", "mealie")
	if w.Code != http.StatusOK {
		t.Fatalf("the first: %d %s", w.Code, w.Body)
	}
	after, _ := decode(t, w)["rev"].(string)
	if now, _ := open(); now != after || now == rev1 {
		t.Fatalf("the page that saved goes on with %q, the setup is %q", after, now)
	}
	before, _ := os.ReadFile(s.ConfigPath)
	w = save(rev2, a2, "jellyfin", "navidrome")
	now, _ := os.ReadFile(s.ConfigPath)
	if w.Code != http.StatusConflict || w.Header().Get("X-HEMB-Rev") != after || string(before) != string(now) {
		t.Fatalf("the second: %d %s", w.Code, w.Body)
	}
	if w = save(w.Header().Get("X-HEMB-Rev"), a2, "jellyfin", "navidrome"); w.Code != http.StatusOK {
		t.Fatalf("saved anyway: %d %s", w.Code, w.Body)
	}
	// something the wizard doesn't ask about isn't a conflict
	rev, ans := open()
	cfg, _ := config.Load(s.ConfigPath)
	cfg.TZ = "Europe/Vienna"
	if err := cfg.Save(s.ConfigPath); err != nil {
		t.Fatal(err)
	}
	if w = save(rev, ans, "jellyfin"); w.Code != http.StatusOK {
		t.Fatalf("another setting: %d %s", w.Code, w.Body)
	}
}
