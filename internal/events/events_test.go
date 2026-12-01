package events

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAddKeepsRecentAndRotatesTheFile(t *testing.T) {
	dir := t.TempDir()
	oldFile, oldMax := File, MaxBytes
	defer func() { File, MaxBytes = oldFile, oldMax }()
	File, MaxBytes = filepath.Join(dir, "state", "events.jsonl"), 2000
	for i := 0; i < 200; i++ {
		Add("info", strings.Repeat("x", 50))
	}
	if r := Recent(5); len(r) != 5 || r[0].Level != "info" {
		t.Fatalf("recent: %+v", r)
	}
	for _, f := range []string{File, File + ".1", File + ".2", File + ".3"} {
		st, err := os.Stat(f)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if st.Size() > MaxBytes+200 {
			t.Errorf("%s is %d bytes", f, st.Size())
		}
	}
	if _, err := os.Stat(File + ".4"); !os.IsNotExist(err) {
		t.Error("more than 3 old files kept")
	}
	File = ""
	Add("info", "memory only") // no file: nothing written, nothing fails
}
