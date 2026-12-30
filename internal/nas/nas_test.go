package nas

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, text := range files {
		f := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestDetectAndPreset(t *testing.T) {
	passwd := "root:x:0:0\nadmin:x:1024:100\nguest:x:1025:100\nfamily:x:1027:100\nnobody:x:65534:65534\n"
	for _, c := range []struct {
		name, data, media string
		puid, pgid        int
		files             map[string]string
	}{
		{Synology, "/volume2/docker/hemb", "/volume2/media", 1027, 100, map[string]string{"etc/synoinfo.conf": "", "volume2/x": "", "etc/passwd": passwd}},
		{Unraid, "/mnt/user/appdata/hemb", "/mnt/user/media", 99, 100, map[string]string{"etc/unraid-version": "version=\"7.1\""}},
		{TrueNAS, "/mnt/pool1/apps/hemb", "/mnt/pool1/media", 568, 568, map[string]string{"usr/bin/midclt": "", "mnt/.ix-apps/x": "", "mnt/pool1/x": ""}},
		{QNAP, "/share/Container/hemb", "/share/Multimedia", 1000, 100, map[string]string{"etc/config/uLinux.conf": ""}},
		{OMV, "/srv/dev-disk-by-uuid-1/hemb", "/srv/dev-disk-by-uuid-1/media", 1000, 100, map[string]string{"etc/openmediavault/config.xml": "", "srv/dev-disk-by-uuid-1/x": ""}},
	} {
		root := tree(t, c.files)
		if got := Detect(root); got != c.name {
			t.Errorf("%s detected as %q", c.name, got)
		}
		p, ok := For(c.name, root, "/etc/hemb/hemb.json")
		if !ok || p.DataDir != c.data || p.MediaDir != c.media || p.PUID != c.puid || p.PGID != c.pgid || p.StackDir != c.data+"/stack" {
			t.Errorf("%s: %+v", c.name, p)
		}
		warned := strings.Contains(strings.Join(p.Notes, " "), "HEMB_CONFIG=")
		if warned != p.Appliance || p.Appliance != (c.name != OMV) {
			t.Errorf("%s: appliance %v, warned about its config folder %v", c.name, p.Appliance, warned)
		}
		if q, _ := For(c.name, root, c.data+"/config/hemb.json"); strings.Contains(strings.Join(q.Notes, " "), "HEMB_CONFIG=") {
			t.Errorf("%s: warned about a config that's on the data drives", c.name)
		}
	}
	if d := Detect(t.TempDir()); d != "" {
		t.Errorf("a plain computer is %q", d)
	}
	if _, ok := For("Something else", "/", ""); ok {
		t.Error("a preset for an unknown NAS")
	}
}
