package proxmox

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

type fakeNodeAgent struct{ calls []string }

func (f *fakeNodeAgent) Drives(context.Context) ([]agent.Drive, error) { return nil, nil }
func (f *fakeNodeAgent) MountDrive(_ context.Context, r agent.MountRequest) (string, error) {
	b, _ := json.Marshal(r)
	f.calls = append(f.calls, "mount "+string(b))
	return "mounted", nil
}
func (f *fakeNodeAgent) LXCMount(_ context.Context, r agent.LXCMountRequest) (string, error) {
	b, _ := json.Marshal(r)
	f.calls = append(f.calls, "lxc "+string(b))
	return "passed in", nil
}

func (f *fakeNodeAgent) USB(context.Context) ([]agent.USBDevice, error) { return nil, nil }
func (f *fakeNodeAgent) GPUs(context.Context) ([]agent.GPU, error)      { return nil, nil }
func (f *fakeNodeAgent) LXCDevice(_ context.Context, r agent.LXCDeviceRequest) (string, error) {
	b, _ := json.Marshal(r)
	f.calls = append(f.calls, "device "+string(b))
	return "done", nil
}

func (f *fakeNodeAgent) SetBackupJob(_ context.Context, r agent.BackupJob) (string, error) {
	f.calls = append(f.calls, r.Command())
	return "set", nil
}

func (f *fakeNodeAgent) SMB(context.Context) (agent.SMBState, error) { return agent.SMBState{}, nil }
func (f *fakeNodeAgent) ShareFolder(_ context.Context, r agent.SMBShareRequest) (string, error) {
	b, _ := json.Marshal(r)
	f.calls = append(f.calls, "share "+string(b))
	return "shared", nil
}

func clusterFake(t *testing.T) *writeFake {
	b, err := os.ReadFile("testdata/two-node.json")
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(b, &data); err != nil {
		t.Fatal(err)
	}
	w := &writeFake{get: map[string]string{}}
	for k, v := range data {
		w.get[k] = string(v)
	}
	w.get["/cluster/resources?type=vm"] = `[{"vmid":200,"name":"hemb","node":"pve1","type":"lxc","status":"running","maxmem":2147483648},
		{"vmid":201,"name":"hemb-media","node":"pve1","type":"lxc","status":"running"},
		{"vmid":202,"name":"hemb-home","node":"pve2","type":"lxc","status":"running"}]`
	return w
}

