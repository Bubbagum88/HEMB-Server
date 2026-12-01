package faulttest

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
)

// Two scenarios for the harness itself: one that checks before it changes (safe to run again), one that doesn't
// (each run adds a line). Walk must find no difference in the first and some in the second.
var scenarios = map[string]Scenario{
	"idempotent": func(t *testing.T, dir string) {
		d := NewDocker(dir)
		f := filepath.Join(dir, "stack", "compose.yaml")
		if b, _ := os.ReadFile(f); string(b) != "services: {}\n" {
			if err := atomicfile.Write(f, []byte("services: {}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := d.Exec(context.Background(), "docker", "compose", "-p", "x", "-f", f, "up", "-d"); err != nil {
			t.Log("up failed:", err) // a failed step; the next run tries again
		}
	},
	"appends": func(t *testing.T, dir string) {
		f := filepath.Join(dir, "log")
		b, _ := os.ReadFile(f)
		if err := atomicfile.Write(f, append(b, "ran\n"...), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := atomicfile.Write(filepath.Join(dir, "done"), []byte("yes\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	},
}

func TestFaultChild(t *testing.T) { Child(t, scenarios) }

func compare(diffs *int) func(t *testing.T, point, ref, got, _ string) {
	return func(t *testing.T, point, ref, got, _ string) {
		if d := Diff(Read(t, ref), Read(t, got), nil); len(d) > 0 {
			*diffs++
		}
	}
}

func TestWalkPassesIdempotentScenario(t *testing.T) {
	var diffs int
	n := Walk(t, "idempotent", func(*testing.T, string) {}, compare(&diffs))
	if n != 4 || diffs != 0 {
		t.Fatalf("points %d (want 4: two for the write, two for docker), differences %d", n, diffs)
	}
	if got := NewDocker(t.TempDir()).Projects(); len(got) != 0 {
		t.Fatalf("a new Docker runs nothing: %v", got)
	}
	diffs = 0
	if n := WalkFailures(t, "idempotent", func(*testing.T, string) {}, compare(&diffs)); n != 1 || diffs != 0 {
		t.Fatalf("failures walked %d (want 1), differences %d", n, diffs)
	}
}

func TestWalkCatchesScenarioThatIsntSafeToRepeat(t *testing.T) {
	var diffs int
	Walk(t, "appends", func(*testing.T, string) {}, compare(&diffs))
	if diffs == 0 {
		t.Fatal("a scenario that adds a line on every run must differ after a cut and a second run")
	}
}
