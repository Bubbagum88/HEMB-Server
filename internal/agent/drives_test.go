package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// lsblk on a Proxmox node: the system disk (LVM), a USB card with files (exFAT), an empty disk, a ZFS disk.
const pveLsblk = `{"blockdevices":[
 {"name":"sda","path":"/dev/sda","size":120034123776,"fstype":null,"label":null,"uuid":null,"model":"SSD","tran":"sata","rm":false,"type":"disk","mountpoint":null,
  "children":[
   {"name":"sda1","path":"/dev/sda1","size":1048576,"fstype":null,"label":null,"uuid":null,"model":null,"tran":null,"rm":false,"type":"part","mountpoint":null},
   {"name":"sda2","path":"/dev/sda2","size":1073741824,"fstype":"vfat","label":null,"uuid":"A1B2-C3D4","model":null,"tran":null,"rm":false,"type":"part","mountpoint":"/boot/efi"},
   {"name":"sda3","path":"/dev/sda3","size":118000000000,"fstype":"LVM2_member","label":null,"uuid":"x","model":null,"tran":null,"rm":false,"type":"part","mountpoint":null,
    "children":[{"name":"pve-root","path":"/dev/mapper/pve-root","size":30000000000,"fstype":"ext4","label":null,"uuid":"r","model":null,"tran":null,"rm":false,"type":"lvm","mountpoint":"/"}]}]},
 {"name":"sdb","path":"/dev/sdb","size":1025000000000,"fstype":null,"label":null,"uuid":null,"model":"SD Card Reader","tran":"usb","rm":true,"type":"disk","mountpoint":null,
  "children":[{"name":"sdb1","path":"/dev/sdb1","size":1024000000000,"fstype":"exfat","label":"MEDIA","uuid":"6A3F-1B2C","model":null,"tran":null,"rm":true,"type":"part","mountpoint":null}]},
 {"name":"sdc","path":"/dev/sdc","size":500000000000,"fstype":null,"label":null,"uuid":null,"model":"Old disk","tran":"sata","rm":false,"type":"disk","mountpoint":null},
 {"name":"sdd","path":"/dev/sdd","size":500000000000,"fstype":"zfs_member","label":"tank","uuid":"9","model":"Z","tran":"sata","rm":false,"type":"disk","mountpoint":null},
 {"name":"sde","path":"/dev/sde","size":64000000000,"fstype":"ntfs","label":"Photos","uuid":"01D9","model":"Stick","tran":"usb","rm":true,"type":"disk","mountpoint":"/mnt/usb"}
]}`

func TestParseLsblk(t *testing.T) {
	ds, err := ParseLsblk([]byte(pveLsblk))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Drive{}
	for _, d := range ds {
		got[d.Path] = d
	}
	for path, inUse := range map[string]string{"/dev/sda2": "the system's own disk", "/dev/sda3": "the system's own disk",
		"/dev/sdc": "no filesystem HEMB can read (HEMB never formats a drive)", "/dev/sdd": "zfs_member", "/dev/sdb1": "", "/dev/sde": ""} {
		if got[path].InUse != inUse {
			t.Errorf("%s: in use %q, want %q", path, got[path].InUse, inUse)
		}
	}
	if d := got["/dev/sdb1"]; d.Label != "MEDIA" || d.UUID != "6A3F-1B2C" || d.Transport != "usb" || !d.Removable || d.Disk != "/dev/sdb" || d.SizeBytes != 1024000000000 {
		t.Errorf("the card: %+v", d)
	}
	if got["/dev/sde"].MountPoint != "/mnt/usb" {
		t.Errorf("a drive mounted by hand under /mnt is used where it is: %+v", got["/dev/sde"])
	}
}

func TestDriveUnit(t *testing.T) {
	d := Drive{Path: "/dev/sdb1", FSType: "exfat", Label: "MEDIA", UUID: "6A3F-1B2C"}
	name, unit := DriveUnit(d, MountRequest{UUID: d.UUID, At: "/mnt/hemb/media-1", UID: 101000, GID: 101000})
	if name != `mnt-hemb-media\x2d1.mount` {
		t.Errorf("unit name %q", name)
	}
	for _, want := range []string{"What=/dev/disk/by-uuid/6A3F-1B2C", "Where=/mnt/hemb/media-1", "Type=exfat",
		"Options=nofail,x-systemd.device-timeout=15s,uid=101000,gid=101000,umask=0002", "WantedBy=local-fs.target"} {
		if !strings.Contains(unit, want) {
			t.Errorf("no %q in\n%s", want, unit)
		}
	}
	_, unit = DriveUnit(Drive{FSType: "ext4", UUID: "u"}, MountRequest{At: "/mnt/hemb/x", ReadOnly: true})
	if strings.Contains(unit, "uid=") || !strings.Contains(unit, "Options=nofail,x-systemd.device-timeout=15s,ro") {
		t.Errorf("ext4 keeps its owners:\n%s", unit)
	}
	if !strings.Contains(guestsWait([]string{"b.mount", "a.mount"}), "Wants=a.mount b.mount\nAfter=a.mount b.mount") {
		t.Error("guests must want (never require) the drives")
	}
}