func TestMakerDrives(t *testing.T) {
	w := clusterFake(t)
	c := w.start(t)
	cfg := config.Default().WithPath(filepath.Join(t.TempDir(), "hemb.json"))
	card := config.ProxmoxDrive{Node: "pve1", UUID: "6A3F-1B2C", Label: "MEDIA", FSType: "exfat", At: "/mnt/media", Media: true}
	cfg.Proxmox = &config.Proxmox{URL: c.BaseURL, Drives: []config.ProxmoxDrive{card}}
	cfg.Machines = map[string]config.Machine{
		"192.0.2.61": {ProxmoxGuest: "hemb-media"},
		"192.0.2.62": {ProxmoxGuest: "hemb-home"},
	}
	// no agent on pve1 yet: a step for the person, nothing changed
	mk := Maker{Client: c}
	manual, err := mk.Drives(context.Background(), &cfg)
	if err != nil || len(manual) != 1 || !strings.Contains(manual[0], "agent isn't on pve1") {
		t.Fatalf("%v %v", manual, err)
	}

	cfg.Machines["192.0.2.50"] = config.Machine{ProxmoxNode: "pve1", Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:00"}}
	ag := &fakeNodeAgent{}
	mk.AgentFor = func(_ config.Config, host string) (NodeAgent, error) {
		if host != "192.0.2.50" {
			t.Errorf("agent on %s", host)
		}
		return ag, nil
	}
	if manual, err := mk.Drives(context.Background(), &cfg); err != nil || len(manual) != 0 {
		t.Fatalf("%v %v", manual, err)
	}
	got := strings.Join(ag.calls, "\n")
	for _, want := range []string{`mount {"uuid":"6A3F-1B2C","at":"/mnt/hemb/media","uid":101000,"gid":101000}`,
		`lxc {"id":201,"source":"/mnt/hemb/media","mp":"/mnt/media"}`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in\n%s", want, got)
		}
	}
	if strings.Contains(got, `"id":202`) || len(w.posts) != 0 {
		t.Errorf("a guest on another node was given the drive, or the API was written to:\n%s\n%v", got, w.posts)
	}
	if cfg.Machines["192.0.2.61"].MediaDir != "/mnt/media" {
		t.Errorf("media_dir: %+v", cfg.Machines["192.0.2.61"])
	}

	// already mounted by hand: used where it is, no mount of HEMB's own; a guest named on the other node is reported
	ag.calls = nil
	card.Mounted, card.Guests = "/mnt/usb", []string{"hemb-media", "hemb-home"}
	cfg.Proxmox.Drives = []config.ProxmoxDrive{card}
	manual, err = mk.Drives(context.Background(), &cfg)
	if err != nil || len(manual) != 1 || !strings.Contains(manual[0], "hemb-home: it is on pve2") {
		t.Errorf("%v %v", manual, err)
	}
	if got := strings.Join(ag.calls, "\n"); strings.Contains(got, "mount {") || !strings.Contains(got, `"source":"/mnt/usb"`) || strings.Contains(got, "share {") {
		t.Errorf("calls:\n%s", got)
	}

	// shared on the network from the node: the password comes from beside the config, the node's address is the share's
	ag.calls = nil
	card.Share, card.ShareUser = "media", "family"
	cfg.Proxmox.Drives = []config.ProxmoxDrive{card}
	// hemb-home is on pve2: without the login's password it can't get the drive through the share, and says so
	if manual, err := mk.Drives(context.Background(), &cfg); err != nil || len(manual) != 1 || !strings.Contains(manual[0], "hemb-home: on another node") || !strings.Contains(manual[0], "password of the login family") {
		t.Fatalf("%v %v", manual, err)
	}
	ag.calls = nil
	if err := cfg.SetSecret(card.ShareSecret(), "password", "pw-5678"); err != nil {
		t.Fatal(err)
	}
	w.errs = map[string]string{"GET /storage/hemb-pve1-media": "404 storage 'hemb-pve1-media' does not exist"}
	w.get["/nodes/pve2/lxc/202/config"] = `{}`
	if manual, err := mk.Drives(context.Background(), &cfg); err != nil || len(manual) != 0 {
		t.Fatalf("%v %v", manual, err)
	}
	// with it, Proxmox mounts the share on the other node only, and hemb-home gets it there like any share
	posts := strings.Join(w.posts, "\n")
	for _, want := range []string{"POST /storage ", "nodes=pve2", "server=192.0.2.50", "share=media", "storage=hemb-pve1-media", "username=family",
		"PUT /nodes/pve2/lxc/202/config mp0=%2Fmnt%2Fpve%2Fhemb-pve1-media%2Cmp%3D%2Fmnt%2Fmedia"} {
		if !strings.Contains(posts, want) {
			t.Errorf("no %s in\n%s", want, posts)
		}
	}
	if cfg.Machines["192.0.2.62"].MediaDir != "/mnt/media" {
		t.Errorf("hemb-home's media_dir: %+v", cfg.Machines["192.0.2.62"])
	}
	want := `share {"name":"media","path":"/mnt/usb","user":"family","password":"pw-5678","gid":101000,"addr":"192.0.2.50","note":"MEDIA"}`
	if got := strings.Join(ag.calls, "\n"); !strings.Contains(got, want) {
		t.Errorf("no %s in\n%s", want, got)
	}
}

