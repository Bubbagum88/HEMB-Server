package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
)

// TestProxmoxApply makes a planned guest end to end against a fake Proxmox API, a fake SSH client and a fake agent:
// template, create, address, agent copied and started, pairing, key removed, apps moved to the guest.
func TestProxmoxApply(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.RequestURI(), "/api2/json")
		mu.Lock()
		defer mu.Unlock()
		if r.Method != http.MethodGet {
			_ = r.ParseForm()
			calls = append(calls, r.Method+" "+p+" "+r.PostForm.Encode())
			_, _ = w.Write([]byte(`{"data":"UPID:pve2:1:2:3:vzcreate:201:hemb@pve!hemb:"}`))
			return
		}
		calls = append(calls, "GET "+p)
		switch {
		case strings.Contains(p, "/tasks/"):
			_, _ = w.Write([]byte(`{"data":{"status":"stopped","exitstatus":"OK"}}`))
		case p == "/nodes/pve2/storage/local/content?content=vztmpl":
			_, _ = w.Write([]byte(`{"data":[]}`))
		case p == "/nodes/pve2/aplinfo":
			_, _ = w.Write([]byte(`{"data":[{"template":"debian-13-standard_13.1-2_amd64.tar.zst","section":"system"}]}`))
		case p == "/cluster/nextid":
			_, _ = w.Write([]byte(`{"data":"201"}`))
		case p == "/nodes/pve2/lxc/201/interfaces":
			_, _ = w.Write([]byte(`{"data":[{"name":"lo","inet":"127.0.0.1/8"},{"name":"eth0","inet":"127.0.0.1/24"}]}`))
		default:
			http.Error(w, "no such path", http.StatusNotImplemented)
		}
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	proxmox.PollEvery = time.Millisecond

	// something listening, standing in for the guest's SSH server
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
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

	var ssh []string
	run := func(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
		cmd := args[len(args)-1]
		var in []byte
		if stdin != nil {
			in, _ = io.ReadAll(stdin)
		}
		ssh = append(ssh, cmd)
		if !strings.Contains(strings.Join(args, " "), "-p "+port+" root@127.0.0.1") {
			t.Errorf("ssh args: %v", args)
		}
		switch {
		case strings.HasPrefix(cmd, "cat > /usr/local/bin/hemb.new"):
			if string(in) != "fake hemb binary" {
				t.Errorf("binary sent: %q", in)
			}
		case cmd == "sh -s":
			if !strings.Contains(string(in), "systemctl enable hemb-agent") || !strings.Contains(string(in), "ExecStart=/usr/local/bin/hemb agent") {
				t.Errorf("setup script:\n%s", in)
			}
			return "installing Docker\nPairing code: K7QM-2XRA-PDNE (works once, for 15 minutes)\n", nil
		}
		return "", nil
	}
	pairAgentWith = func(ctx context.Context, addr, code, name string) (string, string, agent.Facts, error) {
		if addr != "127.0.0.1:8781" || code != "K7QM-2XRA-PDNE" {
			t.Errorf("pair %s %s", addr, code)
		}
		return "sha256:" + strings.Repeat("cd", 32), "agent-token-placeholder", agent.Facts{Version: "dev"}, nil
	}
	defer func() { pairAgentWith = agent.Pair }()

	dir := t.TempDir()
	bin := filepath.Join(dir, "hemb")
	if err := os.WriteFile(bin, []byte("fake hemb binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "hemb.json")
	cfg := config.Default()
	cfg.Components = []config.Instance{{ID: "sonarr", Install: true}, {ID: "mosquitto-docker", Install: true}}
	cfg.Proxmox = &config.Proxmox{URL: srv.URL, Grouping: "one"}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	cfg, _ = config.Load(path)
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	f := proxmox.Facts{Cluster: "homelab", Quorate: true, CanCreate: true, Nodes: []proxmox.Node{
		testNode("pve1", 2, 1000, "kvm64"), testNode("pve2", 4, 4000, "x86-64-v2")}}

	var out bytes.Buffer
	ga := guestApply{client: &proxmox.Client{BaseURL: srv.URL, TokenID: "hemb@pve!hemb", Secret: "placeholder", Fingerprint: proxmox.Fingerprint(srv.Certificate().Raw)},
		run: run, binary: bin, sshWait: 5 * time.Second, sshPort: port, out: &out}

	// a dry run shows the request and makes nothing
	if err := ga.apply(cfg, f, cat, nil, true, false, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "POST /nodes/pve2/lxc") || len(calls) != 0 {
		t.Errorf("dry run:\n%s\n%v", out.String(), calls)
	}
	// "no" at the question makes nothing
	out.Reset()
	if err := ga.apply(cfg, f, cat, nil, false, false, bufio.NewReader(strings.NewReader("n\n"))); err == nil || len(calls) != 0 {
		t.Errorf("made after a no: %v", calls)
	}

	out.Reset()
	if err := ga.apply(cfg, f, cat, nil, false, true, nil); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	all := strings.Join(calls, "\n")
	for _, want := range []string{
		"POST /nodes/pve2/aplinfo storage=local&template=debian-13-standard_13.1-2_amd64.tar.zst",
		"POST /nodes/pve2/lxc ", "hostname=hemb", "ostemplate=local%3Avztmpl%2Fdebian-13-standard_13.1-2_amd64.tar.zst",
		"ssh-public-keys=ssh-ed25519+", "tags=hemb", "vmid=201",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("API calls lack %q:\n%s", want, all)
		}
	}
	if len(ssh) != 4 || ssh[0] != "true" || ssh[2] != "sh -s" || !strings.Contains(ssh[3], "authorized_keys") {
		t.Errorf("ssh commands: %q", ssh)
	}
	got, _ := config.Load(path)
	m := got.Machines["127.0.0.1"]
	if m.ProxmoxGuest != "hemb" || !m.Paired() || got.AgentToken("127.0.0.1") != "agent-token-placeholder" {
		t.Errorf("machine: %+v", m)
	}
	for _, inst := range got.Components {
		if inst.Host != "127.0.0.1" {
			t.Errorf("%s not moved: %+v", inst.ID, inst)
		}
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "state", "*.key")); len(matches) != 0 {
		t.Errorf("the one-time key file stays: %v", matches)
	}
	if !strings.Contains(out.String(), "hemb: ready at 127.0.0.1 (CT 201 on pve2)") {
		t.Errorf("said:\n%s", out.String())
	}

	// again: the guest exists and is paired, so nothing is made
	f.Guests = []proxmox.Guest{{ID: 201, Name: "hemb", Node: "pve2", Kind: "lxc", Status: "running", Tags: []string{"hemb"}}}
	calls = nil
	out.Reset()
	if err := ga.apply(got, f, cat, nil, false, true, nil); err != nil || len(calls) != 0 || !strings.Contains(out.String(), "already made and paired") {
		t.Errorf("second apply: %v %v\n%s", err, calls, out.String())
	}

	// with nothing to make, the sticks are still looked at (this fake can't be read that far, and says so)
	got.Proxmox.USB = []config.ProxmoxUSB{{Node: "pve2", Guest: "hemb", ID: "10c4:ea60"}}
	if err := ga.apply(got, f, cat, nil, false, true, nil); err == nil || !strings.Contains(err.Error(), "usb sticks") {
		t.Errorf("sticks skipped: %v", err)
	}
}