// fakeSystem records commands and answers lsblk, findmnt and pct.
type fakeSystem struct {
	cmds    []string
	pctConf string
	mounted string
	running bool
}

func (f *fakeSystem) system(t *testing.T) System {
	dir := t.TempDir()
	return System{UnitDir: dir, MkdirAll: func(string, os.FileMode) error { return nil },
		Exec: func(_ context.Context, name string, args ...string) ([]byte, error) {
			c := name + " " + strings.Join(args, " ")
			f.cmds = append(f.cmds, c)
			switch {
			case name == "lsblk":
				return []byte(pveLsblk), nil
			case name == "findmnt":
				return []byte(f.mounted + "\n"), nil
			case c == "pct config 201":
				return []byte(f.pctConf), nil
			case c == "pct status 201":
				if f.running {
					return []byte("status: running\n"), nil
				}
				return []byte("status: stopped\n"), nil
			}
			return nil, nil
		}}
}

func TestMountDrive(t *testing.T) {
	f := &fakeSystem{}
	y := f.system(t)
	ctx := context.Background()
	msg, err := y.Mount(ctx, MountRequest{UUID: "6A3F-1B2C", At: "/mnt/hemb/media", UID: 101000, GID: 101000})
	if err != nil || !strings.Contains(msg, "mounted at /mnt/hemb/media") {
		t.Fatalf("%q %v", msg, err)
	}
	unit, _ := os.ReadFile(filepath.Join(y.UnitDir, "mnt-hemb-media.mount"))
	drop, _ := os.ReadFile(filepath.Join(y.UnitDir, "pve-guests.service.d", "hemb-drives.conf"))
	if !strings.Contains(string(unit), "Type=exfat") || !strings.Contains(string(drop), "Wants=mnt-hemb-media.mount") {
		t.Errorf("unit:\n%s\ndrop-in:\n%s", unit, drop)
	}
	if got := strings.Join(f.cmds, "\n"); !strings.Contains(got, "systemctl enable --now mnt-hemb-media.mount") || strings.Contains(got, "mkfs") {
		t.Errorf("commands:\n%s", got)
	}
	for name, req := range map[string]MountRequest{
		"the system disk": {UUID: "A1B2-C3D4", At: "/mnt/hemb/boot"},
		"no such drive":   {UUID: "FFFF-0000", At: "/mnt/hemb/x"},
		"over /etc":       {UUID: "6A3F-1B2C", At: "/etc"},
		"a ZFS disk":      {UUID: "9999", At: "/mnt/hemb/x"},
	} {
		if _, err := y.Mount(ctx, req); err == nil {
			t.Errorf("%s: mounted", name)
		}
	}
}

func TestLXCMount(t *testing.T) {
	ctx := context.Background()
	f := &fakeSystem{pctConf: "arch: amd64\nmp0: local-lvm:vm-201-disk-1,mp=/srv/data,size=8G\n", mounted: "/mnt/hemb/media", running: true}
	y := f.system(t)
	msg, err := y.LXCMount(ctx, LXCMountRequest{ID: 201, Source: "/mnt/hemb/media", MP: "/mnt/media"})
	if err != nil || !strings.Contains(msg, "restarted") {
		t.Fatalf("%q %v", msg, err)
	}
	got := strings.Join(f.cmds, "\n")
	if !strings.Contains(got, "pct set 201 -mp1 /mnt/hemb/media,mp=/mnt/media") || !strings.Contains(got, "pct reboot 201") {
		t.Errorf("commands:\n%s", got)
	}
	f.pctConf += "mp1: /mnt/hemb/media,mp=/mnt/media\n"
	f.cmds = nil
	if msg, err := y.LXCMount(ctx, LXCMountRequest{ID: 201, Source: "/mnt/hemb/media", MP: "/mnt/media"}); err != nil || !strings.Contains(msg, "already") || strings.Contains(strings.Join(f.cmds, " "), "pct set") {
		t.Errorf("already there: %q %v %v", msg, err, f.cmds)
	}
	f.mounted = ""
	if _, err := y.LXCMount(ctx, LXCMountRequest{ID: 201, Source: "/mnt/hemb/other", MP: "/mnt/x"}); err == nil || !strings.Contains(err.Error(), "empty folder") {
		t.Errorf("nothing mounted there: %v", err)
	}
	for name, req := range map[string]LXCMountRequest{
		"host root":    {ID: 201, Source: "/", MP: "/mnt/media"},
		"etc":          {ID: 201, Source: "/etc/pve", MP: "/mnt/media"},
		"traversal":    {ID: 201, Source: "/mnt/hemb/../../etc", MP: "/mnt/media"},
		"into its etc": {ID: 201, Source: "/mnt/hemb/media", MP: "/etc"},
		"no id":        {Source: "/mnt/hemb/media", MP: "/mnt/media"},
	} {
		if _, err := y.LXCMount(ctx, req); err == nil {
			t.Errorf("%s: allowed", name)
		}
	}
}
