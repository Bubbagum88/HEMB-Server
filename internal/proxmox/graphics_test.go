package proxmox

import (
	"context"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

func TestGraphics(t *testing.T) {
	ctx := context.Background()
	d := newUSBPVE(t)
	mk, cfg, cat := usbSetup(t, d, false)
	jelly := config.Instance{ID: "jellyfin", Host: "192.0.2.61", Install: true, Vars: map[string]string{"gpu": "none"}}
	cfg.Components = append(cfg.Components, jelly)
	if m, err := mk.Graphics(ctx, &cfg, cat); err != nil || len(m) != 0 {
		t.Fatalf("nobody asked for graphics: %v %v", m, err)
	}
	cfg.Components[2].Vars["gpu"] = "intel-amd"
	m, err := mk.Graphics(ctx, &cfg, cat)
	if err != nil || len(m) != 1 || !strings.Contains(m[0], "Shell of pve1") || !strings.Contains(m[0], "pct set 201 -dev0 /dev/dri/renderD128,gid=44,mode=0660 && pct reboot 201") {
		t.Fatalf("without the agent: %v %v", m, err)
	}

	cfg.Machines["192.0.2.50"] = config.Machine{ProxmoxNode: "pve1", Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:00"}}
	ag := &usbAgent{d: d}
	mk.AgentFor = func(config.Config, string) (NodeAgent, error) { return ag, nil }
	if m, err := mk.Graphics(ctx, &cfg, cat); err != nil || len(m) != 1 || !strings.Contains(m[0], "Jellyfin is set to use") || !strings.Contains(m[0], "gpu=none") || len(d.writes) != 0 {
		t.Errorf("a node without graphics: %v %v", m, err)
	}
	ag.gpus = []agent.GPU{{Path: "/dev/dri/renderD129", Driver: "amdgpu"}, {Path: "/dev/dri/renderD130", Driver: "i915"}}
	for range 2 { // the second time changes nothing
		if m, err := mk.Graphics(ctx, &cfg, cat); err != nil || len(m) != 0 || len(d.writes) != 1 {
			t.Fatalf("%v %v %v", m, err, d.writes)
		}
	}
	if !strings.HasPrefix(d.conf["201"]["dev0"], "/dev/dri/renderD129") || cfg.Machines["192.0.2.61"].GPU != "intel-amd" {
		t.Errorf("%v %+v", d.conf, cfg.Machines)
	}

	d.conf["201"] = map[string]string{"mp0": "/dev/dri,mp=/dev/dri", "description": "x"} // by hand, another way
	if m, err := mk.Graphics(ctx, &cfg, cat); err != nil || len(m) != 0 || len(d.writes) != 1 {
		t.Errorf("%v %v %v", m, err, d.writes)
	}

	// a cut before or after the agent did it: again ends the same
	for _, cut := range []int{1, -1} {
		d.conf["201"], d.writes, d.cut = map[string]string{"description": "uses /dev/dri"}, nil, cut
		if m, err := mk.Graphics(ctx, &cfg, cat); err != nil || len(m) != 1 {
			t.Errorf("cut %d: %v %v", cut, m, err)
		}
		d.cut = 0
		if m, err := mk.Graphics(ctx, &cfg, cat); err != nil || len(m) != 0 || !strings.HasPrefix(d.conf["201"]["dev0"], "/dev/dri/renderD129") {
			t.Errorf("cut %d, again: %v %v %v", cut, m, err, d.conf["201"])
		}
	}
}
