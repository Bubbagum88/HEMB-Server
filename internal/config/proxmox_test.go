package config

import (
	"strings"
	"testing"
)

func TestSetProxmoxNode(t *testing.T) {
	var p Proxmox
	for _, kv := range [][2]string{{"link_mbps", "100Mbps"}, {"battery", "no"}, {"role", "test"}, {"power_on", "press it"}} {
		if err := p.SetProxmoxNode("pve2", kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
	}
	n := p.Nodes["pve2"]
	if n.LinkMbps != 100 || n.Battery == nil || *n.Battery || n.Role != "test" || n.PowerOn != "press it" {
		t.Fatalf("%+v", n)
	}
	for _, bad := range [][2]string{{"link_mbps", "fast"}, {"battery", "maybe"}, {"role", "boss"}, {"color", "red"}} {
		if err := p.SetProxmoxNode("pve2", bad[0], bad[1]); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	for _, k := range []string{"link_mbps", "battery", "role", "power_on"} {
		if err := p.SetProxmoxNode("pve2", k, ""); err != nil {
			t.Fatal(err)
		}
	}
	if len(p.Nodes) != 0 {
		t.Errorf("an empty entry stays: %+v", p.Nodes)
	}
}

func TestSetProxmoxGuest(t *testing.T) {
	var p Proxmox
	for _, kv := range [][2]string{{"node", "pve1"}, {"kind", "vm"}, {"ram_mb", "2048"}, {"address", "192.168.1.56/24"}, {"apps", "a, b"}, {"apps", "+c"}, {"apps", "-a"}} {
		if err := p.SetProxmoxGuest("g", kv[0], kv[1]); err != nil {
			t.Fatal(kv, err)
		}
	}
	g := p.Guests["g"]
	if g.Node != "pve1" || g.Kind != "vm" || g.RAMMB != 2048 || g.Address != "192.168.1.56/24" || len(g.Apps) != 2 || g.Apps[0] != "b" || g.Apps[1] != "c" {
		t.Fatalf("%+v", g)
	}
	for _, bad := range [][2]string{{"kind", "box"}, {"cores", "0"}, {"ram_mb", "lots"}, {"address", "192.168.1.56"}, {"skip", "maybe"}, {"color", "red"}} {
		if err := p.SetProxmoxGuest("g", bad[0], bad[1]); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	for _, k := range []string{"node", "kind", "ram_mb", "address", "apps"} {
		if err := p.SetProxmoxGuest("g", k, ""); err != nil {
			t.Fatal(err)
		}
	}
	if len(p.Guests) != 0 {
		t.Errorf("an empty entry stays: %+v", p.Guests)
	}
}

func TestProxmoxShares(t *testing.T) {
	ok := ProxmoxShare{Share: Share{Source: "//192.0.2.231/usb", At: "/mnt/media"}, Media: true}
	if ok.StorageID() != "hemb-media" || !ok.ForGuest("anything") {
		t.Errorf("%q", ok.StorageID())
	}
	ok.Guests = []string{"hemb-media"}
	if ok.ForGuest("hemb-home") || !ok.ForGuest("hemb-media") {
		t.Error("guests")
	}
	for name, c := range map[string]struct {
		s    []ProxmoxShare
		want string
	}{
		"fine":        {[]ProxmoxShare{ok}, ""},
		"bad source":  {[]ProxmoxShare{{Share: Share{Source: "usb", At: "/mnt/media"}}}, "source must be"},
		"bad storage": {[]ProxmoxShare{{Share: Share{Source: "//r/usb", At: "/mnt/media"}, Storage: "Media!"}}, "Proxmox storage ID"},
		"same twice":  {[]ProxmoxShare{ok, {Share: Share{Source: "//r/b", At: "/mnt/b"}, Storage: "hemb-media"}}, "used by two shares"},
		"smb version": {[]ProxmoxShare{{Share: Share{Source: "//r/usb", At: "/mnt/media"}, SMBVersion: "1.0"}}, "smb_version"},
	} {
		got := strings.Join((&Proxmox{Shares: c.s}).validateShares(), "; ")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
