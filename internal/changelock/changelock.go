// Package changelock makes sure only one HEMB command changes a machine at a time: an apply in a terminal, the web
// page's Install button, a remove, an agent installing for another machine, and edits to the config. Without it two
// applies could run docker compose and make secrets at the same moment, and two config edits could lose one change.
//
// The lock is the operating system's file lock (flock) on one file. The kernel lets go of it when the process
// ends for any reason, a crash, kill -9 or a power cut included, so a dead HEMB can never leave it stuck.
// Windows and other systems without flock get a lock that always succeeds (HEMB installs only on Linux).
package changelock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// machineWide is the lock every HEMB running as root on Linux shares, whatever config it reads: the web page, a
// terminal and an agent all change the same Docker. /run is cleared at boot, which is fine for a lock.
const machineWide = "/run/lock/hemb.lock"

// For is the lock file for a config: the machine-wide one when running as root on Linux, otherwise one in the
// config's state folder (a developer's or a laptop's HEMB, which only changes its own files).
func For(state string) string {
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		if st, err := os.Stat(filepath.Dir(machineWide)); err == nil && st.IsDir() {
			return machineWide
		}
	}
	return filepath.Join(state, "hemb.lock")
}

// Lock is a held lock. Release it when the change is done; it's also let go when the process ends.
type Lock struct {
	f *os.File
}

// Busy is returned when another HEMB holds the lock. Holder says what it is doing, as it wrote it.
type Busy struct {
	Holder string
}

func (b *Busy) Error() string {
	if b.Holder == "" {
		return "another HEMB command is changing this machine right now: try again when it finishes"
	}
	return "HEMB is busy: " + b.Holder + ". Try again when it finishes"
}

// IsBusy reports whether err means the lock is held by someone else.
func IsBusy(err error) bool {
	var b *Busy
	return errors.As(err, &b)
}

// Acquire takes the lock at path without waiting. what describes the change for whoever finds it busy
// ("hemb apply in a terminal"). The process ID and the start time are added.
func Acquire(path, what string) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	ok, err := tryLock(f)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("locking %s: %w", path, err)
	}
	if !ok {
		holder, _ := os.ReadFile(path)
		f.Close()
		return nil, &Busy{Holder: strings.TrimSpace(string(holder))}
	}
	// say who holds it, for the next one to find (the file stays the same, so the lock stays on it)
	note := fmt.Sprintf("%s (process %d, since %s)", what, os.Getpid(), time.Now().Format("15:04"))
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt([]byte(note+"\n"), 0)
	}
	return &Lock{f: f}, nil
}

// Release lets go of the lock. It's safe to call on nil and more than once.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	_ = l.f.Truncate(0)
	unlock(l.f)
	l.f.Close()
	l.f = nil
}
