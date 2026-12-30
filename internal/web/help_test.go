package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/help"
)

func TestHelpFollowsTheHome(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	get := func(q string) help.Guide {
		w := do(h, "GET", "/api/help?q="+q, "127.0.0.1:1", nil, "")
		if w.Code != http.StatusOK {
			t.Fatalf("/api/help: %d %s", w.Code, w.Body.String())
		}
		var g help.Guide
		if err := json.Unmarshal(w.Body.Bytes(), &g); err != nil {
			t.Fatal(err)
		}
		return g
	}
	if g := get(""); len(g.Topics) != len(s.Catalog.Topics) || len(g.Apps) != 0 {
		t.Errorf("before setup: %d topics, %d apps", len(g.Topics), len(g.Apps))
	}
	saveConfig(t, s, config.Instance{ID: "wyoming-piper", Install: true}, config.Instance{ID: "echo-stt", Host: "192.168.1.222"})
	g := get("voice")
	if len(g.Topics) == 0 || g.Topics[0].ID != "assistant-voice" {
		t.Fatalf("voice search: %+v", g.Topics)
	}
	var apps []string
	for _, a := range g.Topics[0].Answers {
		apps = append(apps, a.App)
	}
	if strings.Join(apps, ",") != "wyoming-piper,echo-stt" {
		t.Errorf("answers from %v, want wyoming-piper then echo-stt (config order)", apps)
	}
	if len(g.Apps) != 2 || g.Apps[0].InstalledBy == g.Apps[1].InstalledBy {
		t.Errorf("apps %+v", g.Apps)
	}
}

func TestHelpOption(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	set := func(app, name, value string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]string{"app": app, "name": name, "value": value})
		return do(h, "POST", "/api/help/option", "127.0.0.1:1", jsonHdr, string(b))
	}
	if w := set("wyoming-piper", "voice", "en_GB-alan-medium"); w.Code != http.StatusConflict {
		t.Errorf("before setup: %d", w.Code)
	}
	saveConfig(t, s, config.Instance{ID: "wyoming-piper", Install: true}, config.Instance{ID: "wyoming-whisper", Host: "192.168.1.9"},
		config.Instance{ID: "backrest", Install: true})
	bad := map[string][3]string{
		"unknown app":            {"nope", "voice", "x"},
		"option not in help":     {"backrest", "backup_target", "usb"},
		"secret":                 {"backrest", "repo_password", "x"},
		"newline into compose":   {"wyoming-piper", "voice", "en_US\n    privileged: true"},
		"variable into compose":  {"wyoming-piper", "voice", "${HOME}"},
		"not one of the choices": {"wyoming-whisper", "model", "huge"},
	}
	for why, c := range bad {
		if w := set(c[0], c[1], c[2]); w.Code < 400 {
			t.Errorf("%s: accepted (%d)", why, w.Code)
		}
	}
	if w := set("wyoming-whisper", "model", "small-int8"); w.Code != http.StatusConflict {
		t.Errorf("an app on another machine: %d, want 409", w.Code)
	}
	// the page showed another value than the one saved now: nothing is overwritten
	w := do(h, "POST", "/api/help/option", "127.0.0.1:1", jsonHdr, `{"app":"wyoming-piper","name":"voice","value":"en_GB-alan-medium","was":"en_US-amy-medium"}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "en_US-hfc_female-medium") {
		t.Errorf("changed meanwhile: %d %s", w.Code, w.Body)
	}
	w = do(h, "POST", "/api/help/option", "127.0.0.1:1", jsonHdr, `{"app":"wyoming-piper","name":"voice","value":"en_GB-alan-medium","was":"en_US-hfc_female-medium"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("set voice: %d %s", w.Code, w.Body.String())
	}
	if m := decode(t, w); m["mode"] != "terminal" {
		t.Errorf("apply should have been started (terminal mode in tests): %v", m)
	}
	cfg, _ := config.Load(s.ConfigPath)
	if cfg.Components[0].Vars["voice"] != "en_GB-alan-medium" {
		t.Errorf("voice not saved: %+v", cfg.Components[0])
	}
	s.apply.Done = false
	if w := set("wyoming-piper", "voice", "en_US-hfc_female-medium"); w.Code != http.StatusOK {
		t.Fatalf("back to default: %d", w.Code)
	}
	cfg, _ = config.Load(s.ConfigPath)
	if _, kept := cfg.Components[0].Vars["voice"]; kept {
		t.Errorf("setting the default should drop the answer: %+v", cfg.Components[0].Vars)
	}
}
