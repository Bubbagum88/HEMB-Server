//go:build !unix

package agent

import "io/fs"

// inode: hard links aren't looked for on this system; each name is copied as its own file.
func inode(fs.FileInfo) ([2]uint64, bool) { return [2]uint64{}, false }
