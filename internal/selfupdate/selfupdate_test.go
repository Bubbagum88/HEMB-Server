package selfupdate

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// fakeBuild writes a stand-in for a HEMB build: a script that answers "version" like hemb does.
func fakeBuild(t *testing.T, path, version string) {
	t.Helper()
	body := "#!/bin/sh\necho hemb " + version + "\n"
	if version == "" {
		body = "#!/bin/sh\nexit 3\n" // a build that doesn't run here (wrong CPU, cut-off copy)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

type fakes struct {
	calls     []string
	describe  string
	pullErr   error
	active    bool
	restarted int
}

// install replaces git, go and systemctl; anything else (the new build's "version") really runs.
func (f *fakes) install(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in builds are shell scripts")
	}
	oldRun, oldActive, oldRestart, oldLook := run, serviceActive, restart, lookPath
	t.Cleanup(func() { run, serviceActive, restart, lookPath = oldRun, oldActive, oldRestart, oldLook })
	lookPath = func(string) (string, error) { return "/usr/bin/go", nil }
	run = func(ctx context.Context, env []string, dir, name string, args ...string) (string, error) {
		f.calls = append(f.calls, name+" "+strings.Join(args, " "))
		switch {
		case name == "git" && slices.Contains(args, "pull"):
			return "", f.pullErr
		case name == "git" && slices.Contains(args, "describe"):
			return f.describe, nil
		case name == "/usr/bin/go":
			out := args[slices.Index(args, "-o")+1]
			fakeBuild(t, out, f.describe)
			return "", nil
		}
		return oldRun(ctx, env, dir, name, args...)
	}
	serviceActive = func(context.Context) bool { return f.active }
	restart = func(context.Context, bool) error { f.restarted++; return nil }
}

func source(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "go.mod"), []byte("module "+Module+"\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(d, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

func exe(t *testing.T, version string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "hemb")
	fakeBuild(t, p, version)
	return p
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUpdateFromSource(t *testing.T) {
	f := &fakes{describe: "v0.2-3-gabc", active: true}
	f.install(t)
	e := exe(t, "v0.1")
	res, err := Update(context.Background(), Options{Exe: e, Src: source(t), Current: "v0.1", LowRAM: true, Restart: true}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.New != "v0.2-3-gabc" || !res.Restarted || f.restarted != 1 {
		t.Fatalf("result %+v, restarts %d", res, f.restarted)
	}
	if !strings.Contains(read(t, e), "v0.2-3-gabc") || !strings.Contains(read(t, e+".old"), "v0.1") {
		t.Fatal("the new build isn't in place, or the old one wasn't kept")
	}
	var built string
	for _, c := range f.calls {
		if strings.HasPrefix(c, "/usr/bin/go build") {
			built = c
		}
	}
	if !strings.Contains(built, "-X main.version=v0.2-3-gabc") || !strings.Contains(built, "-p 1") || !strings.HasSuffix(built, "./cmd/hemb") {
		t.Fatalf("go build call: %q", built)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(e), ".hemb-new")); !os.IsNotExist(err) {
		t.Fatal("the temporary build was left behind")
	}
}

func TestUpdateNothingNew(t *testing.T) {
	f := &fakes{describe: "v0.1", active: true}
	f.install(t)
	e := exe(t, "v0.1")
	res, err := Update(context.Background(), Options{Exe: e, Src: source(t), Current: "v0.1", Restart: true}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed || f.restarted != 0 || !strings.Contains(res.Note, "already up to date") {
		t.Fatalf("result %+v", res)
	}
	for _, c := range f.calls {
		if strings.Contains(c, " build ") {
			t.Fatal("built although nothing changed")
		}
	}
	if _, err := os.Stat(e + ".old"); !os.IsNotExist(err) {
		t.Fatal("touched the program although nothing changed")
	}
}

func TestUpdateBrokenBuildKeepsOld(t *testing.T) {
	f := &fakes{active: true}
	f.install(t)
	e := exe(t, "v0.1")
	bad := filepath.Join(t.TempDir(), "hemb-from-desktop")
	fakeBuild(t, bad, "")
	if _, err := Update(context.Background(), Options{Exe: e, File: bad, Current: "v0.1", Restart: true}, func(string) {}); err == nil ||
		!strings.Contains(err.Error(), "doesn't run") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(read(t, e), "v0.1") || f.restarted != 0 {
		t.Fatal("a build that doesn't run replaced the old one")
	}
}

func TestUpdateFromFileThenRollback(t *testing.T) {
	f := &fakes{active: false}
	f.install(t)
	e := exe(t, "v0.1")
	nb := filepath.Join(t.TempDir(), "hemb")
	fakeBuild(t, nb, "v0.3")
	res, err := Update(context.Background(), Options{Exe: e, File: nb, Current: "v0.1", Restart: true}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Restarted || !strings.Contains(res.Note, "isn't running as a service") {
		t.Fatalf("result %+v", res)
	}
	if err := Rollback(context.Background(), e, true, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, e), "v0.1") {
		t.Fatal("rollback didn't put the old build back")
	}
}

func TestUpdatePullFails(t *testing.T) {
	f := &fakes{describe: "v0.2", pullErr: os.ErrPermission}
	f.install(t)
	e := exe(t, "v0.1")
	if _, err := Update(context.Background(), Options{Exe: e, Src: source(t), Current: "v0.1"}, func(string) {}); err == nil ||
		!strings.Contains(err.Error(), "git pull") {
		t.Fatalf("err = %v", err)
	}
}

func TestIsSource(t *testing.T) {
	if err := IsSource(source(t)); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	_ = os.WriteFile(filepath.Join(other, "go.mod"), []byte("module example.com/other\n"), 0o644)
	_ = os.Mkdir(filepath.Join(other, ".git"), 0o755)
	if IsSource(other) == nil || IsSource(t.TempDir()) == nil {
		t.Fatal("took a folder that isn't HEMB's source")
	}
	noGit := t.TempDir()
	_ = os.WriteFile(filepath.Join(noGit, "go.mod"), []byte("module "+Module+"\n"), 0o644)
	if IsSource(noGit) == nil {
		t.Fatal("took a folder that isn't a git checkout")
	}
}

func TestSourceRemembered(t *testing.T) {
	t.Setenv("HEMB_SRC", "")
	state, src := t.TempDir(), source(t)
	if got := Source(state, ""); got != "" && got != DefaultSource {
		t.Fatalf("Source = %q before any update", got)
	}
	if err := Remember(state, src); err != nil {
		t.Fatal(err)
	}
	if got := Source(state, ""); got != src {
		t.Fatalf("Source = %q, want the remembered %q", got, src)
	}
	if got := Source(state, "/asked"); got != "/asked" {
		t.Fatalf("Source = %q, want the folder asked for", got)
	}
}

func TestBuildEnvService(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("GOCACHE", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("GOAMD64", "v3")
	env := buildEnv("/var/lib/hemb/go-build")
	if !slices.Contains(env, "GOCACHE=/var/lib/hemb/go-build") || !slices.Contains(env, "CGO_ENABLED=0") {
		t.Fatalf("env %v", env)
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, "GOAMD64=") {
			t.Fatal("kept GOAMD64: the build must run on the oldest CPUs")
		}
	}
}
