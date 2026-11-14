package backup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Bubbagum88/hemb-server/manager/internal/config"
)

// A real backup and restore test with restic. Runs when restic is installed (CI installs it).
func TestBackupAndRestore(t *testing.T) {
	if _, err := exec.LookPath("restic"); err != nil {
		t.Skip("restic not installed")
	}
	dir := t.TempDir()
	c := config.Default()
	c.DataDir, c.MediaDir = filepath.Join(dir, "data"), filepath.Join(dir, "media")
	c.Backup.Repo, c.Backup.PasswordFile = filepath.Join(dir, "repo"), filepath.Join(dir, "pw")
	c.Backup.Media = []string{"photos"}
	must(t, os.MkdirAll(filepath.Join(c.MediaDir, "photos"), 0o755))
	must(t, os.MkdirAll(filepath.Join(c.DataDir, "config", "mealie"), 0o755))
	for i, name := range []string{"beach.jpg", "birthday.jpg", "dog.png", "cake.jpg"} {
		must(t, os.WriteFile(filepath.Join(c.MediaDir, "photos", name), []byte(name+string(rune('a'+i))), 0o644))
	}
	must(t, os.WriteFile(filepath.Join(c.DataDir, "config", "mealie", "db.json"), []byte(`{"recipes":3}`), 0o644))
	must(t, os.WriteFile(c.Backup.PasswordFile, []byte("test-password\n"), 0o600))

	r := New(c, filepath.Join(dir, "status.json"))
	ctx := context.Background()
	must(t, r.Init(ctx))
	stopped := 0
	must(t, r.Run(ctx, func(stop bool) { stopped++ }))
	s := r.Status()
	if !s.OK || s.Snapshot == "" || s.TotalBytes == 0 || stopped != 2 {
		t.Fatalf("backup status %+v (stop/start calls %d)", s, stopped)
	}
	must(t, r.RestoreTest(ctx))
	if s = r.Status(); !s.RestoreOK {
		t.Fatalf("restore test: %s", s.RestoreMessage)
	}
	// a corrupted original must be caught: change a file's content but keep its size and time
	p := filepath.Join(c.MediaDir, "photos", "beach.jpg")
	fi, _ := os.Stat(p)
	for _, name := range []string{"beach.jpg", "birthday.jpg", "dog.png", "cake.jpg"} {
		q := filepath.Join(c.MediaDir, "photos", name)
		qi, _ := os.Stat(q)
		b, _ := os.ReadFile(q)
		b[0] ^= 0xff
		must(t, os.WriteFile(q, b, 0o644))
		must(t, os.Chtimes(q, qi.ModTime(), qi.ModTime()))
	}
	_ = fi
	db := filepath.Join(c.DataDir, "config", "mealie", "db.json")
	dbi, _ := os.Stat(db)
	must(t, os.WriteFile(db, []byte(`{"recipes":4}`), 0o644))
	must(t, os.Chtimes(db, dbi.ModTime(), dbi.ModTime()))
	if err := r.RestoreTest(ctx); err == nil {
		t.Fatal("restore test passed although every original file changed")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
