package web

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The wizard's draft keeps a first setup's answers across a reload, never a secret, and goes away once the
// setup is saved.
func TestSetupDraft(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	info := func() map[string]any { return decode(t, do(h, "GET", "/api/setup", "127.0.0.1:1", nil, "")) }
	if d := info()["draft"]; d != nil {
		t.Fatalf("no draft yet, got %v", d)
	}
	body := `{"step":4,"apps":["jellyfin"],"backups":{"enabled":true,"location":"//desk/b"},"ha":{"url":"http://ha:8123","token":"t0k"},
		"share":{"source":"//r/usb","user":"fam","pass":"hunter2"},"cluster":{"id":"hemb@pve!hemb","secret":"s3"},"backupPassword":"x"}`
	if w := do(h, "POST", "/api/setup/draft", "127.0.0.1:1", jsonHdr, body); w.Code != 204 {
		t.Fatalf("save draft: %d %s", w.Code, w.Body)
	}
	raw, err := os.ReadFile(s.draftPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"t0k", "hunter2", "s3", `"x"`} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("draft holds a secret %s: %s", secret, raw)
		}
	}
	d, _ := info()["draft"].(map[string]any)
	if d == nil || d["step"] != float64(4) || d["share"].(map[string]any)["user"] != "fam" || d["cluster"].(map[string]any)["id"] != "hemb@pve!hemb" {
		t.Fatalf("draft not given back as kept: %v", d)
	}
	// {} forgets it (Start over)
	do(h, "POST", "/api/setup/draft", "127.0.0.1:1", jsonHdr, `{}`)
	if _, err := os.Stat(s.draftPath()); !os.IsNotExist(err) {
		t.Fatalf("start over kept the draft: %v", err)
	}
	// Install removes it, and a saved setup takes no draft
	do(h, "POST", "/api/setup/draft", "127.0.0.1:1", jsonHdr, `{"step":2}`)
	ans, _ := json.Marshal(map[string]any{"apps": []string{"glances"}, "data_dir": "/srv/hemb", "media_dir": "/srv/hemb/media", "platform": "computer"})
	if w := do(h, "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, string(ans)); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(s.draftPath()); !os.IsNotExist(err) {
		t.Errorf("Install kept the draft: %v", err)
	}
	if w := do(h, "POST", "/api/setup/draft", "127.0.0.1:1", jsonHdr, `{"step":2}`); w.Code != 409 {
		t.Errorf("draft after setup is saved: %d, want 409", w.Code)
	}
}
