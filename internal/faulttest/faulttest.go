// Package faulttest cuts the power on HEMB in tests: it runs a scenario (an apply, a remove, making a guest) in a
// child process and ends that process at the Nth crash point, with no deferred cleanup, the way a power cut or
// kill -9 would. What survives is only what was on the disk. The test then runs the scenario again, as a person
// pressing Resume would, and compares the end state with a run that was never interrupted.
//
// Crash points are every file HEMB writes (atomicfile: once the temporary copy is on the disk, once it has
// replaced the old file) and every command and request to the outside (before it and after it), through the fakes
// here. A scenario that reaches no Nth point finishes normally, which ends the walk.
//
// A package that uses it has one test that serves as the child:
//
//	func TestFaultChild(t *testing.T) { faulttest.Child(t, scenarios) }
//
// and its fault tests call Walk with the same scenarios. Only tests import this package.
package faulttest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
)

// CrashCode is the exit code of a child that lost its power at the chosen point.
const CrashCode = 77

const (
	envScenario = "HEMB_FAULT_SCENARIO"
	envDir      = "HEMB_FAULT_DIR"
	envAt       = "HEMB_FAULT_AT"
	envTrace    = "HEMB_FAULT_TRACE"
	envFail     = "HEMB_FAULT_FAIL"
)

// Scenario does one piece of HEMB's work in dir, the whole world it may touch. It runs in a child process; it
// fails by calling t.Fatal. Running it again on the same dir must finish the work (that's what's being tested).
type Scenario func(t *testing.T, dir string)

var (
	mu     sync.Mutex
	count  int
	at     int
	trace  *os.File
	active bool
	fail   bool // the Nth point fails instead of cutting the power
)

// Point is a crash point: in a child set to crash at the Nth point, the Nth call ends the process at once. In a
// child set to fail there instead (WalkFailures), the Nth call returns true and the caller fails that command.
// Outside a child it does nothing. what names the point in the trace.
func Point(what string) (failHere bool) {
	mu.Lock()
	defer mu.Unlock()
	if !active {
		return false
	}
	count++
	if trace != nil {
		fmt.Fprintf(trace, "%d %s\n", count, what)
		_ = trace.Sync()
	}
	if count == at {
		if fail {
			return true
		}
		os.Exit(CrashCode) // no deferred functions, no flushing: the power is gone
	}
	return false
}

// Child is the body of a package's TestFaultChild: in a child process started by Walk it runs the named scenario
// with crash points on; in an ordinary test run it does nothing.
func Child(t *testing.T, scenarios map[string]Scenario) {
	name := os.Getenv(envScenario)
	if name == "" {
		t.Skip("only runs as the child of a fault test")
	}
	sc, ok := scenarios[name]
	if !ok {
		t.Fatalf("no scenario %q", name)
	}
	n, _ := strconv.Atoi(os.Getenv(envAt))
	if f, err := os.OpenFile(os.Getenv(envTrace), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		trace = f
	}
	mu.Lock()
	active, at, count, fail = true, n, 0, os.Getenv(envFail) != ""
	mu.Unlock()
	atomicfile.Hook = func(path string, renamed bool) {
		if renamed {
			Point("wrote " + path)
		} else {
			Point("about to replace " + path)
		}
	}
	sc(t, os.Getenv(envDir))
}

// run starts the child: the scenario in dir, crashing at point at (0: never). It reports whether the child
// crashed, and the trace of points it passed.
func run(t *testing.T, scenario, dir string, at int, failing bool) (crashed bool, points []string) {
	t.Helper()
	tr := filepath.Join(t.TempDir(), "trace")
	cmd := exec.Command(os.Args[0], "-test.run=^TestFaultChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), envScenario+"="+scenario, envDir+"="+dir, envAt+"="+strconv.Itoa(at), envTrace+"="+tr)
	if failing {
		cmd.Env = append(cmd.Env, envFail+"=1")
	}
	out, err := cmd.CombinedOutput()
	b, _ := os.ReadFile(tr)
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l != "" {
			points = append(points, l)
		}
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == CrashCode {
		return true, points
	}
	if err != nil {
		t.Fatalf("%s (crash at %d) failed:\n%s", scenario, at, out)
	}
	if strings.Contains(string(out), "--- SKIP") || !strings.Contains(string(out), "PASS") {
		t.Fatalf("%s didn't run in the child:\n%s", scenario, out)
	}
	return false, points
}

// Walk is the fault test: it runs the scenario once without interruption to get the reference state, then for
// every crash point N: copies the starting state, runs the scenario cut off at N, runs it again to the end, and
// asks same whether that end state matches the reference. setup makes the starting state in a fresh folder.
// It returns the number of crash points walked.
func Walk(t *testing.T, scenario string, setup func(t *testing.T, dir string), same func(t *testing.T, point string, ref, got, atCrash string)) int {
	t.Helper()
	ref := t.TempDir()
	setup(t, ref)
	_, points := run(t, scenario, ref, 0, false)
	if len(points) == 0 {
		t.Fatalf("%s passed no crash points", scenario)
	}
	for n := 1; n <= len(points); n++ {
		dir := t.TempDir()
		setup(t, dir)
		crashed, _ := run(t, scenario, dir, n, false)
		if !crashed {
			t.Fatalf("%s: no crash at point %d (%s): the scenario doesn't do the same each run", scenario, n, points[n-1])
		}
		atCrash := t.TempDir()
		if err := os.CopyFS(atCrash, os.DirFS(dir)); err != nil {
			t.Fatal(err)
		}
		if crashed, _ := run(t, scenario, dir, 0, false); crashed {
			t.Fatalf("%s: crashed while resuming", scenario)
		}
		same(t, points[n-1], ref, dir, atCrash)
	}
	return len(points)
}

// WalkFailures is Walk for failures instead of power cuts: at every command to the outside (the "before" points of
// the fakes) that command fails, the scenario goes on as HEMB would (a failed step), and then runs again, as a
// person pressing Retry would. The end state must match the reference.
func WalkFailures(t *testing.T, scenario string, setup func(t *testing.T, dir string), same func(t *testing.T, point string, ref, got, atFail string)) int {
	t.Helper()
	ref := t.TempDir()
	setup(t, ref)
	_, points := run(t, scenario, ref, 0, false)
	walked := 0
	for n := 1; n <= len(points); n++ {
		if _, what, _ := strings.Cut(points[n-1], " "); !strings.HasPrefix(what, "before ") {
			continue
		}
		walked++
		dir := t.TempDir()
		setup(t, dir)
		if crashed, _ := run(t, scenario, dir, n, true); crashed {
			t.Fatalf("%s: crashed while failing at %s", scenario, points[n-1])
		}
		atFail := t.TempDir()
		if err := os.CopyFS(atFail, os.DirFS(dir)); err != nil {
			t.Fatal(err)
		}
		run(t, scenario, dir, 0, false)
		same(t, points[n-1], ref, dir, atFail)
	}
	return walked
}
