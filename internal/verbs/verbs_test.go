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
