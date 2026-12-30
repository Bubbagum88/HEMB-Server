package config

import (
	"strings"
	"testing"
)

func TestProxmoxUSB(t *testing.T) {
	sky := ProxmoxUSB{Node: "pve1", Guest: "haos", ID: "10c4:ea60", Name: "SkyConnect", Path: "/dev/serial/by-id/usb-Sky-if00"}
	check := func(us ...ProxmoxUSB) string { return strings.Join((&Proxmox{USB: us}).validateUSB(), "; ") }
	if e := check(sky); e != "" {
		t.Error(e)
	}
	other := sky
	other.Guest = "hemb-home"
	if e := check(sky, other); !strings.Contains(e, "one guest only") {
		t.Errorf("one stick in two guests: %q", e)
	}
	gone := sky
	gone.Remove = true
	if e := check(gone, other); e != "" {
		t.Errorf("moving from one guest to another: %s", e)
	}
	for what, f := range map[string]func(*ProxmoxUSB){"node": func(u *ProxmoxUSB) { u.Node = "" }, "id": func(u *ProxmoxUSB) { u.ID = "10c4:ea60,host=1" },
		"port": func(u *ProxmoxUSB) { u.Port = "1-1,x" }, "path": func(u *ProxmoxUSB) { u.Path = "/dev/sda" }} {
		u := sky
		f(&u)
		if check(u) == "" {
			t.Errorf("a bad %s is accepted", what)
		}
	}
	two := sky
	two.Port = "1-1.2"
	if sky.Mapping() != "hemb-10c4-ea60" || two.Mapping() != "hemb-10c4-ea60-1-1-2" {
		t.Errorf("%s %s", sky.Mapping(), two.Mapping())
	}

	var p Proxmox
	p.SetUSB([]ProxmoxUSB{sky}, nil)
	p.SetUSB([]ProxmoxUSB{other}, p.USB) // moved: taken out of haos first
	if len(p.USB) != 2 || !p.USB[0].Remove || p.USB[0].Guest != "haos" || p.USB[1].Guest != "hemb-home" {
		t.Errorf("%+v", p.USB)
	}
	p.SetUSB([]ProxmoxUSB{sky}, p.USB) // changed their mind before HEMB got to it
	if len(p.USB) != 2 || p.USB[0].Guest != "hemb-home" || !p.USB[0].Remove || p.USB[1].Remove {
		t.Errorf("%+v", p.USB)
	}
}
