//go:build !unix

package live

import "os/exec"

// HEMB installs only on Linux: elsewhere a stopped command is simply ended.
func ownGroup(*exec.Cmd)  {}
func killGroup(*exec.Cmd) {}
