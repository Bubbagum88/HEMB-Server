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

	"github.com/Bubbagum88/hemb-server/internal/config"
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
		"pve1: Intel(R) Core(TM)2 Duo CPU T7500 @ 2.20GHz, 2 threads",
		"runs:     LXC and VMs; newest VM CPU type kvm64",
		"runs:     LXC and VMs; newest VM CPU type x86-64-v2-AES",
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
