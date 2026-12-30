package setupcopy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

func read1(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// a machine: a config folder and a data folder, with one app, a secret and a Home Assistant token.
func machine(t *testing.T) (cfgPath, data string) {
	t.Helper()
	root := t.TempDir()
	cfgPath, data = filepath.Join(root, "etc", "hemb.json"), filepath.Join(root, "data")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	c := config.Default().WithPath(cfgPath)
	c.ServerName, c.ServerIP = "attic", "203.0.113.7"
	c.DataDir, c.MediaDir, c.DownloadsDir = data, filepath.Join(data, "media"), "/elsewhere/downloads"
	c.Components = []config.Instance{{ID: "immich", Install: true}}
	if err := c.Save(cfgPath); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSecret("immich", "db_password", "s3cret"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.TokenPath(), []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath, data
}

func TestSaveAndRestoreOnAnotherDisk(t *testing.T) {
	cfgPath, data := machine(t)
	if err := Save(cfgPath); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{Dir, Dir + "/hemb.json", Dir + "/secrets/immich.db_password"} {
		st, err := os.Stat(filepath.Join(data, p))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s can be read by others: %v", p, st.Mode())
		}
	}

	// the system drive is gone; the data drive is mounted somewhere else on the new machine
	moved := filepath.Join(t.TempDir(), "newdisk")
	if err := os.Rename(data, moved); err != nil {
		t.Fatal(err)
	}
	c, err := At(moved)
	if err != nil {
		t.Fatal(err)
	}
	if c.DataDir != moved || c.Secrets != 1 || c.Saved.IsZero() {
		t.Fatalf("found %+v", c)
	}
	fresh := filepath.Join(t.TempDir(), "hemb.json")
	if err := c.Restore(fresh, ""); err != nil {
		t.Fatal(err)
	}
	got, err := config.Load(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if got.DataDir != moved || got.MediaDir != moved+"/media" || got.DownloadsDir != "/elsewhere/downloads" || got.ServerIP != "" || got.Home.Kind != "reinstall" {
		t.Errorf("restored config: %+v", got)
	}
	if v, _ := got.Secret("immich", "db_password"); v != "s3cret" || got.Token() != "tok" {
		t.Errorf("secret %q, token %q", v, got.Token())
	}
	if err := c.Restore(fresh, ""); err == nil {
		t.Error("restored over a setup that's there")
	}
	// it's the same setup from here on, so its copy is updated in place
	if err := Save(fresh); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(moved, Dir+".before-*")); len(left) != 0 {
		t.Errorf("its own copy was moved aside: %v", left)
	}
}

func TestSaveKeepsAnotherSetupsCopy(t *testing.T) {
	cfgPath, data := machine(t)
	if err := Save(cfgPath); err != nil {
		t.Fatal(err)
	}
	// a fresh start on the same data folder: the old passwords must survive it
	other := filepath.Join(t.TempDir(), "hemb.json")
	c := config.Default().WithPath(other)
	c.DataDir, c.MediaDir = data, filepath.Join(data, "media")
	if err := c.Save(other); err != nil {
		t.Fatal(err)
	}
	if err := Save(other); err != nil {
		t.Fatal(err)
	}
	old, _ := filepath.Glob(filepath.Join(data, Dir+".before-*"))
	if len(old) != 1 || strings.TrimSpace(read1(t, filepath.Join(old[0], "secrets", "immich.db_password"))) != "s3cret" {
		t.Fatalf("the earlier copy is gone: %v", old)
	}
	if _, err := At(old[0]); err != nil {
		t.Errorf("the earlier copy can't be used: %v", err)
	}
}

func TestSaveFollowsRemovedSecrets(t *testing.T) {
	cfgPath, data := machine(t)
	if err := Save(cfgPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(filepath.Dir(cfgPath), "secrets", "immich.db_password")); err != nil {
		t.Fatal(err)
	}
	if err := Save(cfgPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, Dir, "secrets", "immich.db_password")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a removed secret stayed in the copy: %v", err)
	}
}

func TestSaveSkipsAndRefuses(t *testing.T) {
	if err := Save(filepath.Join(t.TempDir(), "hemb.json")); err != nil {
		t.Errorf("no setup yet: %v", err)
	}
	cfgPath, data := machine(t)
	victim := t.TempDir()
	if err := os.Symlink(victim, filepath.Join(data, Dir)); err != nil {
		t.Skip(err)
	}
	if err := Save(cfgPath); err == nil || !strings.Contains(err.Error(), "isn't a folder") {
		t.Errorf("wrote through a link: %v", err)
	}
	if es, _ := os.ReadDir(victim); len(es) != 0 {
		t.Errorf("files behind the link: %v", es)
	}
	if err := os.RemoveAll(data); err != nil { // the data drive isn't mounted
		t.Fatal(err)
	}
	if err := Save(cfgPath); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(data); err == nil {
		t.Error("made the data folder itself")
	}
}

func TestAtFindsOldSystemDriveAndPlainFile(t *testing.T) {
	cfgPath, _ := machine(t)
	disk := t.TempDir()
	if err := os.MkdirAll(filepath.Join(disk, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Dir(cfgPath), filepath.Join(disk, "etc", "hemb")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{disk, filepath.Join(disk, "etc", "hemb"), filepath.Join(disk, "etc", "hemb", "hemb.json")} {
		c, err := At(p)
		if err != nil || c.Secrets != 1 || c.DataDir != c.Config.DataDir {
			t.Errorf("%s: %+v %v", p, c, err)
		}
	}
	if _, err := At(t.TempDir()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("empty folder: %v", err)
	}
}
