package paths

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// chdir moves into dir for one test and back afterwards (Go 1.22 has no t.Chdir).
func chdir(t *testing.T, dir string) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
}

func TestConfigEnvWins(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)
	if err := os.WriteFile("hemb.json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HEMB_CONFIG", "/somewhere/else.json")
	if got := Config(); got != "/somewhere/else.json" {
		t.Errorf("Config() = %q, want HEMB_CONFIG", got)
	}
}

func TestConfigInCurrentFolder(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)
	t.Setenv("HEMB_CONFIG", "")
	if err := os.WriteFile("hemb.json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Config()
	if !filepath.IsAbs(got) || filepath.Base(got) != "hemb.json" {
		t.Fatalf("Config() = %q, want an absolute path to ./hemb.json", got)
	}
	// compare real paths: the temp folder can sit behind a symlink (macOS /var -> /private/var)
	want, _ := filepath.EvalSymlinks(filepath.Join(dir, "hemb.json"))
	if real, _ := filepath.EvalSymlinks(got); real != want {
		t.Errorf("Config() = %q, want %q", real, want)
	}
}

func TestConfigFolderIsNotAFile(t *testing.T) {
	// a folder named hemb.json must not count as a config in the current folder
	dir := t.TempDir()
	chdir(t, dir)
	t.Setenv("HEMB_CONFIG", "")
	if err := os.Mkdir("hemb.json", 0o700); err != nil {
		t.Fatal(err)
	}
	if got := Config(); got == filepath.Join(dir, "hemb.json") {
		t.Errorf("Config() picked a folder: %q", got)
	}
}

func TestConfigFallsBackToUserFolder(t *testing.T) {
	if runtime.GOOS == "linux" && (os.Geteuid() == 0 || fileExists(systemConfig)) {
		t.Skip("root or a system config: the system path is expected here")
	}
	dir := t.TempDir()
	chdir(t, dir)
	t.Setenv("HEMB_CONFIG", "")
	ucd, err := os.UserConfigDir()
	if err != nil {
		t.Skip("no user config folder on this machine")
	}
	if got, want := Config(), filepath.Join(ucd, "hemb", "hemb.json"); got != want {
		t.Errorf("Config() = %q, want %q", got, want)
	}
}

func TestConfigSystemPathAsRoot(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("only as root on Linux")
	}
	chdir(t, t.TempDir())
	t.Setenv("HEMB_CONFIG", "")
	if got := Config(); got != systemConfig {
		t.Errorf("Config() as root = %q, want %q", got, systemConfig)
	}
}

func TestState(t *testing.T) {
	if got := State(systemConfig); got != systemState {
		t.Errorf("State(system) = %q, want %q", got, systemState)
	}
	cfg := filepath.Join("home", "me", ".config", "hemb", "hemb.json")
	if got, want := State(cfg), filepath.Join("home", "me", ".config", "hemb", "state"); got != want {
		t.Errorf("State(%q) = %q, want %q", cfg, got, want)
	}
}

func TestResolve(t *testing.T) {
	cfg := filepath.Join("cfgdir", "hemb.json")
	cases := []struct{ p, want string }{
		{"", ""},
		{"ha-token", filepath.Join("cfgdir", "ha-token")},
		{filepath.Join("secrets", "x.y"), filepath.Join("cfgdir", "secrets", "x.y")},
		{"/etc/hemb/ha-token", "/etc/hemb/ha-token"}, // Linux-style absolute paths stay as they are, even on Windows
	}
	for _, c := range cases {
		if got := Resolve(cfg, c.p); got != c.want {
			t.Errorf("Resolve(%q, %q) = %q, want %q", cfg, c.p, got, c.want)
		}
	}
}
