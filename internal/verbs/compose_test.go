package verbs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// vars for one component as HEMB would build them, with every option at its default, then overrides.
func testVars(t *testing.T, cat *catalog.Catalog, c catalog.Component, over map[string]string) map[string]string {
	t.Helper()
	cfg := config.Default()
	cfg.ServerIP = "192.168.1.50"
	p := engine.Build(cfg, cat, sysinfo.Info{})
	v := p.Vars(&engine.Node{Instance: config.Instance{ID: c.ID, Install: true, Vars: over}, Component: c, Host: "192.168.1.50"}, nil, nil)
	for _, o := range c.Options {
		if o.Type == "secret" {
			v[engine.SecretKey(o.Env)] = "test-" + strings.ToLower(o.Env)
		}
	}
	return v
}

// Every compose file in the catalog, with every overlay, must be valid to Docker Compose itself.
// Runs where docker is installed (CI); skipped elsewhere.
func TestEveryInstallIsValidCompose(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed")
	}
	if out, err := exec.Command("docker", "compose", "version").CombinedOutput(); err != nil {
		t.Skipf("docker compose not available: %s", out)
	}
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cat.List {
		var step *catalog.Step
		for i := range c.Install {
			if c.Install[i].Verb == "install" {
				step = &c.Install[i]
			}
		}
		if step == nil {
			continue
		}
		cases := []map[string]string{nil}
		for _, o := range c.Options {
			for val := range o.Overlay {
				cases = append(cases, map[string]string{o.Name: val})
			}
		}
		for _, over := range cases {
			name := c.ID
			for k, v := range over {
				name += "/" + k + "=" + v
			}
			t.Run(name, func(t *testing.T) {
				r := New(nil, t.TempDir(), false)
				var got string
				r.Exec = func(ctx context.Context, bin string, args ...string) ([]byte, error) {
					if args[0] == "info" { // the daemon's log driver: the default, so the log rotation overlay is validated too
						return []byte("json-file\n"), nil
					}
					// swap "up -d --remove-orphans" for "config -q": validate, don't start anything
					for i, a := range args {
						if a == "up" {
							args = append(append([]string{}, args[:i]...), "config", "-q")
							break
						}
					}
					out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
					got = string(out)
					return out, err
				}
				o := r.Run(context.Background(), c, *step, testVars(t, cat, c, over))
				if o.Status != Done {
					t.Fatalf("%s: %s\n%s", o.Status, o.Detail, got)
				}
				// No {var} left unexpanded in what HEMB wrote (${ENV} is Compose's own and fine).
				files, _ := filepath.Glob(filepath.Join(r.StackDir, c.ID, "*.yaml"))
				for _, f := range files {
					b, _ := os.ReadFile(f)
					s := strings.ReplaceAll(string(b), "${", "$(")
					if i := strings.Index(s, "{"); i >= 0 && !strings.Contains(s[i:min(i+40, len(s))], "[") {
						t.Errorf("%s: unexpanded %q", filepath.Base(f), s[i:min(i+30, len(s))])
					}
				}
			})
		}
	}
}

// Secrets reach only the .env file (mode 0600), never the compose files.
func TestSecretsOnlyInEnvFile(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cat.Get("immich")
	r := New(nil, t.TempDir(), false)
	r.Exec = func(ctx context.Context, bin string, args ...string) ([]byte, error) { return nil, nil }
	step := c.Install[0]
	for _, s := range c.Install {
		if s.Verb == "install" {
			step = s
		}
	}
	v := testVars(t, cat, c, nil)
	if o := r.Run(context.Background(), c, step, v); o.Status != Done {
		t.Fatal(o.Detail)
	}
	dir := filepath.Join(r.StackDir, "immich")
	env, err := os.ReadFile(filepath.Join(dir, ".env"))
	if err != nil || !strings.Contains(string(env), "DB_PASSWORD=test-db_password") {
		t.Fatalf(".env = %q, %v", env, err)
	}
	if st, _ := os.Stat(filepath.Join(dir, ".env")); st.Mode().Perm() != 0o600 {
		t.Errorf(".env mode %v, want 0600", st.Mode().Perm())
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if len(files) != 2 { // compose.yaml + compose.ml.yaml (machine learning is on by default)
		t.Errorf("want base + ML overlay, got %v", files)
	}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if strings.Contains(string(b), "test-db_password") {
			t.Errorf("%s contains the secret", f)
		}
	}
}