// With HEMB's agent on the node, a share's folder goes into the guest even though the token may not do it.
func TestSharesThroughNodeAgent(t *testing.T) {
	w := clusterFake(t)
	w.get["/storage/hemb-media"] = `{"type":"cifs","server":"192.0.2.231","share":"usb"}`
	w.get["/nodes/pve1/lxc/201/config"] = `{}`
	w.errs = map[string]string{"PUT /nodes/pve1/lxc/201/config": "403 Only root can pass arbitrary filesystem paths."}
	c := w.start(t)
	cfg := config.Default().WithPath(filepath.Join(t.TempDir(), "hemb.json"))
	s := usb
	s.Guests = []string{"hemb-media"}
	cfg.Proxmox = &config.Proxmox{URL: c.BaseURL, Shares: []config.ProxmoxShare{s}}
	cfg.Machines = map[string]config.Machine{"192.0.2.61": {ProxmoxGuest: "hemb-media"},
		"192.0.2.50": {ProxmoxNode: "pve1", Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:00"}}}
	ag := &fakeNodeAgent{}
	mk := Maker{Client: c, AgentFor: func(config.Config, string) (NodeAgent, error) { return ag, nil }}
	manual, err := mk.Shares(context.Background(), &cfg)
	if err != nil || len(manual) != 0 || len(ag.calls) != 1 || !strings.Contains(ag.calls[0], `"source":"/mnt/pve/hemb-media"`) {
		t.Errorf("%v %v %v", manual, err, ag.calls)
	}
	if cfg.Machines["192.0.2.61"].MediaDir != "/mnt/media" {
		t.Error("media_dir not set")
	}
}

func TestNodeKeyAndPairNode(t *testing.T) {
	state := t.TempDir()
	pub, cmd, err := NodeKey(state)
	if err != nil || !strings.HasPrefix(pub, "ssh-ed25519 ") || cmd != "echo '"+pub+"' >> /root/.ssh/authorized_keys" {
		t.Fatalf("%q %q %v", pub, cmd, err)
	}
	if again, _, _ := NodeKey(state); again != pub {
		t.Error("a second ask must give the same key until it is used")
	}
	bin := filepath.Join(state, "hemb")
	_ = os.WriteFile(bin, []byte("fake hemb"), 0o755)
	var ssh []string
	run := func(_ context.Context, stdin io.Reader, args ...string) (string, error) {
		c := args[len(args)-1]
		ssh = append(ssh, c)
		if c == "sh -s" {
			in, _ := io.ReadAll(stdin)
			if strings.Contains(string(in), "docker") && !strings.Contains(string(in), "After=network-online.target docker.service") {
				t.Errorf("Docker must not go on a node:\n%s", in)
			}
			if strings.Contains(string(in), "apt-get") {
				t.Errorf("nothing is installed on a node:\n%s", in)
			}
			return "Pairing code: K7QM-2XRA-PDNE\n", nil
		}
		return "", nil
	}
	pair := func(_ context.Context, addr, code, _ string) (string, string, agent.Facts, error) {
		if addr != "127.0.0.1:8781" || code != "K7QM-2XRA-PDNE" {
			t.Errorf("pair %s %s", addr, code)
		}
		return "sha256:" + strings.Repeat("ab", 32), "token-placeholder", agent.Facts{Version: "dev"}, nil
	}
	ln := listenOnce(t)
	cfg := config.Default().WithPath(filepath.Join(state, "hemb.json"))
	mk := Maker{Run: run, Pair: pair, Binary: bin, SSHPort: ln}
	host, err := mk.PairNode(context.Background(), &cfg, Node{Name: "pve1", IP: "127.0.0.1"}, state, false)
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("%q %v", host, err)
	}
	m := cfg.Machines[host]
	if m.ProxmoxNode != "pve1" || m.Platform != "proxmox" || !m.Paired() || NodeHost(cfg, "pve1") != host {
		t.Errorf("machine: %+v", m)
	}
	if len(ssh) != 4 || !strings.Contains(ssh[3], "cat $t > $f") {
		t.Errorf("ssh: %q (the key must come out in place: the file is shared by the cluster)", ssh)
	}
	if _, err := os.Stat(filepath.Join(state, "proxmox-node-key")); !os.IsNotExist(err) {
		t.Error("the used one-time key is still on disk")
	}
}

// listenOnce is a port that accepts connections (the bootstrap checks the SSH port before signing in).
func listenOnce(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return port
}
