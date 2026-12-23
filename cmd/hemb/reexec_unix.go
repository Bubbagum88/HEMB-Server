//go:build !windows

package main

import (
	"os"
	"syscall"
)

// reexec replaces this process with the program at exe, with the same arguments and environment: the agent
// starts again as a build an update just put in place, keeping its process (and so its service) as it is.
func reexec(exe string) error {
	return syscall.Exec(exe, os.Args, os.Environ())
}
