package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const handMade = `# Global parameters
[global]
	server role = standalone server
	map to guest = Bad User

[homes]
	browseable = No

[media]
	path = /mnt/media
	read only = No
	valid users = media
`

const ipAddr = `1: lo    inet 127.0.0.1/8 scope host lo\       valid_lft forever preferred_lft forever
4: vmbr0    inet 192.168.1.50/24 brd 192.168.1.255 scope global vmbr0\       valid_lft forever preferred_lft forever
`

func TestParseTestparm(t *testing.T) {
	s := ParseTestparm([]byte("Load smb config files from /etc/samba/smb.conf\nLoaded services file OK.\n" + handMade + "\n[ro]\n\tpath = /mnt/x\n\twriteable = no\n"))
	if len(s) != 2 || s[0].Name != "media" || s[0].Path != "/mnt/media" || s[0].ReadOnly || s[0].ValidUsers != "media" || !s[1].ReadOnly {
		t.Errorf("%+v", s)
	}
}

func TestLANOf(t *testing.T) {
	if n, err := LANOf([]byte(ipAddr), "192.168.1.50"); err != nil || n != "192.168.1.0/255.255.255.0" {
		t.Errorf("%q %v", n, err)
	}
	if _, err := LANOf([]byte(ipAddr), "10.0.0.5"); err == nil {
		t.Error("an address the node doesn't have")
	}
}

// fakeSamba answers like a Proxmox node with or without Samba.
type fakeSamba struct {
	installed bool
	testparm  string
	users     string
	mounted   string
	cmds      []string
	stdin     []string
	badConf   bool
	testparms int
}

func (f *fakeSamba) system(t *testing.T) System {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "smb.conf"), []byte("[global]\n   workgroup = WORKGROUP\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return System{SambaDir: dir,
		Exec: func(_ context.Context, name string, args ...string) ([]byte, error) {
			c := name + " " + strings.Join(args, " ")
			f.cmds = append(f.cmds, c)
			switch {
			case name == "smbd":
				if !f.installed {
					return nil, errors.New("not found")
				}
			case name == "env" && strings.Contains(c, "apt-get install"):
				f.installed = true
			case name == "testparm":
				f.testparms++
				if f.badConf && f.testparms > 1 { // the check after writing
					return []byte("bad"), errors.New("exit 1")
				}
				mine, _ := os.ReadFile(filepath.Join(dir, hembSMBFile))
				return []byte(f.testparm + "\n" + string(mine)), nil
			case name == "pdbedit":
				return []byte(f.users), nil
			case name == "findmnt":
				return []byte(f.mounted + "\n"), nil
			case name == "ip":
				return []byte(ipAddr), nil
			case name == "id", name == "getent":
				return nil, errors.New("no such")
			}
			return nil, nil
		},
		ExecIn: func(_ context.Context, in []byte, name string, args ...string) ([]byte, error) {
			f.cmds = append(f.cmds, name+" "+strings.Join(args, " "))
			f.stdin = append(f.stdin, string(in))
			return nil, nil
		}}
}

