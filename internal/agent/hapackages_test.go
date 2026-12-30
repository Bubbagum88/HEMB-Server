package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/hapkg"
)

// The controller reads and writes packages of the Home Assistant this agent installed, and nothing else: not
// without pairing, not outside the packages folder, and configuration.yaml's contents stay on the machine.
func TestHAPackages(t *testing.T) {
	s := newServer(t)
	addr := start(t, s, nil)
	code, err := NewCode(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	fp, token, _, err := Pair(ctx(t), addr, code, "test")
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{Addr: addr, Fingerprint: fp, Token: token}
	if _, _, err := c.Read(ctx(t), []string{"hemb_media"}); err == nil || !strings.Contains(err.Error(), "didn't install Home Assistant") {
		t.Fatalf("no Home Assistant here: %v", err)
	}
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Components = []config.Instance{{ID: "home-assistant", Install: true}}
	if err := cfg.Save(s.ConfigPath()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Read(ctx(t), nil); !errors.Is(err, hapkg.ErrNotConfig) {
		t.Fatalf("before its first start: %v", err)
	}
	dir := HAConfigDir(cfg)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(dir, "configuration.yaml")
	if err := os.WriteFile(conf, []byte("homeassistant:\n  packages: !include_dir_named packages\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := c.Write(ctx(t), map[string][]byte{"hemb_media": []byte("x: 1\n")}); err != nil {
		t.Fatal(err)
	}
	inc, have, err := c.Read(ctx(t), []string{"hemb_media", "awexa"})
	if err != nil || inc != hapkg.Included || string(have["hemb_media"]) != "x: 1\n" || len(have) != 1 {
		t.Fatalf("%s %q %v", inc, have, err)
	}
	if err := c.Write(ctx(t), map[string][]byte{"../configuration": nil}); err == nil {
		t.Error("a name that leaves the folder must be refused")
	}
	if _, err := os.Stat(conf); err != nil {
		t.Fatal(err)
	}
	if err := c.Write(ctx(t), map[string][]byte{"hemb_media": nil}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "packages", "hemb_media.yaml")); err == nil {
		t.Error("not removed")
	}
	c.Token = "wrong"
	if err := c.Write(ctx(t), map[string][]byte{"hemb_media": []byte("x")}); err == nil {
		t.Error("an unpaired controller must be refused")
	}
}
