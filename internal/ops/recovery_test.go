package ops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/probe"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// fakeMachine is a recoveryHost over a fixture folder, with systemctl and virsh answering from maps.
type fakeMachine struct {
	units  map[string]string // unit -> is-enabled answer; missing = not-found
	show   string            // systemctl show docker.service
	vms    map[string]string // name -> dominfo
	noVirt bool
}

func (f fakeMachine) host(t *testing.T, files map[string]string) recoveryHost {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return recoveryHost{
		root: root,
		systemctl: func(_ context.Context, args ...string) (string, error) {
			switch args[0] {
			case "is-enabled":
				if s, ok := f.units[args[1]]; ok {
					if s != "enabled" {
						return s, errors.New("exit status 1")
					}
					return s, nil
				}
				return "Failed to get unit file state for " + args[1] + ": No such file or directory", errors.New("exit status 1")
			case "show":
				return f.show, nil
			}
			return "", errors.New("unexpected")
		},
		virsh: func(_ context.Context, args ...string) (string, error) {
			if args[0] == "list" {
				var names []string
				for n := range f.vms {
					names = append(names, n)
				}
				return strings.Join(names, "\n"), nil
			}
			return f.vms[args[1]], nil
		},
		lookPath: func(name string) (string, error) {
			if name == "virsh" && f.noVirt {
				return "", errors.New("not found")
			}
			return "/usr/bin/" + name, nil
		},
	}
}

func withHost(h recoveryHost) func() {
	old := recHost
	recHost = h
	return func() { recHost = old }
}

func findCheck(t *testing.T, checks []RecoveryCheck, name string) RecoveryCheck {
	t.Helper()
	for _, c := range checks {
		if strings.Contains(c.Name, name) {
			return c
		}
	}
	t.Fatalf("no %q check in %+v", name, checks)
	return RecoveryCheck{}
}

func awexaPlan(t *testing.T, cfg config.Config) *engine.Plan {
	t.Helper()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	return engine.Build(cfg, cat, sysinfo.Info{Probed: true, Graphics: sysinfo.Graphics{RenderGID: -1}})
}

const haosInfo = "Id:             1\nName:           haos\nState:          running\nAutostart:      enable\n"

// The live Awexa laptop: everything is set to come back, except that it has no battery.
func TestRecoveryAwexaLaptop(t *testing.T) {
	cfg := config.Default()
	cfg.ServerIP = "192.168.1.20"
	cfg.Components = []config.Instance{{ID: "echo-stt", Host: "192.168.1.20"}}
	m := fakeMachine{units: map[string]string{"echo-stt-bridge.service": "enabled", "libvirtd.service": "enabled", "virtqemud.service": "disabled"},
		vms: map[string]string{"haos": haosInfo}}
	h := m.host(t, map[string]string{
		"sys/class/power_supply/AC/type": "Mains\n",
		"sys/class/dmi/id/chassis_type":  "10\n",
	})
	got := recoveryChecks(context.Background(), h, awexaPlan(t, cfg), nil)

	if c := findCheck(t, got, "Echo speech bridge starts at boot"); c.Status != "ok" {
		t.Errorf("bridge: %+v", c)
	}
	if c := findCheck(t, got, "Virtual machines start at boot"); c.Status != "ok" || !strings.Contains(c.Detail, "haos") {
		t.Errorf("VMs: %+v", c)
	}
	if c := findCheck(t, got, "HEMB's page"); c.Status != "warn" || c.Fix != "sudo hemb service install" {
		t.Errorf("HEMB unit: %+v", c)
	}
	c := findCheck(t, got, "Battery or UPS")
	if c.Status != "bad" || !strings.Contains(c.Detail, "power button") || c.Fix == "" {
		t.Errorf("power: %+v", c)
	}
	for _, c := range got {
		if strings.Contains(c.Name, "Docker starts") {
			t.Errorf("nothing is installed here, so Docker isn't needed: %+v", c)
		}
		if strings.Contains(c.Name, "low battery") {
			t.Errorf("no battery, so no clean-shutdown advice: %+v", c)
		}
	}
}

