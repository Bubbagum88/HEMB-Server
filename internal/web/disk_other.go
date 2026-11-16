//go:build !linux

package web

func statDisk(path string) (size, free, dev uint64, ok bool) { return 0, 0, 0, false }
