package proxmox

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetect(t *testing.T) {
	for _, c := range []struct{ file, body, want string }{
		{"", "", ""},
		{"etc/pve/.version", "1", "host"},
		{"run/systemd/container", "lxc\n", "lxc"},
		{"run/systemd/container", "docker\n", ""},
		{"proc/1/environ", "PATH=/bin\x00container=lxc\x00", "lxc"},
		{"sys/class/dmi/id/sys_vendor", "QEMU\n", "qemu"},
	} {
		root := t.TempDir()
		if c.file != "" {
			p := filepath.Join(root, c.file)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(c.body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if got := Detect(root); got != c.want {
			t.Errorf("%s=%q: got %q, want %q", c.file, c.body, got, c.want)
		}
	}
}
