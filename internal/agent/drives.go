package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
)

// Drives on the agent's machine (a Proxmox node, docs/proxmox.md "Drives on a node"): list them, mount one that
// already has files (never formatting it), and pass a mounted folder into a Proxmox container. Each request is
// checked against what the machine reports, so a controller can't name an arbitrary device or folder.

// Drive is one partition (or whole disk without partitions) the machine sees.
type Drive struct {
	Path       string `json:"path"` // /dev/sdb1
	Disk       string `json:"disk"` // /dev/sdb
	SizeBytes  int64  `json:"size_bytes"`
	FSType     string `json:"fstype"` // exfat, ext4, ntfs...; empty: no filesystem HEMB can see
	Label      string `json:"label,omitempty"`
	UUID       string `json:"uuid,omitempty"`
	Model      string `json:"model,omitempty"`
	Transport  string `json:"transport,omitempty"` // usb, sata, nvme
	Removable  bool   `json:"removable,omitempty"`
	MountPoint string `json:"mount_point,omitempty"`
	// InUse says why HEMB must leave it alone: the system's own disk, LVM, ZFS, RAID, swap, or mounted somewhere
	// other than /mnt or /media. Empty: it can be used for the apps (a drive mounted under /mnt or /media already,
	// by hand or by Proxmox, is used where it is).
	InUse string `json:"in_use,omitempty"`
}

// MountableFS are the filesystems HEMB mounts: what a USB drive or an old disk usually has.
var MountableFS = []string{"exfat", "vfat", "ntfs", "ext4", "ext3", "xfs", "btrfs"}

// ownerless filesystems have no file owners: who owns the files is a mount option.
var ownerless = map[string]bool{"exfat": true, "vfat": true, "ntfs": true}

type lsblkDev struct {
	Name       string     `json:"name"`
	Path       string     `json:"path"`
	Size       any        `json:"size"`
	FSType     *string    `json:"fstype"`
	Label      *string    `json:"label"`
	UUID       *string    `json:"uuid"`
	Model      *string    `json:"model"`
	Tran       *string    `json:"tran"`
	RM         any        `json:"rm"`
	Type       string     `json:"type"`
	MountPoint *string    `json:"mountpoint"`
	Children   []lsblkDev `json:"children"`
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x == "1" || x == "true"
	case float64:
		return x == 1
	}
	return false
}

