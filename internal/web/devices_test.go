package web

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
)

func TestDevicesTab(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	if w := do(h, "GET", "/api/devices", "127.0.0.1:1", nil, ""); w.Code != http.StatusConflict {
		t.Errorf("before setup: %d, want 409", w.Code)
	}
	fake := hatest.Start(t, &hatest.HA{Flows: []map[string]any{
		{"flow_id": "f1", "handler": "cast", "step_id": "confirm", "context": map[string]any{"source": "zeroconf", "title_placeholders": map[string]any{"name": "Kitchen speaker"}}},
	}})
	cfg := config.Default().WithPath(s.ConfigPath)
	cfg.HA.URL = fake.URL
	if err := cfg.Save(s.ConfigPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.TokenPath(), []byte(hatest.Token), 0o600); err != nil {
		t.Fatal(err)
	}

	w := do(h, "GET", "/api/devices", "127.0.0.1:1", nil, "")
	var got struct {
		Report struct {
			Devices []struct{ Name, State, FlowID, Domain string } `json:"devices"`
			HA      string                                         `json:"ha"`
		} `json:"report"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Report.HA != "" || len(got.Report.Devices) != 1 || got.Report.Devices[0].State != "waiting" {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}

	// Listening with no networks listed: refused in words, nothing sent.
	w = do(h, "POST", "/api/devices", "127.0.0.1:1", jsonHdr, "{}")
	if !strings.Contains(w.Body.String(), "no networks listed") {
		t.Errorf("listen without networks: %s", w.Body.String())
	}

	if w := do(h, "POST", "/api/devices/add", "127.0.0.1:1", jsonHdr, `{"flow_id":"f1","domain":"hue"}`); w.Code != http.StatusBadRequest {
		t.Errorf("a non-player integration must be refused: %d", w.Code)
	}
	w = do(h, "POST", "/api/devices/add", "127.0.0.1:1", jsonHdr, `{"flow_id":"f1","domain":"cast"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("add: %d %s", w.Code, w.Body.String())
	}
	fake.Mu.Lock()
	defer fake.Mu.Unlock()
	if len(fake.Entries) != 1 || len(fake.Flows) != 0 {
		t.Errorf("entries %v, flows %v", fake.Entries, fake.Flows)
	}
}
