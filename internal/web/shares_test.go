package web

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

// "Where is your media?": a shared folder becomes a share HEMB mounts at /mnt/media (the library), and a backup
// share with a login is mounted at /mnt/hemb-backup; nothing is left to set up by hand.
func TestWizardShares(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	save := func(body string) int { return do(h, "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, body).Code }
	base := `"situation":"fresh","apps":["jellyfin","backrest"],"data_dir":"/srv/hemb","media_dir":"/srv/hemb/media"`

	if c := save(`{` + base + `,"media_share":{"source":"//192.168.1.1/usb"}}`); c != http.StatusBadRequest {
		t.Errorf("a Windows share with no login: %d, want 400", c)
	}
	if c := save(`{` + base + `,"media_share":{"source":"not a share","user":"u","pass":"p"}}`); c != http.StatusBadRequest {
		t.Errorf("a bad share: %d, want 400", c)
	}
	body := `{` + base + `,"media_share":{"source":"\\\\192.168.1.1\\usb","read_only":true,"options":"vers=2.0","user":"fam","pass":"pw1"},
		"backups":{"enabled":true,"target":"share","location":"//desk/HEMB-Backup","include":["photos"],"user":"me","pass":"pw2"}}`
	if c := save(body); c != http.StatusOK {
		t.Fatalf("save: %d", c)
	}
	cfg, err := config.Load(s.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MediaDir != "/mnt/media" || len(cfg.Shares) != 2 {
		t.Fatalf("media %s, shares %+v", cfg.MediaDir, cfg.Shares)
	}
	m, b := cfg.Shares[0], cfg.Shares[1]
	if m.Source != "//192.168.1.1/usb" || m.At != "/mnt/media" || !m.ReadOnly || m.Options != "vers=2.0" {
		t.Errorf("media share %+v", m)
	}
	if b.Source != "//desk/HEMB-Backup" || b.At != defaultShareMount {
		t.Errorf("backup share %+v", b)
	}
	for at, want := range map[config.Share][2]string{m: {"fam", "pw1"}, b: {"me", "pw2"}} {
		u, _ := cfg.Secret(at.SecretName(), "username")
		p, _ := cfg.Secret(at.SecretName(), "password")
		if u != want[0] || p != want[1] {
			t.Errorf("%s login %q/%q", at.At, u, p)
		}
	}
	if raw, _ := os.ReadFile(s.ConfigPath); len(raw) == 0 || strings.Contains(string(raw), "pw1") || strings.Contains(string(raw), "pw2") {
		t.Errorf("a share password is in hemb.json")
	}
	// the page gets it back without the password, and a save without retyping keeps the saved login
	info := decode(t, do(h, "GET", "/api/setup", "127.0.0.1:1", nil, ""))
	ms := info["answers"].(map[string]any)["media_share"].(map[string]any)
	if ms["source"] != "//192.168.1.1/usb" || ms["login_set"] != true || ms["pass"] != nil {
		t.Errorf("media share for the page: %v", ms)
	}
	if c := save(`{` + base + `,"media_share":{"source":"//192.168.1.1/usb"},"backups":{"enabled":true,"target":"share","location":"//desk/HEMB-Backup"}}`); c != http.StatusOK {
		t.Fatalf("resave with saved logins: %d", c)
	}
	// back onto this machine: HEMB's shares go, a share added by hand stays
	cfg, _ = config.Load(s.ConfigPath)
	cfg.Shares = append(cfg.Shares, config.Share{Source: "nas:/volume1/other", At: "/mnt/other"})
	if err := cfg.Save(s.ConfigPath); err != nil {
		t.Fatal(err)
	}
	if c := save(`{` + base + `,"backups":{"enabled":true,"target":"usb","location":"/mnt/usb"}}`); c != http.StatusOK {
		t.Fatalf("save: %d", c)
	}
	cfg, _ = config.Load(s.ConfigPath)
	if cfg.MediaDir != "/srv/hemb/media" || len(cfg.Shares) != 1 || cfg.Shares[0].At != "/mnt/other" {
		t.Errorf("after moving back: media %s, shares %+v", cfg.MediaDir, cfg.Shares)
	}
}

// The Storage step looks one level into the media folder.
func TestFolderLook(t *testing.T) {
	s := testServer(t)
	dir := t.TempDir()
	for _, d := range []string{"movies", "Music", ".hidden", "Other"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m := decode(t, do(s.Handler(), "POST", "/api/setup/folder", "127.0.0.1:1", jsonHdr, `{"path":"`+dir+`"}`))
	fs, _ := m["folders"].([]any)
	if m["exists"] != true || len(fs) != 3 || fs[0] != "Music" || m["files"] != float64(1) {
		t.Errorf("look: %v", m)
	}
	if m := decode(t, do(s.Handler(), "POST", "/api/setup/folder", "127.0.0.1:1", jsonHdr, `{"path":"`+dir+`/nope"}`)); m["exists"] != false {
		t.Errorf("missing folder: %v", m)
	}
	if w := do(s.Handler(), "POST", "/api/setup/folder", "127.0.0.1:1", jsonHdr, `{"path":"rel/x"}`); w.Code != http.StatusBadRequest {
		t.Errorf("relative path: %d", w.Code)
	}
}
