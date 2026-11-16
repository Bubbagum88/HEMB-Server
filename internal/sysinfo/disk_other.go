//go:build !linux

package sysinfo

func Disk(path string) (size, free, dev uint64, ok bool) { return 0, 0, 0, false }

func fileGID(path string) int { return -1 }
