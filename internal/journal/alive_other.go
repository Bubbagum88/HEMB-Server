//go:build !(linux || darwin || freebsd || openbsd || netbsd)

package journal

// HEMB doesn't change machines elsewhere, so a job there is only ever this process's.
func alive(int) bool { return false }
