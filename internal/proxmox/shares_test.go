package proxmox

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

var usb = config.ProxmoxShare{Share: config.Share{Source: "//192.0.2.231/usb", At: "/mnt/media"}, Media: true, SMBVersion: "2.0"}

func TestStorageForm(t *testing.T) {
	if id := usb.StorageID(); id != "hemb-media" {
		t.Errorf("storage ID %q", id)
	}
	f := StorageForm(usb, 1000, 1000, "isaac", "pw")
	for k, want := range map[string]string{"type": "cifs", "storage": "hemb-media", "server": "192.0.2.231", "share": "usb",
		"username": "isaac", "password": "pw", "smbversion": "2.0", "options": "uid=101000,gid=101000,file_mode=0664,dir_mode=0775"} {
		if f.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, f.Get(k), want)
		}
	}
	ro := usb
	ro.ReadOnly = true
	if f := StorageForm(ro, 1000, 1000, "", ""); f.Has("username") || !strings.HasSuffix(f.Get("options"), ",ro") {
		t.Errorf("guest login, read-only: %v", f)
	}
	nfs := config.ProxmoxShare{Share: config.Share{Source: "nas.lan:/volume1/media", At: "/mnt/library"}}
	if f := StorageForm(nfs, 1000, 1000, "", ""); f.Get("type") != "nfs" || f.Get("export") != "/volume1/media" || f.Get("storage") != "hemb-library" || f.Has("options") {
		t.Errorf("nfs: %v", f)
	}
}

func TestEnsureStorage(t *testing.T) {
	ctx := context.Background()
	w := &writeFake{get: map[string]string{}, errs: map[string]string{"GET /storage/hemb-media": "500 storage 'hemb-media' does not exist"}}
	c := w.start(t)
	made, err := c.EnsureStorage(ctx, usb, 1000, 1000, "", "")
	if err != nil || !made || len(w.posts) != 1 || !strings.HasPrefix(w.posts[0], "POST /storage ") {
		t.Fatalf("missing storage not added: %v %v %v", made, err, w.posts)
	}
	w.errs = nil
	w.get["/storage/hemb-media"] = `{"type":"cifs","server":"192.0.2.231","share":"usb"}`
	if made, err := c.EnsureStorage(ctx, usb, 1000, 1000, "", ""); err != nil || made {
		t.Errorf("the same storage: %v %v", made, err)
	}
	w.get["/storage/hemb-media"] = `{"type":"nfs","server":"nas","export":"/x"}`
	if _, err := c.EnsureStorage(ctx, usb, 1000, 1000, "", ""); err == nil || !strings.Contains(err.Error(), "another storage ID") {
		t.Errorf("a storage for something else must not be changed: %v", err)
	}
	if len(w.posts) != 1 {
		t.Errorf("posts %v", w.posts)
	}
}

func TestEnsureMount(t *testing.T) {
	ctx := context.Background()
	w := &writeFake{get: map[string]string{"/nodes/pve2/lxc/201/config": `{"mp0":"local-lvm:vm-201-disk-1,mp=/srv/data,size=8G","hostname":"hemb-media"}`}}
	c := w.start(t)
	added, err := c.EnsureMount(ctx, "pve2", 201, usb)
	if err != nil || !added || len(w.posts) != 1 || w.posts[0] != "PUT /nodes/pve2/lxc/201/config mp1=%2Fmnt%2Fpve%2Fhemb-media%2Cmp%3D%2Fmnt%2Fmedia" {
		t.Fatalf("mount: %v %v %v", added, err, w.posts)
	}
	w.get["/nodes/pve2/lxc/201/config"] = `{"mp0":"local-lvm:vm-201-disk-1,mp=/srv/data","mp1":"/mnt/pve/hemb-media,mp=/mnt/media"}`
	if added, err := c.EnsureMount(ctx, "pve2", 201, usb); err != nil || added {
		t.Errorf("already there: %v %v", added, err)
	}
	w.get["/nodes/pve2/lxc/201/config"] = `{"mp0":"/srv/other,mp=/mnt/media"}`
	if _, err := c.EnsureMount(ctx, "pve2", 201, usb); err == nil || !strings.Contains(err.Error(), "already has /srv/other") {
		t.Errorf("another folder at /mnt/media: %v", err)
	}
	// a token that isn't root@pam may not pass a node's folder in: the command for the node comes back
	w.get["/nodes/pve2/lxc/201/config"] = `{}`
	w.errs = map[string]string{"PUT /nodes/pve2/lxc/201/config": "403 Permission check failed (Only root can pass arbitrary filesystem paths.)"}
	_, err = c.EnsureMount(ctx, "pve2", 201, usb)
	var nr *NeedsRoot
	if !errors.As(err, &nr) || nr.Cmd != "pct set 201 -mp0 /mnt/pve/hemb-media,mp=/mnt/media && pct reboot 201" {
		t.Errorf("root only: %v", err)
	}
}

// Maker.Shares: storage once, the folder into each guest HEMB made, its media_dir set, and a restart.
func TestMakerShares(t *testing.T) {
	b, err := os.ReadFile("testdata/two-node.json")
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(b, &data); err != nil {
		t.Fatal(err)
	}
	w := &writeFake{get: map[string]string{}, errs: map[string]string{"GET /storage/hemb-media": "500 storage 'hemb-media' does not exist"}}
	for k, v := range data {
		w.get[k] = string(v)
	}
	w.get["/cluster/resources?type=vm"] = `[{"vmid":200,"name":"hemb","node":"pve1","type":"lxc","status":"running"},
		{"vmid":201,"name":"hemb-media","node":"pve2","type":"lxc","status":"running"},
		{"vmid":202,"name":"hemb-home","node":"pve2","type":"lxc","status":"running"}]`
	w.get["/nodes/pve2/lxc/201/config"] = `{}`
	c := w.start(t)

	cfg := config.Default().WithPath(filepath.Join(t.TempDir(), "hemb.json"))
	only := usb
	only.Guests = []string{"hemb-media"}
	cfg.Proxmox = &config.Proxmox{URL: c.BaseURL, Shares: []config.ProxmoxShare{only}}
	cfg.Machines = map[string]config.Machine{
		"192.0.2.61": {ProxmoxGuest: "hemb-media"},
		"192.0.2.62": {ProxmoxGuest: "hemb-home"},
		"192.0.2.70": {Name: "a desktop"},
	}
	if err := cfg.SetSecret(only.SecretName(), "username", "isaac"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetSecret(only.SecretName(), "password", "pw"); err != nil {
		t.Fatal(err)
	}
	var logs []string
	mk := Maker{Client: c, Log: func(g, m string) { logs = append(logs, g+": "+m) }}
	manual, err := mk.Shares(context.Background(), &cfg)
	if err != nil || len(manual) != 0 {
		t.Fatalf("%v %v", manual, err)
	}
	got := strings.Join(w.posts, "\n")
	for _, want := range []string{"POST /storage ", "username=isaac", "PUT /nodes/pve2/lxc/201/config mp0=", "POST /nodes/pve2/lxc/201/status/reboot"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "/lxc/202/") || strings.Contains(got, "/lxc/200/") {
		t.Errorf("a guest that doesn't get the share was changed:\n%s", got)
	}
	if cfg.Machines["192.0.2.61"].MediaDir != "/mnt/media" || cfg.Machines["192.0.2.62"].MediaDir != "" {
		t.Errorf("media_dir: %+v", cfg.Machines)
	}
	if strings.Contains(strings.Join(logs, "\n"), "pw") {
		t.Errorf("the password was logged: %v", logs)
	}
}
