package config

import (
	"strings"
	"testing"
)

func TestValidateMachines(t *testing.T) {
	cases := []struct {
		name string
		m    map[string]Machine
		want string
	}{
		{"ok", map[string]Machine{"nas.lan": {Platform: "synology", Arch: "amd64", GPU: "intel-amd", MediaDir: "/volume1/media", PUID: 1026, PGID: 100, Network: "192.168.1.0/24"}}, ""},
		{"notes only", map[string]Machine{"192.168.1.20": {Name: "laptop", PowerOn: "press the button"}}, ""},
		{"local", map[string]Machine{"local": {Name: "x"}}, "this machine needs none"},
		{"platform", map[string]Machine{"a": {Platform: "dos"}}, `platform "dos"`},
		{"arch", map[string]Machine{"a": {Arch: "x86_64"}}, `arch "x86_64"`},
		{"gpu", map[string]Machine{"a": {GPU: "intel"}}, `gpu "intel"`},
		{"path", map[string]Machine{"a": {MediaDir: "media"}}, "media_dir must be an absolute path"},
		{"network", map[string]Machine{"a": {Network: "192.168.1.0"}}, "network must be like"},
		{"negative", map[string]Machine{"a": {RAMMB: -1}}, "can't be negative"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			c.Machines = tc.m
			err := c.Validate()
			if tc.want == "" && err != nil {
				t.Fatal(err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestNetworkOf(t *testing.T) {
	c := Default()
	c.Home = &Home{Networks: []string{"192.168.1.0/24", "192.168.20.0/24"}}
	c.Machines = map[string]Machine{"NAS.lan": {Network: "10.0.0.0/24"}, "192.168.30.9": {Network: "192.168.30.0/24"}}
	for host, want := range map[string]string{
		"192.168.1.20": "192.168.1.0/24",
		"192.168.20.5": "192.168.20.0/24",
		"nas.lan":      "10.0.0.0/24", // by the entry, case-insensitive
		"192.168.30.9": "192.168.30.0/24",
		"10.0.0.7":     "10.0.0.0/24", // inside a machine's network
		"172.16.0.1":   "",
		"laptop.local": "",
	} {
		if got := c.NetworkOf(host); got != want {
			t.Errorf("NetworkOf(%s) = %q, want %q", host, got, want)
		}
	}
}

func TestMachineFacts(t *testing.T) {
	m := Machine{Name: "NAS", Platform: "truenas", Arch: "amd64", Cores: 4, RAMMB: 16384, GPU: "none", MediaDir: "/mnt/tank/media", PUID: 568, PGID: 568}
	if got, want := m.Facts(), "TrueNAS, amd64, 4 cores, 16384 MB, media at /mnt/tank/media (568:568)"; got != want {
		t.Errorf("Facts = %q, want %q", got, want)
	}
	if got := m.Label("nas.lan"); got != "NAS (nas.lan)" {
		t.Errorf("Label = %q", got)
	}
	if !(Machine{Platform: "haos"}).Appliance() || (Machine{Platform: "linux"}).Appliance() {
		t.Error("only Home Assistant OS is an appliance")
	}
}

func TestInstallOnPairedMachine(t *testing.T) {
	c := Default()
	c.Components = []Instance{{ID: "jellyfin", Host: "NAS.lan", Install: true}}
	c.Machines = map[string]Machine{"nas.lan": {Agent: &AgentLink{Port: DefaultAgentPort, Fingerprint: "sha256:ab"}}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.Components[0].InstallsHere() {
		t.Error("it installs on nas.lan, not here")
	}
	c.Machines["nas.lan"] = Machine{Agent: &AgentLink{Port: 0, Fingerprint: "ab"}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "agent needs a port") {
		t.Errorf("bad agent link: %v", err)
	}
	c.Machines["nas.lan"] = Machine{Platform: "haos", Agent: &AgentLink{Port: 8781, Fingerprint: "sha256:ab"}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "can't run the HEMB agent") {
		t.Errorf("haos agent: %v", err)
	}
	c.Machines = nil
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "only once that machine is paired") {
		t.Errorf("unpaired: %v", err)
	}
	// the key is a secret beside the config
	c = c.WithPath(t.TempDir() + "/hemb.json")
	if err := c.SetAgentToken("NAS.lan", "tok"); err != nil || c.AgentToken("nas.lan") != "tok" {
		t.Errorf("token: %v %q", err, c.AgentToken("nas.lan"))
	}
}

func TestShares(t *testing.T) {
	cases := []struct {
		s    Share
		want string
	}{
		{Share{Source: "nas.lan:/volume1/media", At: "/mnt/media"}, ""},
		{Share{Source: "//nas.lan/media", At: "/mnt/smb", ReadOnly: true, Options: "vers=3.0"}, ""},
		{Share{Source: "nas.lan/media", At: "/mnt/x"}, "source must be like"},
		{Share{Source: "//nas.lan", At: "/mnt/x"}, "source must be like"},
		{Share{Source: `\\nas\media`, At: "/mnt/x"}, "source must be like"},
		{Share{Source: "nas:/a b", At: "/mnt/x"}, "can't hold spaces"},
		{Share{Source: "nas:/a", At: "mnt/x"}, "absolute folder"},
		{Share{Source: "nas:/a", At: "/etc"}, "not over /etc"},
		{Share{Source: "nas:/a", At: "/mnt/x", Options: "credentials=/root/c"}, "no login in options"},
	}
	for _, tc := range cases {
		c := Default()
		c.Shares = []Share{tc.s}
		err := c.Validate()
		if (tc.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%+v: got %v, want %q", tc.s, err, tc.want)
		}
	}
	c := Default()
	c.Shares = []Share{{Source: "a:/x", At: "/mnt/m"}, {Source: "b:/y", At: "/mnt/m/"}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "used by two shares") {
		t.Errorf("two shares at one place: %v", err)
	}
	c = Default()
	c.Machines = map[string]Machine{"nas": {Shares: []Share{{Source: "a:/x", At: "/mnt/m"}}}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "pair it first") {
		t.Errorf("shares on an unpaired machine: %v", err)
	}
	s := Share{Source: "//NAS.lan/Family Photos", At: "/mnt/photos/"}
	if s.Type() != "smb" || s.Server() != "NAS.lan" || s.SecretName() != "share-mnt-photos" || ShareSecretName("Box", s) != "machine-box.share-mnt-photos" {
		t.Errorf("%s %s %s %s", s.Type(), s.Server(), s.SecretName(), ShareSecretName("Box", s))
	}
	if (Share{Source: "nas.lan:/volume1/media"}).Server() != "nas.lan" {
		t.Error("nfs server")
	}
}
