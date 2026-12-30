package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
)

type usbOnly struct {
	proxmox.NodeAgent
	given *[]agent.LXCDeviceRequest
}

func (usbOnly) USB(context.Context) ([]agent.USBDevice, error) {
	return []agent.USBDevice{{ID: "10c4:ea60", Name: "Nabu Casa SkyConnect", Port: "1-1", Path: "/dev/serial/by-id/usb-Sky-if00"},
		{ID: "0658:0200", Name: "Z-Stick", Port: "1-2", Path: "/dev/serial/by-id/usb-0658-if00"}, {ID: "8087:0a2b", Name: "Bluetooth", Port: "1-3"}}, nil
}
func (a usbOnly) LXCDevice(_ context.Context, r agent.LXCDeviceRequest) (string, error) {
	*a.given = append(*a.given, r)
	return "done", nil
}

func TestProxmoxUSBCommand(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := map[string]string{
			"/version": `{"version":"9.0"}`, "/cluster/status": `[{"type":"node","name":"pve1","online":1,"local":1}]`,
			"/cluster/resources":         `[{"vmid":201,"name":"hemb-home","node":"pve1","type":"lxc","status":"running","tags":"hemb"},{"vmid":202,"name":"haos","node":"pve2","type":"qemu","status":"running","tags":"hemb"}]`,
			"/nodes/pve1/lxc/201/config": `{}`}[strings.TrimPrefix(r.URL.Path, "/api2/json")]
		if data == "" {
			data = `{}`
			if strings.Contains(r.URL.Path, "/nodes/pve1/") && !strings.HasSuffix(r.URL.Path, "/status") {
				data = `[]`
			}
		}
		_, _ = w.Write([]byte(`{"data":` + data + `}`))
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "hemb.json")
	cfg := config.Default().WithPath(path)
	cfg.Proxmox = &config.Proxmox{URL: srv.URL, TokenID: "hemb@pve!hemb", Fingerprint: proxmox.Fingerprint(srv.Certificate().Raw)}
	cfg.Machines = map[string]config.Machine{"192.0.2.50": {Name: "pve1", ProxmoxNode: "pve1", Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:00"}}}
	if err := cfg.SetProxmoxSecret("placeholder"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	var given []agent.LXCDeviceRequest
	run := func(args ...string) (string, error) {
		cfg, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		c, err := proxmoxClient(cfg)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		mk := proxmox.Maker{Client: c, AgentFor: func(config.Config, string) (proxmox.NodeAgent, error) { return usbOnly{given: &given}, nil }}
		err = usbCmd(mk, cfg, cat, args, &out)
		return out.String(), err
	}
	for what, args := range map[string][]string{"say which one": {"give", "hemb-home"}, "no guest called": {"give", "nope", "sky"}, "0 sticks on pve1": {"give", "hemb-home", "conbee"},
		"0 sticks of hemb-home": {"take", "hemb-home"}, "usage": {"lend", "hemb-home"}, "stick's ID is enough": {"give", "haos", "sky"}} {
		if _, err := run(args...); err == nil || !strings.Contains(err.Error(), what) {
			t.Errorf("%v: %v", args, err)
		}
	}
	if out, err := run("give", "hemb-home", "skyconnect"); err != nil || len(given) != 1 || given[0].Path != "/dev/serial/by-id/usb-Sky-if00" || given[0].ID != 201 {
		t.Fatalf("%v %v\n%s", err, given, out)
	}
	if out, err := run(); err != nil || !strings.Contains(out, "10c4:ea60  Nabu Casa SkyConnect  -> hemb-home") || strings.Count(out, "->") != 1 {
		t.Errorf("%v\n%s", err, out)
	}
	cfg, _ = config.Load(path)
	if len(cfg.Proxmox.USB) != 1 || cfg.Proxmox.USB[0].Node != "pve1" {
		t.Errorf("%+v", cfg.Proxmox.USB)
	}
	if _, err := run("take", "hemb-home"); err != nil {
		t.Error(err)
	}
	if cfg, _ = config.Load(path); len(cfg.Proxmox.USB) != 0 {
		t.Errorf("%+v", cfg.Proxmox.USB)
	}
}
