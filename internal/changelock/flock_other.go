//go:build !(linux || darwin || freebsd || openbsd || netbsd)

package changelock

import "os"

// Elsewhere (Windows) HEMB doesn't install software, so there is nothing to keep apart.
func tryLock(*os.File) (bool, error) { return true, nil }

func unlock(*os.File) {}
