package config

import "testing"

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
