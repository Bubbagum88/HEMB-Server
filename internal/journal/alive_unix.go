//go:build linux || darwin || freebsd || openbsd || netbsd

package journal

import (
	"errors"
	"syscall"
)

// alive: a process with this ID exists (signal 0 checks without sending anything; EPERM means it exists but
// belongs to someone else).
func alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
