package journal

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/events"
)

func fakeBoot(t *testing.T, id string) {
	t.Helper()
	f := filepath.Join(t.TempDir(), "boot_id")
	if err := os.WriteFile(f, []byte(id+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := bootIDFile
	bootIDFile = f
	t.Cleanup(func() { bootIDFile = old })
}

func TestFinishedJobIsNotInterrupted(t *testing.T) {
	fakeBoot(t, "boot-1")
	state := t.TempDir()
	j, err := Start(state, Apply, []string{"jellyfin"}, []string{"--prune"}, "terminal", events.Me)
	if err != nil {
		t.Fatal(err)
	}
	j.Step(Step{Component: "jellyfin", Label: "install step 1 (install)", Status: "done"})
	job, _ := Last(state)
	if in, _ := job.Interrupted(); in || job.Status != Running {
		t.Fatalf("a job running in this process isn't interrupted: %+v", job)
	}
	j.Finish(false)
	job, ok := Last(state)
	if in, _ := job.Interrupted(); !ok || in || job.Status != Done || job.LastStep() != "jellyfin: install step 1 (install)" || job.Args[0] != "--prune" {
		t.Fatalf("%+v", job)
	}
	if err := Dismiss(state, events.Me); err == nil {
		t.Error("a finished job can't be dismissed")
	}
	var nilJ *Journal
	nilJ.Step(Step{})
	nilJ.Finish(true)
}

func TestStoppedJob(t *testing.T) {
	fakeBoot(t, "boot-1")
	state := t.TempDir()
	j, _ := Start(state, Remove, []string{"plex"}, nil, "web", events.Me)
	j.Finish(true)
	job, _ := Last(state)
	if in, why := job.Interrupted(); !in || !strings.Contains(why, "stopped before it finished") {
		t.Fatalf("Ctrl-C: %v %q", in, why)
	}
	if !strings.HasPrefix(job.Describe(), "the removal of plex from the web page") {
		t.Errorf("describe: %q", job.Describe())
	}
	if err := Dismiss(state, events.Me); err != nil {
		t.Fatal(err)
	}
	if job, _ := Last(state); job.Status != Dismissed {
		t.Fatalf("dismissed: %+v", job)
	}
	if job, _ := Last(state); func() bool { in, _ := job.Interrupted(); return in }() {
		t.Error("a dismissed job isn't offered again")
	}
}

func TestPowerCutIsSeenAfterRestart(t *testing.T) {
	fakeBoot(t, "boot-1")
	state := t.TempDir()
	j, _ := Start(state, Cluster, nil, nil, "terminal", events.Me)
	j.Step(Step{Component: "hemb-media", Label: "creating CT 102 on pve2", Status: "done"})
	// the power goes: no Finish. The machine comes back with a new boot ID.
	fakeBoot(t, "boot-2")
	job, _ := Last(state)
	in, why := job.Interrupted()
	if !in || !strings.Contains(why, "restarted") || job.LastStep() != "hemb-media: creating CT 102 on pve2" {
		t.Fatalf("%v %q %+v", in, why, job)
	}
}

func TestCrashIsSeenByTheNextProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no process check on Windows")
	}
	fakeBoot(t, "boot-1")
	state := t.TempDir()
	if _, err := Start(state, Apply, nil, nil, "web", events.Me); err != nil {
		t.Fatal(err)
	}
	// it was another process, which has ended without finishing (a crash, kill -9)
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	job, _ := Last(state)
	job.PID = cmd.Process.Pid
	b := &Journal{path: Path(state), job: job}
	if err := b.save(); err != nil {
		t.Fatal(err)
	}
	job, _ = Last(state)
	if in, why := job.Interrupted(); !in || !strings.Contains(why, "HEMB stopped") {
		t.Fatalf("%v %q", in, why)
	}
}

func TestKeepsTheLastSteps(t *testing.T) {
	fakeBoot(t, "boot-1")
	state := t.TempDir()
	j, _ := Start(state, Apply, nil, nil, "web", events.Me)
	for i := 0; i < keepSteps+50; i++ {
		j.Step(Step{Component: "app", Label: "step"})
	}
	if job, _ := Last(state); len(job.Steps) != keepSteps {
		t.Fatalf("kept %d steps", len(job.Steps))
	}
	if _, ok := Last(t.TempDir()); ok {
		t.Error("no journal: no job")
	}
}
