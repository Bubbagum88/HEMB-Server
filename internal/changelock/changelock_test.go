package changelock

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func skipNoFlock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no flock on Windows; the lock always succeeds there")
	}
}

func TestSecondHolderIsBusy(t *testing.T) {
	skipNoFlock(t)
	path := filepath.Join(t.TempDir(), "state", "hemb.lock")
	l, err := Acquire(path, "hemb apply in a terminal")
	if err != nil {
		t.Fatal(err)
	}
	_, err = Acquire(path, "the web page's apply")
	if !IsBusy(err) {
		t.Fatalf("second acquire: got %v, want busy", err)
	}
	if !strings.Contains(err.Error(), "hemb apply in a terminal (process ") {
		t.Errorf("busy error doesn't say who holds it: %v", err)
	}
	l.Release()
	l.Release() // twice is fine
	l2, err := Acquire(path, "the web page's apply")
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	l2.Release()
	var nilLock *Lock
	nilLock.Release()
}

// TestLockDiesWithItsProcess: a HEMB killed mid-apply (kill -9, a crash, a power cut) never leaves the lock stuck.
func TestLockDiesWithItsProcess(t *testing.T) {
	skipNoFlock(t)
	if os.Getenv("HEMB_LOCK_CHILD") != "" {
		if _, err := Acquire(os.Getenv("HEMB_LOCK_CHILD"), "child"); err != nil {
			os.Exit(3)
		}
		os.Stdout.WriteString("held\n")
		select {} // wait to be killed
	}
	path := filepath.Join(t.TempDir(), "hemb.lock")
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockDiesWithItsProcess$")
	cmd.Env = append(os.Environ(), "HEMB_LOCK_CHILD="+path)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	if line != "held\n" {
		_ = cmd.Process.Kill()
		t.Fatalf("child didn't take the lock: %q", line)
	}
	if _, err := Acquire(path, "parent"); !IsBusy(err) {
		t.Fatalf("while the child holds it: got %v, want busy", err)
	}
	_ = cmd.Process.Kill() // like kill -9: no chance to release
	_ = cmd.Wait()
	l, err := Acquire(path, "parent")
	if err != nil {
		t.Fatalf("after the holder died: %v", err)
	}
	l.Release()
}

func TestForUsesStateFolderWhenNotRoot(t *testing.T) {
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		if got := For("/x/state"); got != machineWide && got != "/x/state/hemb.lock" {
			t.Fatalf("For as root = %s", got)
		}
		return
	}
	if got := For("/x/state"); got != filepath.Join("/x/state", "hemb.lock") {
		t.Fatalf("For = %s", got)
	}
}
