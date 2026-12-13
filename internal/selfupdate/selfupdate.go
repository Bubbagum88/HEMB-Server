// Package selfupdate puts a new build of HEMB in place of the running one: from HEMB's source code on this
// machine (git pull, go build), or from a build copied over from another computer. The new build is checked
// before it replaces the old one, the old one is kept beside it for a roll back, and the page's service is
// restarted so it runs the new build. Only HEMB itself is updated: the apps and their settings are untouched.
package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
)

// Module is HEMB's Go module: a source folder must hold this one, not some other Go program.
const Module = "github.com/Bubbagum88/hemb-server"

// Options say where the new build comes from and what to replace.
type Options struct {
	Exe     string // the program to replace (os.Executable)
	Src     string // HEMB's source folder (a git checkout); used when File is empty
	File    string // a build copied to this machine (built on another computer)
	Current string // the running version: nothing is built over again when the source is already at it
	Force   bool   // build and install even when the source didn't change
	Cache   string // GOCACHE when the environment has none (a service has no HOME)
	LowRAM  bool   // build one package at a time, so a small container doesn't run out of memory
	Restart bool   // restart the page's service afterwards
	NoWait  bool   // restart without waiting for it: the page restarting itself
}

// Result is what happened.
type Result struct {
	Old, New  string // versions
	Changed   bool   // a new build was put in place
	Restarted bool
	Note      string // why nothing changed, or what is left to do
}

// The machine's surroundings, replaced in tests.
var (
	run = func(ctx context.Context, env []string, dir, name string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	lookPath = exec.LookPath
	// serviceActive says whether hemb.service is running (and so whether a restart is needed).
	serviceActive = func(ctx context.Context) bool {
		_, err := run(ctx, os.Environ(), "", "systemctl", "is-active", "--quiet", "hemb.service")
		return err == nil
	}
	restart = func(ctx context.Context, noWait bool) error {
		args := []string{"restart", "hemb.service"}
		if noWait {
			args = []string{"restart", "--no-block", "hemb.service"}
		}
		out, err := run(ctx, os.Environ(), "", "systemctl", args...)
		if err != nil {
			return fmt.Errorf("systemctl restart hemb: %v: %s", err, out)
		}
		return nil
	}
)

// FindSource is the first of the folders that holds HEMB's source code; "" when none does.
func FindSource(candidates ...string) string {
	for _, d := range candidates {
		if d != "" && IsSource(d) == nil {
			return d
		}
	}
	return ""
}

// IsSource says why a folder isn't HEMB's source code (nil when it is).
func IsSource(dir string) error {
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return fmt.Errorf("%s has no go.mod: not HEMB's source code", dir)
	}
	first, _, _ := strings.Cut(string(b), "\n")
	if strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(first), "module")) != Module {
		return fmt.Errorf("%s holds another Go program, not HEMB", dir)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return fmt.Errorf("%s isn't a git checkout, so HEMB can't fetch new code there", dir)
	}
	return nil
}

