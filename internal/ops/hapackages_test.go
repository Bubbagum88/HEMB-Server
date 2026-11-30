package ops

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	haassets "github.com/Bubbagum88/hemb-server/home-assistant"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// Packages are copied into Home Assistant's config folder check-first, checked and reloaded; a failed check puts
// the files back; configuration.yaml is never edited.
func TestApplyHAPackages(t *testing.T) {
	ctx := context.Background()
	f := hatest.Start(t, hatest.Awexa())
	haHost, haPort, _ := net.SplitHostPort(strings.TrimPrefix(f.URL, "http://"))
	dir := t.TempDir()
	cfg := config.Default()
	off := false
	cfg.Practices = &config.Practices{HABackup: &off} // the backup gate has its own test
	cfg.HA = config.HomeAssistant{URL: f.URL, Packages: []string{"awexa_memory"}}
	cfg.Components = []config.Instance{{ID: "home-assistant", Host: haHost, Vars: map[string]string{"port": haPort}}}
	run := func(dry bool) *StepResult {
		return stepNamed(Apply(ctx, plan(t, cfg, 0), verbs.New(ha.New(f.URL, hatest.Token), t.TempDir(), dry), nil), "packages")
	}
	want := haassets.Packages()["awexa_memory"]
	if len(want) == 0 {
		t.Fatal("awexa_memory isn't built in")
	}
	pkg := filepath.Join(dir, "packages", "awexa_memory.yaml")

	if s := run(false); s == nil || s.Outcome.Status != verbs.Manual || !strings.Contains(s.Outcome.Text, "config_dir") {
		t.Fatalf("no config folder: %+v", s)
	}
	cfg.HA.ConfigDir = dir
	if s := run(false); s == nil || s.Outcome.Status != verbs.Manual || !strings.Contains(s.Outcome.Detail, "configuration.yaml") {
		t.Fatalf("not HA's folder: %+v", s)
	}
	conf := "default_config:\n\nautomation: !include automations.yaml\n"
	os.WriteFile(filepath.Join(dir, "configuration.yaml"), []byte(conf), 0o644)
	if s := run(false); s == nil || s.Outcome.Status != verbs.Manual || !strings.Contains(s.Outcome.Text, "!include_dir_named packages") {
		t.Fatalf("no packages include: %+v", s)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "configuration.yaml")); string(b) != conf {
		t.Fatal("configuration.yaml was edited")
	}
	os.WriteFile(filepath.Join(dir, "configuration.yaml"), []byte(conf+"homeassistant:\n  packages: !include_dir_named packages\n"), 0o644)

	if s := run(true); s == nil || s.Outcome.Status != verbs.Planned {
		t.Fatalf("dry run: %+v", s)
	}
	if _, err := os.Stat(pkg); err == nil {
		t.Fatal("a dry run wrote the package")
	}
	if s := run(false); s == nil || s.Outcome.Status != verbs.Done || !strings.Contains(s.Outcome.Detail, "reloaded") || f.Reloads != 1 {
		t.Fatalf("copy: %+v (reloads %d)", s, f.Reloads)
	}
	if b, _ := os.ReadFile(pkg); string(b) != string(want) {
		t.Fatal("package content differs")
	}
	if s := run(false); s == nil || !strings.Contains(s.Outcome.Detail, "already current") || f.Reloads != 1 {
		t.Fatalf("again: %+v", s)
	}

	// someone's edit is replaced, and when Home Assistant's check fails the edit comes back
	os.WriteFile(pkg, []byte("# my edit\n"), 0o644)
	f.Mu.Lock()
	f.ConfigErr = "Invalid config for 'script'"
	f.Mu.Unlock()
	if s := run(false); s == nil || s.Outcome.Status != verbs.Failed || !strings.Contains(s.Outcome.Detail, "put back") {
		t.Fatalf("failed check: %+v", s)
	}
	if b, _ := os.ReadFile(pkg); string(b) != "# my edit\n" || f.Reloads != 1 {
		t.Fatalf("not put back: %q (reloads %d)", b, f.Reloads)
	}
	// a new file is removed again after a failed check
	cfg.HA.Packages = []string{"awexa_memory", "awexa_phones"}
	run(false)
	if _, err := os.Stat(filepath.Join(dir, "packages", "awexa_phones.yaml")); err == nil {
		t.Fatal("a new package stayed after a failed check")
	}

	cfg.HA.Packages = []string{"nope"}
	if s := run(false); s == nil || s.Outcome.Status != verbs.Manual || !strings.Contains(s.Outcome.Text, "awexa") {
		t.Fatalf("unknown package: %+v", s)
	}
}

func TestHAPackagesInclude(t *testing.T) {
	for _, c := range []struct {
		name, conf string
		want       int
	}{
		{"empty", "", packagesMissing},
		{"none", "default_config:\nhttp:\n  server_port: 8123\n", packagesMissing},
		{"bare homeassistant", "homeassistant:\n", packagesMissing},
		{"named", "default_config:\nhomeassistant:\n  name: Home\n  packages: !include_dir_named packages\n", packagesOK},
		{"merge named, slash", "homeassistant:\n  packages: !include_dir_merge_named packages/\n", packagesOK},
		{"flow style", "homeassistant: {packages: !include_dir_named packages}\n", packagesOK},
		{"other folder", "homeassistant:\n  packages: !include_dir_named my_packages\n", packagesOther},
		{"inline packages", "homeassistant:\n  packages:\n    pack_1:\n      sensor: []\n", packagesOther},
		{"homeassistant included", "homeassistant: !include ha.yaml\n", packagesOther},
		{"packages under another key", "frontend:\n  themes: !include_dir_merge_named themes\nautomation: !include automations.yaml\nlogger:\n  packages: x\n", packagesMissing},
		{"secrets and comments", "# managed by hand\nhomeassistant:\n  latitude: !secret lat\n  packages: !include_dir_named packages # HEMB\n", packagesOK},
	} {
		got, err := haPackages([]byte(c.conf))
		if err != nil || got != c.want {
			t.Errorf("%s: got %d, %v; want %d", c.name, got, err, c.want)
		}
	}
	if _, err := haPackages([]byte("homeassistant:\n  packages: [\n")); err == nil {
		t.Error("broken YAML: want an error")
	}
}
