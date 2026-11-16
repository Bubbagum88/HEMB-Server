//go:build linux

package web

import "syscall"

func statDisk(path string) (size, free, dev uint64, ok bool) {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return 0, 0, 0, false
	}
	var s syscall.Stat_t
	if syscall.Stat(path, &s) == nil {
		dev = uint64(s.Dev)
	}
	return st.Blocks * uint64(st.Bsize), st.Bavail * uint64(st.Bsize), dev, true
}
