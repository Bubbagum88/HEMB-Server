package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
)

// TestProxmoxConnectAndFacts runs connect, node and facts against a fake Proxmox API serving the two-node fixture.
func TestProxmoxConnectAndFacts(t *testing.T) {
	const secret = "11111111-2222-3333-4444-555555555555" // placeholder
	b, err := os.ReadFile("../../internal/proxmox/testdata/two-node.json")
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(b, &data); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PVEAPIToken=hemb@pve!hemb="+secret {
			http.Error(w, "authentication failure", http.StatusUnauthorized)
			return
		}
		d, ok := data[strings.TrimPrefix(r.URL.RequestURI(), "/api2/json")]
		if !ok {
			http.Error(w, "no such path", http.StatusNotImplemented)
			return
		}
		_, _ = w.Write([]byte(`{"data":` + string(d) + `}`))
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()

	path := filepath.Join(t.TempDir(), "hemb.json")
	if err := config.Default().Save(path); err != nil {
		t.Fatal(err)
	}
	load := func() config.Config {
		cfg, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}

	// a "no" at the certificate question sends nothing and saves nothing
	var out bytes.Buffer
	if err := proxmoxConnect(load(), srv.URL, "hemb@pve!hemb", "", bufio.NewReader(strings.NewReader("n\n")), &out); err == nil {
		t.Fatal("connected without a confirmed certificate")
	}
	if load().Proxmox != nil {
		t.Fatal("saved after a no")
	}
	if err := proxmoxConnect(load(), srv.URL, "hemb@pve!hemb", "", bufio.NewReader(strings.NewReader("y\n"+secret+"\n")), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Connected to Proxmox VE 9.3.1, cluster homelab, 2 node(s)") {
		t.Errorf("connect said:\n%s", out.String())
	}
	cfg := load()
	if cfg.Proxmox == nil || cfg.Proxmox.URL != srv.URL || !strings.HasPrefix(cfg.Proxmox.Fingerprint, "sha256:") || cfg.ProxmoxSecret() != secret {
		t.Fatalf("saved: %+v", cfg.Proxmox)
	}
	if raw, _ := os.ReadFile(path); bytes.Contains(raw, []byte(secret)) {
		t.Fatal("the secret is in hemb.json")
	}

	if err := cmdProxmox(path, []string{"node", "pve2", "link_mbps=100", "battery=no", "power_on=press its power button"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdProxmox(path, []string{"node", "pve1", "speed=fast"}); err == nil {
		t.Error("unknown key accepted")
	}
	out.Reset()
	if err := proxmoxFacts(load(), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"cluster homelab (quorate)",
		"pve1: Intel(R) Core(TM)2 Duo CPU T7250 @ 2.00GHz, 2 threads",
		"runs:     LXC and VMs; newest VM CPU type kvm64",
		"runs:     LXC and VMs; newest VM CPU type x86-64-v2\n",
		"storage:  local-lvm (lvmthin) 569 of 569 GB free: images, rootdir",
		"bridge:   vmbr0 on enp5s0",
		"you said: 100 Mb/s, no battery",
		"VM CPU type kvm64: the newest type every node can run, set by pve1",
		"? how fast is pve1's network",
		"! pve2's network is 100 Mb/s",
		"can read but not create guests",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("facts lack %q:\n%s", want, out.String())
		}
	}
}

// TestProxmoxPlanAndSet plans the real catalog's apps on the two-node fixture, then moves a guest and checks that
// the change is shown and saved.
func TestProxmoxPlanAndSet(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "hemb.json")
	cfg := config.Default()
	cfg.Components = []config.Instance{{ID: "mosquitto-docker", Install: true}, {ID: "sonarr", Install: true}}
	yes, no := true, false
	cfg.Proxmox = &config.Proxmox{URL: "https://192.0.2.50:8006", Nodes: map[string]config.ProxmoxNode{
		"pve1": {Battery: &yes, LinkMbps: 1000}, "pve2": {Battery: &no, LinkMbps: 100}}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	cfg, _ = config.Load(path)
	f := proxmox.Facts{Cluster: "homelab", Quorate: true, Nodes: []proxmox.Node{
		testNode("pve1", 2, 4000, "kvm64"), testNode("pve2", 4, 4000, "x86-64-v2")}}
	f.Nodes[0].Votes = 2

	p, err := planWith(cfg, f, cat)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	printPlan(&out, p)
	for _, want := range []string{"guest hemb-home  LXC on pve1", "apps:  mosquitto-docker", "it holds the most quorum votes",
		"guest hemb-media  LXC on pve", "apps:  sonarr"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("plan lacks %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if err := setGuest(cfg, f, cat, "hemb-home", []string{"node=pve2"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "node: pve1 -> pve2") || !strings.Contains(out.String(), "new: on pve2: it stops on every power cut") {
		t.Errorf("set said:\n%s", out.String())
	}
	if got, _ := config.Load(path); got.Proxmox.Guests["hemb-home"].Node != "pve2" {
		t.Errorf("not saved: %+v", got.Proxmox.Guests)
	}
	if err := setGuest(cfg, f, cat, "hemb-home", []string{"kind=box"}, &out); err == nil {
		t.Error("a bad kind was accepted")
	}
}

func testNode(name string, threads, memMB int, level string) proxmox.Node {
	flags := map[string]bool{}
	if level != "kvm64" {
		for _, f := range strings.Fields("cx16 lahf_lm popcnt sse4_1 sse4_2 ssse3") {
			flags[f] = true
		}
	}
	return proxmox.Node{Name: name, Online: true, MemMB: memMB, UsedMB: 500,
		CPU:     proxmox.CPU{Model: name, Threads: threads, HVM: true, Flags: flags},
		Storage: []proxmox.Storage{{ID: "local", Active: true, FreeGB: 90, Content: map[string]bool{"vztmpl": true}}, {ID: "local-lvm", Active: true, FreeGB: 500, Content: map[string]bool{"images": true, "rootdir": true}}},
		Bridges: []proxmox.Bridge{{Name: "vmbr0", Active: true, CIDR: "192.0.2.50/24"}}}
}