func TestShareFolderAdoptsHandMade(t *testing.T) {
	f := &fakeSamba{installed: true, testparm: handMade, users: "media:1001:\n", mounted: "/mnt/media"}
	y := f.system(t)
	msg, err := y.ShareFolder(context.Background(), SMBShareRequest{Name: "media", Path: "/mnt/media", User: "media", Password: "pw-should-not-be-used", GID: 101000, Addr: "192.168.1.50"})
	if err != nil || !strings.Contains(msg, `already shared as \\192.168.1.50\media`) {
		t.Fatalf("%q %v", msg, err)
	}
	got := strings.Join(f.cmds, "\n")
	if strings.Contains(got, "smbpasswd") || strings.Contains(got, "systemctl") || strings.Contains(got, "apt-get") {
		t.Errorf("changed a hand-made share:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(y.SambaDir, hembSMBFile)); err == nil {
		t.Error("wrote a share of its own")
	}
	// another folder under that name is refused, never overwritten
	f.mounted = "/mnt/hemb/card"
	if _, err := y.ShareFolder(context.Background(), SMBShareRequest{Name: "media", Path: "/mnt/hemb/card", User: "media", GID: 101000, Addr: "192.168.1.50"}); err == nil {
		t.Error("took over the hand-made share's name")
	}
}

func TestShareFolderNew(t *testing.T) {
	f := &fakeSamba{testparm: "[global]\n", mounted: "/mnt/hemb/card"}
	y := f.system(t)
	ctx := context.Background()
	req := SMBShareRequest{Name: "media", Path: "/mnt/hemb/card", User: "family", GID: 101000, Addr: "192.168.1.50", Note: "SD card [955 GB]"}
	if _, err := y.ShareFolder(ctx, req); err == nil || !strings.Contains(err.Error(), "set a password") {
		t.Fatalf("a new login without a password: %v", err)
	}
	req.Password = "pw-1234"
	msg, err := y.ShareFolder(ctx, req)
	if err != nil || !strings.Contains(msg, "made the login family") || !strings.Contains(msg, "192.168.1.0/255.255.255.0") {
		t.Fatalf("%q %v", msg, err)
	}
	got := strings.Join(f.cmds, "\n")
	for _, want := range []string{"apt-get install -y --no-install-recommends samba", "useradd --system --no-create-home --shell /usr/sbin/nologin family",
		"smbpasswd -a -s family", "groupadd -g 101000 hemb-media", "systemctl enable --now smbd", "systemctl reload smbd"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "pw-1234") || len(f.stdin) != 1 || f.stdin[0] != "pw-1234\npw-1234\n" {
		t.Errorf("the password must go on stdin only: %q\n%s", f.stdin, got)
	}
	mine, _ := os.ReadFile(filepath.Join(y.SambaDir, hembSMBFile))
	main, _ := os.ReadFile(filepath.Join(y.SambaDir, "smb.conf"))
	for _, want := range []string{"[media]", "path = /mnt/hemb/card", "valid users = family", "force group = hemb-media", "read only = no", "hosts allow = 192.168.1.0/255.255.255.0 127.0.0.1", "comment = SD card 955 GB"} {
		if !strings.Contains(string(mine), want) {
			t.Errorf("no %q in hemb.conf:\n%s", want, mine)
		}
	}
	if strings.Count(string(main), "include = ") != 1 || !strings.Contains(string(main), "workgroup = WORKGROUP") {
		t.Errorf("smb.conf:\n%s", main)
	}

	// again, now read-only: HEMB's own section is changed in place, nothing added twice, the login kept
	f.users, f.cmds, f.stdin = "family:999:\n", nil, nil
	req.ReadOnly, req.Password = true, ""
	if _, err := y.ShareFolder(ctx, req); err != nil {
		t.Fatal(err)
	}
	mine, _ = os.ReadFile(filepath.Join(y.SambaDir, hembSMBFile))
	main, _ = os.ReadFile(filepath.Join(y.SambaDir, "smb.conf"))
	if strings.Count(string(mine), "[media]") != 1 || !strings.Contains(string(mine), "read only = yes") || strings.Count(string(main), "include = ") != 1 || len(f.stdin) != 0 {
		t.Errorf("second run:\n%s\n%s\n%q", mine, main, f.stdin)
	}

	for name, bad := range map[string]SMBShareRequest{
		"not mounted":  {Name: "x", Path: "/mnt/other", User: "a", GID: 101000, Addr: "192.168.1.50"},
		"root folder":  {Name: "x", Path: "/etc", User: "a", GID: 101000, Addr: "192.168.1.50"},
		"a [section]":  {Name: "x]\n[y", Path: "/mnt/hemb/card", User: "a", GID: 101000, Addr: "192.168.1.50"},
		"global":       {Name: "global", Path: "/mnt/hemb/card", User: "a", GID: 101000, Addr: "192.168.1.50"},
		"bad user":     {Name: "x", Path: "/mnt/hemb/card", User: "root;rm", GID: 101000, Addr: "192.168.1.50"},
		"not its addr": {Name: "x", Path: "/mnt/hemb/card", User: "a", GID: 101000, Addr: "10.9.9.9"},
	} {
		if _, err := y.ShareFolder(ctx, bad); err == nil {
			t.Errorf("%s: shared", name)
		}
	}
}

func TestShareFolderBadConfigRolledBack(t *testing.T) {
	f := &fakeSamba{installed: true, testparm: "[global]\n", mounted: "/mnt/hemb/card", users: "family:999:\n", badConf: true}
	y := f.system(t)
	_, err := y.ShareFolder(context.Background(), SMBShareRequest{Name: "media", Path: "/mnt/hemb/card", User: "family", GID: 101000, Addr: "192.168.1.50"})
	if err == nil || !strings.Contains(err.Error(), "doesn't accept") {
		t.Fatalf("a config Samba refuses was kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(y.SambaDir, hembSMBFile)); err == nil {
		t.Error("HEMB's file stayed")
	}
	if main, _ := os.ReadFile(filepath.Join(y.SambaDir, "smb.conf")); strings.Contains(string(main), "include") {
		t.Errorf("smb.conf not put back:\n%s", main)
	}
	if strings.Contains(strings.Join(f.cmds, "\n"), "systemctl") {
		t.Error("reloaded Samba with a bad config")
	}
}
