package config

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestMoveMachine(t *testing.T) {
	c := Default().WithPath(filepath.Join(t.TempDir(), "hemb.json"))
	c.ServerIP = "192.168.1.10"
	c.HA.URL = "http://192.168.1.5:8123"
	share := Share{At: "/mnt/media", Source: "//nas.lan/media"}
	c.Machines = map[string]Machine{
		"192.168.1.5":  {Name: "NAS", Agent: &AgentLink{Port: 8781, Fingerprint: "sha256:aa"}, Shares: []Share{share}},
		"192.168.1.50": {Name: "Pi", Agent: &AgentLink{Port: 8781, Fingerprint: "sha256:bb"}},
	}
	c.Components = []Instance{
		{ID: "immich", Host: "192.168.1.5", Install: true},
		{ID: "navidrome", Host: "192.168.1.50", Install: true},
		{ID: "jellyfin", Install: true},
		{ID: "sonarr", Install: true, Vars: map[string]string{"remote_path": "//192.168.1.5/media"}},
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.SetAgentToken("192.168.1.5", "key-nas"))
	must(c.SetAgentToken("192.168.1.50", "key-pi"))
	must(c.SetSecret(ShareSecretName("192.168.1.5", share), "username", "media"))
	must(c.SetSecret(ShareSecretName("192.168.1.5", share), "password", "pw"))

	left, err := c.MoveMachine("192.168.1.5", "192.168.1.77")
	must(err)
	if _, ok := c.Machines["192.168.1.5"]; ok {
		t.Error("the old entry should be gone")
	}
	if m := c.Machines["192.168.1.77"]; m.Name != "NAS" || m.Agent == nil || m.Agent.Fingerprint != "sha256:aa" {
		t.Errorf("moved entry: %+v", m)
	}
	if c.Components[0].Host != "192.168.1.77" || c.Components[1].Host != "192.168.1.50" || c.Components[2].Host != "" {
		t.Errorf("hosts: %+v", c.Components)
	}
	if c.AgentToken("192.168.1.77") != "key-nas" || c.AgentToken("192.168.1.5") != "" {
		t.Error("the agent's key moves with the machine")
	}
	if c.AgentToken("192.168.1.50") != "key-pi" {
		t.Error("192.168.1.50's key starts like 192.168.1.5's, and must stay where it is")
	}
	if u, _ := c.Secret(ShareSecretName("192.168.1.77", share), "username"); u != "media" {
		t.Errorf("share login moved: %q", u)
	}
	if p, _ := c.Secret(ShareSecretName("192.168.1.77", share), "password"); p != "pw" {
		t.Errorf("share password moved: %q", p)
	}
	if want := []string{"components.sonarr.vars.remote_path", "ha.url"}; !reflect.DeepEqual(left, want) {
		t.Errorf("left %v, want %v", left, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("still valid: %v", err)
	}
}