func TestRecoveryUnitsAndVMsOff(t *testing.T) {
	cfg := config.Default()
	cfg.Components = []config.Instance{{ID: "echo-stt"}, {ID: "jellyfin", Install: true}}
	m := fakeMachine{units: map[string]string{"echo-stt-bridge.service": "disabled", "docker.service": "indirect", "hemb.service": "enabled"},
		vms: map[string]string{"haos": strings.Replace(haosInfo, "enable", "disable", 1)}}
	got := recoveryChecks(context.Background(), m.host(t, nil), awexaPlan(t, cfg), nil)

	if c := findCheck(t, got, "Echo speech bridge"); c.Status != "bad" || c.Fix != "sudo systemctl enable --now echo-stt-bridge.service" {
		t.Errorf("bridge: %+v", c)
	}
	if c := findCheck(t, got, "Docker starts at boot"); c.Status != "bad" || !strings.Contains(c.Detail, "indirect") {
		t.Errorf("a socket-started Docker doesn't start the apps at boot: %+v", c)
	}
	if c := findCheck(t, got, "HEMB's page"); c.Status != "ok" {
		t.Errorf("HEMB unit: %+v", c)
	}
	if c := findCheck(t, got, "Virtual machines"); c.Status != "bad" || c.Fix != "sudo virsh autostart haos" {
		t.Errorf("VMs: %+v", c)
	}
	// No power_supply at all and no chassis type: a desktop, which comes back only if its BIOS says so.
	if c := findCheck(t, got, "Battery or UPS"); c.Status != "warn" || !strings.Contains(c.Fix, "Restore on AC power loss") {
		t.Errorf("power: %+v", c)
	}
}

func TestRecoveryBatteryAndUPS(t *testing.T) {
	m := fakeMachine{units: map[string]string{"libvirtd.service": "enabled"}, vms: map[string]string{"haos": haosInfo}}
	bat := map[string]string{"sys/class/power_supply/BAT0/type": "Battery", "sys/class/power_supply/BAT0/present": "1",
		"sys/class/power_supply/AC/type": "Mains", "etc/UPower/UPower.conf": "[UPower]\nUsePercentageForPolicy=true\n"}
	h := m.host(t, bat)
	if c := powerCheck(context.Background(), h, true); c.Status != "warn" || !strings.Contains(c.Detail, "HybridSleep") {
		t.Errorf("UPower's default isn't a clean shutdown: %+v", c)
	}
	// With a battery, the VM should be shut down cleanly before it runs out.
	g := findCheck(t, vmChecks(context.Background(), h, true, true), "shut down cleanly")
	if g.Status != "warn" || !strings.Contains(g.Fix, "ON_SHUTDOWN=shutdown") {
		t.Errorf("libvirt-guests: %+v", g)
	}

	bat["etc/UPower/UPower.conf"] = "[UPower]\nCriticalPowerAction=PowerOff\n"
	if c := powerCheck(context.Background(), m.host(t, bat), true); c.Status != "ok" {
		t.Errorf("battery and PowerOff: %+v", c)
	}
	// A wireless mouse's battery is not this machine's.
	mouse := map[string]string{"sys/class/power_supply/hidpp_battery_0/type": "Battery", "sys/class/power_supply/hidpp_battery_0/scope": "Device"}
	if c := powerCheck(context.Background(), m.host(t, mouse), true); c.Status != "warn" || strings.Contains(c.Detail, "working battery") {
		t.Errorf("mouse battery: %+v", c)
	}
	// A battery slot with nothing in it.
	empty := map[string]string{"sys/class/power_supply/BAT0/type": "Battery", "sys/class/power_supply/BAT0/present": "0", "sys/class/power_supply/AC/type": "Mains"}
	if c := powerCheck(context.Background(), m.host(t, empty), true); c.Status != "bad" {
		t.Errorf("empty battery slot: %+v", c)
	}
	m.units["nut-monitor.service"] = "enabled"
	if c := powerCheck(context.Background(), m.host(t, nil), true); c.Status != "ok" || !strings.Contains(c.Detail, "nut-monitor") {
		t.Errorf("NUT: %+v", c)
	}
}

