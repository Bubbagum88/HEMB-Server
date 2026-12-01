// Package atomicfile writes files so that a power cut or a crash leaves either the old file or the new one,
// never an empty or half-written one. HEMB often runs on machines without a battery, and some of what it
// writes can't be made again: a generated database password that a database was already set up with, the
// install ledger that says which folders HEMB made, the web page's access key.
package atomicfile

import (
	"os"
	"path/filepath"
)

// Hook, when set, is called with the file once its temporary copy is on the disk (renamed false) and once it has
// replaced path (renamed true). Only the fault-injection tests (internal/faulttest) set it, to cut the power at
// exactly those moments.
var Hook func(path string, renamed bool)

// Write replaces path with data: it writes a temporary file in the same folder, flushes it to the disk,
// renames it over path and flushes the folder, so the rename itself survives a power cut. The folder is made
// (mode 0755) when missing; use MkdirAll first for a stricter mode. The file gets perm exactly, whatever the
// umask or an older copy had.
func Write(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".hemb-tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err := f.Chmod(perm); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if Hook != nil {
		Hook(path, false)
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	syncDir(dir)
	if Hook != nil {
		Hook(path, true)
	}
	return nil
}

// syncDir flushes a folder's entries (the rename) to the disk. Best effort: Windows can't open a folder for
// this, and a filesystem that can't sync a folder still has the file's contents on the disk.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}
