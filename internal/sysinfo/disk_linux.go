//go:build linux

package sysinfo

import "syscall"

// Disk reports the size and free space (bytes) of the filesystem holding path, and its device number
// (two paths on the same filesystem share it).
func Disk(path string) (size, free, dev uint64, ok bool) {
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

// fileGID is the group that owns a file (-1 if it can't be read).
func fileGID(path string) int {
	var s syscall.Stat_t
	if syscall.Stat(path, &s) != nil {
		return -1
	}
	return int(s.Gid)
}