func TestRecoveryRestartPolicy(t *testing.T) {
	cfg := config.Default()
	cfg.Components = []config.Instance{{ID: "jellyfin", Install: true}, {ID: "immich", Install: true}}
	p := awexaPlan(t, cfg)
	svc := func(name, state, policy string) stacks.Service {
		return stacks.Service{Name: name, State: state, Docker: stacks.DockerState{RestartPolicy: policy}}
	}
	projects := []stacks.Project{
		{Name: "hemb-jellyfin", HEMB: true, Services: []stacks.Service{svc("jellyfin", "running", "unless-stopped")}},
		{Name: "hemb-immich", HEMB: true, Services: []stacks.Service{svc("server", "running", "on-failure"), svc("init", "exited", "no")}},
		{Name: "someone-else", Services: []stacks.Service{svc("x", "running", "no")}},
	}
	c, ok := restartPolicyCheck(p, projects)
	if !ok || c.Status != "bad" || !strings.Contains(c.Detail, "Immich (server): restart on-failure") || strings.Contains(c.Detail, "init") || strings.Contains(c.Detail, "someone") {
		t.Errorf("got %+v", c)
	}
	projects[1].Services[0].Docker.RestartPolicy = "always"
	if c, _ := restartPolicyCheck(p, projects); c.Status != "ok" || !strings.Contains(c.Detail, "2 running") {
		t.Errorf("got %+v", c)
	}
	if _, ok := restartPolicyCheck(p, nil); ok {
		t.Error("Docker didn't answer: nothing to say")
	}
}

func TestRecoveryMounts(t *testing.T) {
	cfg := config.Default()
	cfg.MediaDir = "/mnt/media/library"
	cfg.Components = []config.Instance{{ID: "jellyfin", Install: true}}
	p := awexaPlan(t, cfg)
	fstab := "# comment\nUUID=abc / ext4 defaults 0 1\nnas:/media /mnt/media nfs defaults 0 0\nUUID=swap none swap sw 0 0\n//nas/other /mnt/other cifs nofail 0 0\n"
	run := func(m fakeMachine, mounts string) RecoveryCheck {
		t.Helper()
		got := mountChecks(context.Background(), m.host(t, map[string]string{"etc/fstab": fstab, "proc/self/mounts": mounts}), p, true)
		if len(got) != 1 {
			t.Fatalf("only /mnt/media holds an app folder: %+v", got)
		}
		return got[0]
	}
	mountedNow := "nas:/media /mnt/media nfs4 rw 0 0\n"
	if c := run(fakeMachine{show: "After=network-online.target\nRequiresMountsFor="}, mountedNow); c.Status != "warn" || !strings.Contains(c.Fix, "RequiresMountsFor=/mnt/media") {
		t.Errorf("Docker doesn't wait for the share: %+v", c)
	}
	if c := run(fakeMachine{show: "After=network-online.target remote-fs.target"}, mountedNow); c.Status != "ok" {
		t.Errorf("ordered after remote-fs.target: %+v", c)
	}
	if c := run(fakeMachine{show: "RequiresMountsFor=/mnt/media/library"}, mountedNow); c.Status != "ok" {
		t.Errorf("RequiresMountsFor: %+v", c)
	}
	if c := run(fakeMachine{show: "RequiresMountsFor=/mnt/media"}, ""); c.Status != "bad" || !strings.Contains(c.Detail, "media_dir") {
		t.Errorf("not mounted: %+v", c)
	}
}

func TestMountUnitAndUnescape(t *testing.T) {
	for in, want := range map[string]string{"/mnt/media": "mnt-media.mount", "/mnt/my-share/": `mnt-my\x2dshare.mount`, "/": "-.mount", "/srv/a b": `srv-a\x20b.mount`} {
		if got := mountUnit(in); got != want {
			t.Errorf("mountUnit(%q) = %q, want %q", in, got, want)
		}
	}
	if got := unescapeMount(`/mnt/a\040b`); got != "/mnt/a b" {
		t.Errorf("got %q", got)
	}
	if got := unescapeMount(`/mnt/end\04`); got != `/mnt/end\04` {
		t.Errorf("a short escape is left alone: %q", got)
	}
}