func sizeOf(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

// ParseLsblk reads lsblk -J -b -o NAME,PATH,SIZE,FSTYPE,LABEL,UUID,MODEL,TRAN,RM,TYPE,MOUNTPOINT.
func ParseLsblk(b []byte) ([]Drive, error) {
	var out struct {
		Devices []lsblkDev `json:"blockdevices"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("lsblk: %w", err)
	}
	var drives []Drive
	for _, d := range out.Devices {
		if d.Type != "disk" {
			continue
		}
		// a disk holding the system (or anything mounted) is in use as a whole
		sys := ""
		var walk func(x lsblkDev)
		walk = func(x lsblkDev) {
			switch mp := str(x.MountPoint); {
			case mp == "/" || mp == "/boot" || mp == "/boot/efi" || mp == "[SWAP]":
				sys = "the system's own disk"
			}
			if x.Type == "lvm" && sys == "" {
				sys = "LVM (Proxmox's storage)"
			}
			for _, c := range x.Children {
				walk(c)
			}
		}
		walk(d)
		parts := d.Children
		if len(parts) == 0 {
			parts = []lsblkDev{d}
		}
		for _, p := range parts {
			if p.Type != "part" && p.Type != "disk" {
				continue
			}
			dr := Drive{Path: p.Path, Disk: d.Path, SizeBytes: sizeOf(p.Size), FSType: str(p.FSType), Label: str(p.Label),
				UUID: str(p.UUID), Model: str(d.Model), Transport: str(d.Tran), Removable: truthy(d.RM), MountPoint: str(p.MountPoint)}
			switch {
			case sys != "":
				dr.InUse = sys
			case dr.FSType == "LVM2_member" || dr.FSType == "zfs_member" || dr.FSType == "linux_raid_member" || dr.FSType == "swap":
				dr.InUse = dr.FSType
			case len(p.Children) > 0:
				dr.InUse = "holds other volumes"
			case dr.MountPoint != "" && !safeSource.MatchString(dr.MountPoint):
				dr.InUse = "mounted at " + dr.MountPoint // a drive mounted under /mnt or /media is used where it is
			case dr.FSType == "":
				dr.InUse = "no filesystem HEMB can read (HEMB never formats a drive)"
			case !slices.Contains(MountableFS, dr.FSType):
				dr.InUse = dr.FSType + " isn't a filesystem HEMB mounts"
			case dr.UUID == "":
				dr.InUse = "no filesystem ID"
			}
			drives = append(drives, dr)
		}
	}
	return drives, nil
}

// MountRequest asks the agent to mount a drive that already has files.
type MountRequest struct {
	UUID     string `json:"uuid"`
	At       string `json:"at"`  // /mnt/hemb/<name>
	UID      int    `json:"uid"` // who owns the files on an exFAT/FAT/NTFS drive (a container's user, as the node sees it)
	GID      int    `json:"gid"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

var safeAt = regexp.MustCompile(`^/mnt/hemb/[a-z0-9][a-z0-9_.-]{0,40}$`)
var safeUUID = regexp.MustCompile(`^[A-Za-z0-9-]{4,64}$`)

// systemdEscape is systemd's name for a mount point (/mnt/hemb/usb-1 -> mnt-hemb-usb\x2d1.mount).
func systemdEscape(p string) string {
	p = strings.Trim(path.Clean(p), "/")
	var b strings.Builder
	for i, r := range p {
		switch {
		case r == '/':
			b.WriteByte('-')
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '.' && i > 0:
			b.WriteRune(r)
		default:
			fmt.Fprintf(&b, `\x%02x`, r)
		}
	}
	return b.String() + ".mount"
}

// DriveUnit is the systemd mount unit for a drive: nofail, so the machine starts without it, and a short device
// timeout, so a missing drive doesn't hold up boot.
func DriveUnit(d Drive, req MountRequest) (name, unit string) {
	opts := []string{"nofail", "x-systemd.device-timeout=15s"}
	if ownerless[d.FSType] {
		opts = append(opts, fmt.Sprintf("uid=%d", req.UID), fmt.Sprintf("gid=%d", req.GID), "umask=0002")
	}
	if req.ReadOnly {
		opts = append(opts, "ro")
	}
	typ := d.FSType
	if typ == "ntfs" {
		typ = "ntfs3" // the kernel's own NTFS driver
	}
	return systemdEscape(req.At), fmt.Sprintf(`# Written by HEMB (hemb.json proxmox.drives); HEMB rewrites it.
[Unit]
Description=HEMB drive %s (%s)

[Mount]
What=/dev/disk/by-uuid/%s
Where=%s
Type=%s
Options=%s

[Install]
WantedBy=local-fs.target
`, d.Label, d.Path, d.UUID, path.Clean(req.At), typ, strings.Join(opts, ","))
}

// guestsWait has Proxmox start its guests after HEMB's drives are mounted (Wants, not Requires: a missing drive
// must never keep the guests from starting).
func guestsWait(units []string) string {
	slices.Sort(units)
	return "# Written by HEMB: guests start after its drives are mounted (a missing drive doesn't stop them).\n[Unit]\nWants=" +
		strings.Join(units, " ") + "\nAfter=" + strings.Join(units, " ") + "\n"
}

// LXCMountRequest asks the agent (on a Proxmox node) to pass a folder into a container.
type LXCMountRequest struct {
	ID       int    `json:"id"`
	Source   string `json:"source"` // a mounted folder under /mnt or /media: HEMB's (/mnt/hemb/...), Proxmox storage (/mnt/pve/...), or one mounted by hand
	MP       string `json:"mp"`     // where the container sees it: /mnt/media
	ReadOnly bool   `json:"read_only,omitempty"`
}

var safeSource = regexp.MustCompile(`^/(mnt|media)/[A-Za-z0-9][A-Za-z0-9_.-]{0,40}(/[A-Za-z0-9][A-Za-z0-9_.-]{0,40})?$`)
var safeMP = regexp.MustCompile(`^/(mnt|srv|media)/[A-Za-z0-9_./-]{1,80}$`)

// System is what the drive endpoints run on the machine (tests replace it).
type System struct {
	Exec     func(ctx context.Context, name string, args ...string) ([]byte, error)
	UnitDir  string // /etc/systemd/system
	MkdirAll func(string, os.FileMode) error
	// ExecIn runs a command with input on stdin (a password, never on the command line).
	ExecIn   func(ctx context.Context, in []byte, name string, args ...string) ([]byte, error)
	SambaDir string // /etc/samba
	// USBDir and SerialDir are where the kernel lists USB devices and their serial ports (empty: the real ones).
	USBDir, SerialDir string
	DRMDir            string // /sys/class/drm (empty: the real one)
}

// RealSystem runs commands and writes units on this machine.
var RealSystem = System{
	Exec: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, name, args...).CombinedOutput()
	},
	UnitDir:  "/etc/systemd/system",
	MkdirAll: os.MkdirAll,
	ExecIn: func(ctx context.Context, in []byte, name string, args ...string) ([]byte, error) {
		c := exec.CommandContext(ctx, name, args...)
		c.Stdin = bytes.NewReader(in)
		return c.CombinedOutput()
	},
	SambaDir: "/etc/samba",
}

func (s *Server) sys() System {
	if s.System.Exec != nil {
		return s.System
	}
	return RealSystem
}

// ListDrives reads the machine's drives.
func (y System) ListDrives(ctx context.Context) ([]Drive, error) {
	out, err := y.Exec(ctx, "lsblk", "-J", "-b", "-o", "NAME,PATH,SIZE,FSTYPE,LABEL,UUID,MODEL,TRAN,RM,TYPE,MOUNTPOINT")
	if err != nil {
		return nil, fmt.Errorf("lsblk: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return ParseLsblk(out)
}

// Mount mounts a drive for the apps: checked against lsblk, a mount unit, guests wait for it, mounted now.
func (y System) Mount(ctx context.Context, req MountRequest) (string, error) {
	if !safeAt.MatchString(req.At) || !safeUUID.MatchString(req.UUID) {
		return "", errors.New("a drive is mounted under /mnt/hemb/<name>, by its filesystem ID")
	}
	drives, err := y.ListDrives(ctx)
	if err != nil {
		return "", err
	}
	var d *Drive
	for i := range drives {
		if drives[i].UUID == req.UUID {
			d = &drives[i]
		}
	}
	switch {
	case d == nil:
		return "", fmt.Errorf("no drive with filesystem ID %s here (unplugged?)", req.UUID)
	case d.InUse != "":
		return "", fmt.Errorf("%s is in use (%s): HEMB leaves it alone", d.Path, d.InUse)
	case d.MountPoint != "" && d.MountPoint != path.Clean(req.At):
		return "", fmt.Errorf("%s is mounted at %s already", d.Path, d.MountPoint)
	}
	name, unit := DriveUnit(*d, req)
	if err := y.MkdirAll(req.At, 0o755); err != nil {
		return "", err
	}
	if err := atomicfile.Write(filepath.Join(y.UnitDir, name), []byte(unit), 0o644); err != nil {
		return "", err
	}
	// every HEMB drive unit here, for the guests' wait
	units := []string{name}
	if es, err := os.ReadDir(y.UnitDir); err == nil {
		for _, e := range es {
			if strings.HasPrefix(e.Name(), "mnt-hemb-") && strings.HasSuffix(e.Name(), ".mount") && e.Name() != name {
				units = append(units, e.Name())
			}
		}
	}
	if err := atomicfile.Write(filepath.Join(y.UnitDir, "pve-guests.service.d", "hemb-drives.conf"), []byte(guestsWait(units)), 0o644); err != nil {
		return "", err
	}
	for _, c := range [][]string{{"daemon-reload"}, {"enable", "--now", name}} {
		if out, err := y.Exec(ctx, "systemctl", c...); err != nil {
			return "", fmt.Errorf("systemctl %s: %v: %s", strings.Join(c, " "), err, strings.TrimSpace(string(out)))
		}
	}
	return fmt.Sprintf("%s (%s, %s) mounted at %s; it stays mounted after a restart, and the node starts without it", d.Path, d.Label, d.FSType, req.At), nil
}

var pctMP = regexp.MustCompile(`(?m)^mp(\d+): ([^,\s]+),(.*)$`)

// LXCMount passes a folder into a container with pct, and restarts it if it runs (it sees the folder only then).
func (y System) LXCMount(ctx context.Context, req LXCMountRequest) (string, error) {
	if req.ID < 100 || !safeSource.MatchString(req.Source) || !safeMP.MatchString(req.MP) || strings.Contains(req.MP, "..") {
		return "", errors.New("bad request: a container ID, a mounted folder under /mnt or /media, and a folder like /mnt/media")
	}
	if out, err := y.Exec(ctx, "findmnt", "-n", "-o", "TARGET", req.Source); err != nil || strings.TrimSpace(string(out)) != req.Source {
		return "", fmt.Errorf("nothing is mounted at %s on this node, so the container would get an empty folder", req.Source)
	}
	id := strconv.Itoa(req.ID)
	conf, err := y.Exec(ctx, "pct", "config", id)
	if err != nil {
		return "", fmt.Errorf("pct config %s: %v: %s", id, err, strings.TrimSpace(string(conf)))
	}
	used := map[int]bool{}
	for _, m := range pctMP.FindAllStringSubmatch(string(conf), -1) {
		n, _ := strconv.Atoi(m[1])
		used[n] = true
		for _, o := range strings.Split(m[3], ",") {
			if o == "mp="+req.MP {
				if m[2] == req.Source {
					return fmt.Sprintf("CT %s already has %s at %s", id, req.Source, req.MP), nil
				}
				return "", fmt.Errorf("CT %s already has %s at %s", id, m[2], req.MP)
			}
		}
	}
	free := 0
	for used[free] {
		free++
	}
	val := req.Source + ",mp=" + req.MP
	if req.ReadOnly {
		val += ",ro=1"
	}
	if out, err := y.Exec(ctx, "pct", "set", id, "-mp"+strconv.Itoa(free), val); err != nil {
		return "", fmt.Errorf("pct set: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if st, _ := y.Exec(ctx, "pct", "status", id); strings.Contains(string(st), "running") {
		if out, err := y.Exec(ctx, "pct", "reboot", id); err != nil {
			return "", fmt.Errorf("pct reboot: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return fmt.Sprintf("CT %s has %s at %s (restarted so it sees it)", id, req.Source, req.MP), nil
	}
	return fmt.Sprintf("CT %s has %s at %s", id, req.Source, req.MP), nil
}

func (s *Server) drives(w http.ResponseWriter, r *http.Request) {
	d, err := s.sys().ListDrives(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, d)
}

func postJSON[T any](w http.ResponseWriter, r *http.Request, run func(T) (string, error)) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST", http.StatusMethodNotAllowed)
		return
	}
	var req T
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	msg, err := run(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, map[string]string{"done": msg})
}

func (s *Server) mountDrive(w http.ResponseWriter, r *http.Request) {
	postJSON(w, r, func(req MountRequest) (string, error) { return s.sys().Mount(r.Context(), req) })
}

func (s *Server) lxcMount(w http.ResponseWriter, r *http.Request) {
	postJSON(w, r, func(req LXCMountRequest) (string, error) { return s.sys().LXCMount(r.Context(), req) })
}

// Drives lists the drives on the agent's machine.
func (c *Client) Drives(ctx context.Context) ([]Drive, error) {
	resp, err := c.do(ctx, http.MethodGet, "/v1/drives", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var d []Drive
	return d, json.NewDecoder(resp.Body).Decode(&d)
}

func (c *Client) post(ctx context.Context, path string, req any) (string, error) {
	resp, err := c.do(ctx, http.MethodPost, path, req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var a struct {
		Done string `json:"done"`
	}
	return a.Done, json.NewDecoder(resp.Body).Decode(&a)
}

// MountDrive has the agent mount a drive (never formatting it).
func (c *Client) MountDrive(ctx context.Context, req MountRequest) (string, error) {
	return c.post(ctx, "/v1/drives/mount", req)
}

// LXCMount has the agent (on a Proxmox node) pass a folder into a container.
func (c *Client) LXCMount(ctx context.Context, req LXCMountRequest) (string, error) {
	return c.post(ctx, "/v1/lxc/mount", req)
}
