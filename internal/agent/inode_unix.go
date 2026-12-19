//go:build unix

package agent

import (
	"io/fs"
	"syscall"
)

// inode names the file behind info, for finding hard links: ok only when it has more than one name.
func inode(info fs.FileInfo) ([2]uint64, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Nlink < 2 {
		return [2]uint64{}, false
	}
	return [2]uint64{uint64(st.Dev), uint64(st.Ino)}, true //nolint:unconvert // Dev's type differs between systems
}