// FindGo is the go command: on PATH, else where Go's own installer and Debian put it (a service's PATH often
// leaves /usr/local/go/bin out).
func FindGo() string {
	if p, err := lookPath("go"); err == nil {
		return p
	}
	for _, p := range []string{"/usr/local/go/bin/go", "/usr/lib/go/bin/go", "/snap/bin/go"} {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// Update fetches or takes the new build, checks it runs, puts it in place and restarts the service. log gets one
// line per step.
func Update(ctx context.Context, o Options, log func(string)) (Result, error) {
	res := Result{Old: o.Current}
	if o.Exe == "" {
		return res, errors.New("don't know which program to replace")
	}
	newBin := filepath.Join(filepath.Dir(o.Exe), ".hemb-new") // same folder: the swap is one rename
	defer os.Remove(newBin)
	if o.File != "" {
		log("taking the build " + o.File)
		if err := copyFile(o.File, newBin); err != nil {
			return res, err
		}
	} else {
		if err := IsSource(o.Src); err != nil {
			return res, err
		}
		v, changed, err := build(ctx, o, newBin, log)
		if err != nil {
			return res, err
		}
		if !changed {
			res.New, res.Note = o.Current, "already up to date ("+o.Current+"): nothing new in "+o.Src
			return res, nil
		}
		res.New = v
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	out, err := run(cctx, os.Environ(), "", newBin, "version")
	cancel()
	if err != nil || !strings.HasPrefix(out, "hemb ") {
		return res, fmt.Errorf("the new build doesn't run on this machine (%v: %s); the old one stays", err, firstLine(out))
	}
	res.New = strings.TrimPrefix(out, "hemb ")
	log("the new build runs: " + out)
	if err := swap(o.Exe, newBin); err != nil {
		return res, err
	}
	res.Changed = true
	log("installed " + o.Exe + " (the old build is kept as " + o.Exe + ".old: hemb update --rollback)")
	if o.Restart && serviceActive(ctx) {
		if err := restart(ctx, o.NoWait); err != nil {
			return res, err
		}
		res.Restarted = true
		log("restarted HEMB's page")
	} else if o.Restart {
		res.Note = "HEMB's page isn't running as a service: restart hemb serve yourself to use the new build"
	}
	return res, nil
}

// build pulls the newest code and builds it into dst. changed is false when the code is at the running version.
func build(ctx context.Context, o Options, dst string, log func(string)) (version string, changed bool, err error) {
	gobin := FindGo()
	if gobin == "" {
		return "", false, errors.New("the go command isn't installed here, so HEMB can't be built: install it (docs/install-by-hand.md section 5b), or build on another computer and use hemb update --file")
	}
	env := buildEnv(o.Cache)
	git := func(args ...string) (string, error) {
		// safe.directory: the checkout may belong to another user than the one updating (root under a service)
		return run(ctx, env, o.Src, "git", append([]string{"-c", "safe.directory=" + o.Src}, args...)...)
	}
	log("fetching the newest code in " + o.Src)
	if out, err := git("pull", "--ff-only"); err != nil {
		return "", false, fmt.Errorf("git pull in %s: %v: %s (local changes there? commit or drop them first)", o.Src, err, firstLine(out))
	}
	version, err = git("describe", "--tags", "--always", "--dirty")
	if err != nil || version == "" {
		return "", false, fmt.Errorf("git describe in %s: %v: %s", o.Src, err, version)
	}
	if version == o.Current && !o.Force {
		return version, false, nil
	}
	args := []string{"build", "-trimpath", "-ldflags", "-s -w -X main.version=" + version, "-o", dst}
	if o.LowRAM {
		args = append(args, "-p", "1")
	}
	args = append(args, "./cmd/hemb")
	log("building " + version + " (a few minutes on an old or small machine; it is working, not stuck)")
	if out, err := run(ctx, env, o.Src, gobin, args...); err != nil {
		return "", false, fmt.Errorf("go build: %v\n%s", err, out)
	}
	return version, true, nil
}

// buildEnv is the environment for git and go: a service has no HOME, and go needs somewhere for its cache. The
// build stays for the oldest CPUs HEMB supports (GOAMD64=v1 is Go's default; an inherited setting is dropped).
func buildEnv(cache string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GOAMD64=") {
			env = append(env, kv)
		}
	}
	if os.Getenv("HOME") == "" && os.Getenv("GOCACHE") == "" && os.Getenv("XDG_CACHE_HOME") == "" && cache != "" {
		env = append(env, "GOCACHE="+cache, "GOPATH="+filepath.Join(filepath.Dir(cache), "go"))
	}
	return append(env, "CGO_ENABLED=0")
}

// swap puts the new build in the old one's place in one rename, after keeping a copy of the old one as .old.
func swap(exe, newBin string) error {
	if err := copyFile(exe, exe+".old"); err != nil {
		return fmt.Errorf("couldn't keep the old build: %v", err)
	}
	if err := os.Rename(newBin, exe); err != nil {
		return fmt.Errorf("couldn't put the new build in place: %v", err)
	}
	return nil
}

// Rollback puts the build kept by the last update back.
func Rollback(ctx context.Context, exe string, doRestart bool, log func(string)) error {
	old := exe + ".old"
	if _, err := os.Stat(old); err != nil {
		return errors.New("there is no earlier build to go back to (" + old + ")")
	}
	tmp := filepath.Join(filepath.Dir(exe), ".hemb-new")
	defer os.Remove(tmp)
	if err := copyFile(old, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, exe); err != nil {
		return err
	}
	log("put the earlier build back in " + exe)
	if doRestart && serviceActive(ctx) {
		if err := restart(ctx, false); err != nil {
			return err
		}
		log("restarted HEMB's page")
	}
	return nil
}

// copyFile copies src to dst as an executable, synced to disk, so a power cut can't leave half a program.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, 0o755)
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// DefaultSource is where docs/install-by-hand.md puts HEMB's source code.
const DefaultSource = "/opt/hemb"

// rememberFile keeps the source folder the last update used, so the next one (and the page's button) finds it.
func rememberFile(state string) string { return filepath.Join(state, "hemb-source") }

// Source is HEMB's source folder on this machine: the one asked for, $HEMB_SRC, the one the last update used, or
// /opt/hemb; "" when none of them holds HEMB's source code.
func Source(state, asked string) string {
	if asked != "" {
		return asked // used as given, so a wrong folder is reported rather than skipped
	}
	var kept string
	if b, err := os.ReadFile(rememberFile(state)); err == nil {
		kept = strings.TrimSpace(string(b))
	}
	return FindSource(os.Getenv("HEMB_SRC"), kept, DefaultSource)
}

// Remember keeps the source folder for the next update.
func Remember(state, src string) error {
	if err := os.MkdirAll(state, 0o755); err != nil {
		return err
	}
	return atomicfile.Write(rememberFile(state), []byte(src+"\n"), 0o644)
}

// CacheDir is where go keeps its build cache when the environment names none.
func CacheDir(state string) string { return filepath.Join(state, "go-build") }
