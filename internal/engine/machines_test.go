package engine

import (
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

func TestPlacesAndCrossMachineRoutes(t *testing.T) {
	cat := mustCatalog(t)
	cfg := home(
		config.Instance{ID: "home-assistant", Host: "192.168.20.5"},
		config.Instance{ID: "wyoming-whisper", Host: "192.168.1.20"},
		config.Instance{ID: "wyoming-piper", Install: true},
	)
	cfg.Home = &config.Home{Networks: []string{"192.168.1.0/24", "192.168.20.0/24"}}
	cfg.Machines = map[string]config.Machine{
		"192.168.20.5": {Name: "HA VM", Platform: "haos"},
		"old-box":      {Name: "typo"},
		"nas.lan":      {MediaDir: "/volume1/media", PUID: 1026, PGID: 100},
		"192.168.1.50": {Name: "Proxmox node pve1", Platform: "proxmox", ProxmoxNode: "pve1"},
		"192.168.1.51": {Name: "pve2, added by hand", Platform: "proxmox"},
	}
	p := Build(cfg, cat, sysinfo.Info{})
	pl := p.Places()
	if len(pl) != 3 || !pl[0].Local || pl[1].Host != "192.168.1.20" || pl[2].Machine.Name != "HA VM" {
		t.Fatalf("places = %+v", pl)
	}
	if pl[0].Network != "192.168.1.0/24" || pl[2].Network != "192.168.20.0/24" {
		t.Errorf("networks: %q %q", pl[0].Network, pl[2].Network)
	}
	cross := 0
	for _, r := range p.Routes {
		if r.CrossMachine() {
			cross++
		}
	}
	if cross == 0 {
		t.Error("Home Assistant's routes to speech on other machines should be between machines")
	}
	all := strings.Join(p.Warnings, "\n")
	for _, want := range []string{
		"machines.old-box: no component runs there",
		"reaches Whisper on another network (192.168.1.0/24)",
		"reaches Piper on another network",
		"belongs to 1026:100, but the apps on this machine run as 1000:1000",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("no warning %q in:\n%s", want, all)
		}
	}
	for _, not := range []string{"machines.192.168.20.5", "machines.nas.lan:", "machines.192.168.1.50", "machines.192.168.1.51"} {
		if strings.Contains(all, not) {
			t.Errorf("unexpected warning about %s:\n%s", not, all)
		}
	}
}

func TestOneMachineNoMachineWarnings(t *testing.T) {
	p := Build(home(config.Instance{ID: "wyoming-piper", Install: true}, config.Instance{ID: "wyoming-whisper", Install: true}), mustCatalog(t), sysinfo.Info{})
	for _, r := range p.Routes {
		if r.CrossMachine() {
			t.Errorf("%s is on one machine", r.Name())
		}
	}
	if pl := p.Places(); len(pl) != 1 || len(pl[0].Nodes) != 2 {
		t.Errorf("places = %+v", pl)
	}
}

func TestFitOnAPairedMachine(t *testing.T) {
	cfg := home(config.Instance{ID: "immich", Host: "nas.lan", Install: true}, config.Instance{ID: "jellyfin", Install: true})
	cfg.Machines = map[string]config.Machine{"nas.lan": {Name: "NAS", RAMMB: 2048, Cores: 1, Arch: "amd64",
		Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:ab"}}}
	p := Build(cfg, mustCatalog(t), sysinfo.Info{Arch: "amd64", RAMMB: 64000, Cores: 16})
	all := strings.Join(p.Warnings, "\n")
	for _, want := range []string{"Immich's makers ask for a machine with at least", "NAS (nas.lan) has 2 GB", "the components installed on NAS (nas.lan)"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in:\n%s", want, all)
		}
	}
	if strings.Contains(all, "Jellyfin") {
		t.Errorf("Jellyfin is on this big machine:\n%s", all)
	}
	if strings.Contains(all, "x86-64-v2") || strings.Contains(all, "swap") {
		t.Errorf("unknown processor flags and swap on the NAS shouldn't warn:\n%s", all)
	}
}

func TestPhraseWithoutName(t *testing.T) {
	if got := phrase("hemb-media (192.168.1.239)", "this machine has", "it has"); got != "it has" {
		t.Errorf("phrase = %q", got)
	}
	if got := phrase("hemb-media", "here", "on %s"); got != "on hemb-media" {
		t.Errorf("phrase = %q", got)
	}
	if got := phrase(thisMachine, "here", "on %s"); got != "here" {
		t.Errorf("phrase = %q", got)
	}
}