func TestMachinesDown(t *testing.T) {
	cfg := config.Default()
	cfg.Machines = map[string]config.Machine{"192.168.1.20": {Name: "Awexa laptop", PowerOn: "press its power button"}}
	nodes := []NodeStatus{
		{ID: "echo-stt", Name: "Echo speech bridge", Host: "192.168.1.20", Checked: true},
		{ID: "home-assistant", Name: "Home Assistant", Host: "192.168.1.20", Checked: true},
		{ID: "jellyfin", Name: "Jellyfin", Host: "192.168.1.30", Checked: true},
		{ID: "plex", Name: "Plex", Host: "192.168.1.30", Checked: true, Result: probe.Result{OK: true}},
		{ID: "sonarr", Name: "Sonarr", Local: true, Checked: true},
	}
	got := machinesDown(cfg, nodes)
	if len(got) != 1 || got[0].Name != "Awexa laptop" || got[0].Fix != "press its power button" || len(got[0].Apps) != 2 {
		t.Fatalf("got %+v", got)
	}
	rep := Report{Nodes: nodes, Recovery: &Recovery{Down: got}}
	if nb := strings.Join(NotBack(rep), "; "); nb != "the machine Awexa laptop (192.168.1.20); Jellyfin; Sonarr" {
		t.Errorf("NotBack: %s", nb)
	}
	delete(cfg.Machines, "192.168.1.20")
	if got := machinesDown(cfg, nodes); !strings.Contains(got[0].Fix, "switched on") {
		t.Errorf("no note: %+v", got)
	}
	// its agent answered about its containers (all crashing): the machine is on, its apps are the problem
	nodes[0].Docker = &DockerHealth{Detail: "keeps crashing"}
	if got := machinesDown(cfg, nodes); len(got) != 0 {
		t.Errorf("a machine whose agent answers isn't off: %+v", got)
	}
}

func TestNoteBoot(t *testing.T) {
	dir := t.TempDir()
	h := fakeMachine{}.host(t, map[string]string{"proc/sys/kernel/random/boot_id": "aaa\n"})
	defer withHost(h)()
	cfg := config.Default().WithPath(filepath.Join(dir, "hemb.json"))

	if _, restarted, pending := NoteBoot(cfg); restarted || pending {
		t.Fatal("the first run has nothing to compare with")
	}
	if _, restarted, pending := NoteBoot(cfg); restarted || pending {
		t.Fatal("same boot")
	}
	if err := os.WriteFile(filepath.Join(h.root, "proc/sys/kernel/random/boot_id"), []byte("bbb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, restarted, pending := NoteBoot(cfg)
	if !restarted || !pending {
		t.Fatal("a new boot is a restart, with a summary to write")
	}
	if _, restarted, pending := NoteBoot(cfg); restarted || !pending {
		t.Fatal("a restart is announced once; the summary waits until it's written")
	}
	MarkReported(cfg, rec)
	if _, _, pending := NoteBoot(cfg); pending {
		t.Fatal("reported")
	}
}

func TestRecoverySettling(t *testing.T) {
	h := fakeMachine{noVirt: true}.host(t, map[string]string{"proc/uptime": "125.40 300.00\n"})
	defer withHost(h)()
	cfg := config.Default()
	p := engine.Build(cfg, nil, sysinfo.Info{}) // not a real machine: no local checks
	r := recovery(context.Background(), p, nil, nil)
	if r == nil || !r.Settling || r.UpSec != 125 || len(r.Checks) != 0 {
		t.Fatalf("got %+v", r)
	}
}

func TestMachineDownSuggestsFindingAPairedOne(t *testing.T) {
	cfg := config.Default()
	cfg.Machines = map[string]config.Machine{
		"192.168.1.30": {Name: "NAS", Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:aa"}},
		"192.168.1.40": {Name: "TV box"},
	}
	nodes := []NodeStatus{
		{ID: "immich", Name: "Immich", Host: "192.168.1.30", Checked: true},
		{ID: "kodi", Name: "Kodi", Host: "192.168.1.40", Checked: true},
	}
	got := machinesDown(cfg, nodes)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	if !strings.Contains(got[0].Fix, "hemb machine find 192.168.1.30") {
		t.Errorf("a paired machine can be looked for by its agent: %q", got[0].Fix)
	}
	if strings.Contains(got[1].Fix, "machine find") {
		t.Errorf("an unpaired one can't: %q", got[1].Fix)
	}
}
