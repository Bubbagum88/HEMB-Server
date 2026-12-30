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
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
	"github.com/Bubbagum88/hemb-server/internal/hapkg"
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

// With no config_dir, the folder is the one of the Home Assistant HEMB installed: here, or on a paired machine
// through its agent. A machine that's off waits; a failed check puts the files back there too.
func TestHAPackagesWhereHEMBInstalledIt(t *testing.T) {
	ctx := context.Background()
	f := hatest.Start(t, hatest.Awexa())
	off := false
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Practices = &config.Practices{HABackup: &off}
	cfg.HA = config.HomeAssistant{URL: f.URL, Packages: []string{"hemb_media"}}
	cfg.Machines = map[string]config.Machine{"192.0.2.51": {Name: "pve2", Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:ab"}}}
	newHome := func(dir string) string {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "configuration.yaml"), []byte("homeassistant:\n  packages: !include_dir_named packages\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(dir, "packages", "hemb_media.yaml")
	}
	run := func() verbs.Outcome {
		t.Helper()
		var got []StepResult
		applyHAPackages(ctx, &engine.Plan{Cfg: cfg}, verbs.New(ha.New(f.URL, hatest.Token), t.TempDir(), false), &haGate{}, func(s StepResult) { got = append(got, s) })
		if len(got) != 1 {
			t.Fatalf("steps %+v", got)
		}
		return got[0].Outcome
	}

	cfg.Components = []config.Instance{{ID: "home-assistant", Install: true}}
	here := newHome(filepath.Join(cfg.DataDir, "home-assistant"))
	if o := run(); o.Status != verbs.Done {
		t.Fatalf("here: %+v", o)
	}
	if _, err := os.Stat(here); err != nil {
		t.Fatal(err)
	}

	cfg.Components = []config.Instance{{ID: "home-assistant", Install: true, Host: "192.0.2.51"}}
	thereDir := t.TempDir()
	there := newHome(thereDir)
	var down error
	was := agentHAFolder
	defer func() { agentHAFolder = was }()
	agentHAFolder = func(_ config.Config, host string) (hapkg.Folder, error) {
		if host != "192.0.2.51" {
			t.Errorf("asked %s", host)
		}
		return flakyFolder{hapkg.Dir(thereDir), down}, nil
	}
	down = &net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}
	if o := run(); o.Status != verbs.Manual || !strings.Contains(o.Text, "Turn that machine on") {
		t.Fatalf("machine off: %+v", o)
	}
	down = nil
	f.Mu.Lock()
	f.ConfigErr = "bad"
	f.Mu.Unlock()
	if o := run(); o.Status != verbs.Failed || !strings.Contains(o.Detail, "put back") {
		t.Fatalf("failed check: %+v", o)
	}
	if _, err := os.Stat(there); err == nil {
		t.Fatal("the package stayed after a failed check")
	}
	f.Mu.Lock()
	f.ConfigErr = ""
	f.Mu.Unlock()
	if o := run(); o.Status != verbs.Done {
		t.Fatalf("there: %+v", o)
	}
	if o := run(); !strings.Contains(o.Detail, "already current") {
		t.Fatalf("again: %+v", o)
	}
}

type flakyFolder struct {
	hapkg.Folder
	down error
}

func (f flakyFolder) Read(ctx context.Context, names []string) (hapkg.Include, map[string][]byte, error) {
	if f.down != nil {
		return hapkg.Missing, nil, f.down
	}
	return f.Folder.Read(ctx, names)
}
