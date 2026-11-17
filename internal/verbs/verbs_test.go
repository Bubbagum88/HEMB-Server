package verbs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

func TestTemplateOnceKeepsTheProgramsOwnFile(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cat.Get("backrest")
	dest := filepath.Join(t.TempDir(), "config.json")
	step := catalog.Step{Verb: "template", File: "config.json", Dest: dest, Once: true}
	r := New(nil, t.TempDir(), false)
	if o := r.Run(context.Background(), c, step, testVars(t, cat, c, nil)); o.Status != Done {
		t.Fatalf("first write: %+v", o)
	}
	if err := os.WriteFile(dest, []byte(`{"changed":"in the program"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if o := r.Run(context.Background(), c, step, testVars(t, cat, c, nil)); o.Status != Done || !strings.Contains(o.Detail, "kept") {
		t.Fatalf("second run: %+v", o)
	}
	if b, _ := os.ReadFile(dest); string(b) != `{"changed":"in the program"}` {
		t.Errorf("a once template overwrote the program's own file: %s", b)
	}
}

// Backrest's starting config must be valid JSON with the chosen folders, and never hold the password.
func TestBackrestStartingConfig(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cat.Get("backrest")
	vars := testVars(t, cat, c, map[string]string{"backup_paths_json": `"/media/photos", "/hemb-data"`})
	dest := filepath.Join(t.TempDir(), "config.json")
	r := New(nil, t.TempDir(), false)
	if o := r.Run(context.Background(), c, catalog.Step{Verb: "template", File: "config.json", Dest: dest, Once: true}, vars); o.Status != Done {
		t.Fatalf("%+v", o)
	}
	b, _ := os.ReadFile(dest)
	if strings.Contains(string(b), "test-backrest_repo_password") {
		t.Fatalf("the backup password is in Backrest's config:\n%s", b)
	}
	var cfg struct {
		Instance string `json:"instance"`
		Repos    []struct {
			ID, URI        string
			Env            []string
			AutoInitialize bool `json:"autoInitialize"`
		} `json:"repos"`
		Plans []struct {
			Repo  string   `json:"repo"`
			Paths []string `json:"paths"`
		} `json:"plans"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatalf("not valid JSON: %v\n%s", err, b)
	}
	if cfg.Instance == "" || strings.Contains(cfg.Instance, "{") {
		t.Errorf("instance %q", cfg.Instance)
	}
	if len(cfg.Repos) != 1 || !cfg.Repos[0].AutoInitialize || cfg.Repos[0].URI != "/backup/"+cfg.Instance ||
		len(cfg.Repos[0].Env) != 1 || cfg.Repos[0].Env[0] != "RESTIC_PASSWORD=${BACKREST_REPO_PASSWORD}" {
		t.Errorf("repo: %+v", cfg.Repos)
	}
	if len(cfg.Plans) != 1 || cfg.Plans[0].Repo != cfg.Repos[0].ID || strings.Join(cfg.Plans[0].Paths, ",") != "/media/photos,/hemb-data" {
		t.Errorf("plan: %+v", cfg.Plans)
	}
}

func TestRunWithTextWaitsForThePerson(t *testing.T) {
	r := New(nil, t.TempDir(), false)
	r.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte("/mnt/x is not a mountpoint\n"), errors.New("exit status 32")
	}
	c := catalog.Component{ID: "x"}
	o := r.Run(context.Background(), c, catalog.Step{Verb: "run", Cmd: []string{"mountpoint", "{dir}"}, Text: "Mount {dir} first."}, map[string]string{"dir": "/mnt/x"})
	if o.Status != Manual || !o.Waits || o.Text != "Mount /mnt/x first." {
		t.Errorf("check with instructions: %+v", o)
	}
	o = r.Run(context.Background(), c, catalog.Step{Verb: "run", Cmd: []string{"mountpoint", "/mnt/x"}}, nil)
	if o.Status != Failed || o.Waits {
		t.Errorf("plain run: %+v", o)
	}
}

func TestLogRotationOverlay(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cat.Get("immich")
	var step catalog.Step
	for _, s := range c.Install {
		if s.Verb == "install" {
			step = s
		}
	}
	run := func(driver string, over map[string]string, practices *config.Practices) (Outcome, string) {
		t.Helper()
		cfg := config.Default()
		cfg.Practices = practices
		p := engine.Build(cfg, cat, sysinfo.Info{})
		v := p.Vars(&engine.Node{Instance: config.Instance{ID: c.ID, Install: true, Vars: over}, Component: c}, nil, nil)
		for _, o := range c.Options {
			if o.Type == "secret" {
				v[engine.SecretKey(o.Env)] = "x"
			}
		}
		r := New(nil, t.TempDir(), false)
		var up []string
		r.Exec = func(ctx context.Context, bin string, args ...string) ([]byte, error) {
			if args[0] == "info" {
				return []byte(driver + "\n"), nil
			}
			up = args
			return nil, nil
		}
		o := r.Run(context.Background(), c, step, v)
		b, _ := os.ReadFile(filepath.Join(r.StackDir, c.ID, "compose.hemb.yaml"))
		if (len(b) > 0) != strings.Contains(strings.Join(up, " "), "compose.hemb.yaml") {
			t.Errorf("the overlay file and the compose command disagree: %s / %v", b, up)
		}
		return o, string(b)
	}

	// The default: every service, including the optional machine-learning one from its overlay, gets 10m x 3.
	o, got := run("json-file", nil, nil)
	if o.Status != Done {
		t.Fatal(o.Detail)
	}
	for _, svc := range []string{"immich-server", "redis", "database", "immich-machine-learning"} {
		if !strings.Contains(got, "\n  "+svc+":\n    logging:\n      driver: json-file\n      options:\n        max-size: \"10m\"\n        max-file: \"3\"\n") {
			t.Errorf("%s has no log rotation:\n%s", svc, got)
		}
	}
	// Chosen values.
	if _, got := run("json-file", nil, &config.Practices{LogRotation: &config.LogRotation{MaxSize: "50m", MaxFile: 5}}); !strings.Contains(got, `max-size: "50m"`) || !strings.Contains(got, `max-file: "5"`) {
		t.Errorf("chosen size and count not used:\n%s", got)
	}
	// Turned off, or a daemon that logs somewhere else (the person's own choice): no overlay.
	if _, got := run("json-file", nil, &config.Practices{LogRotation: &config.LogRotation{Off: true}}); got != "" {
		t.Errorf("log_rotation false still wrote:\n%s", got)
	}
	if o, got := run("journald", nil, nil); got != "" || !strings.Contains(o.Detail, "journald") {
		t.Errorf("a journald daemon should be left alone and say so: %q\n%s", o.Detail, got)
	}
}

func TestServiceNames(t *testing.T) {
	got := ServiceNames("# top\nservices:\n  # a helper\n  one:\n    image: a\n    environment:\n      KEY: v\n  \"two\": # quoted\n    image: b\nnetworks:\n  default: {}\n")
	if strings.Join(got, ",") != "one,two" {
		t.Errorf("got %v", got)
	}
}
