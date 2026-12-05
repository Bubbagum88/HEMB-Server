package ops

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// The Safety checks are the security baseline lines (docs/practices.md §4) that can be read from this machine.
// They only look; they never change a file mode, stop a container or touch the network. The home network is
// trusted, so they are about what goes wrong in homes: secrets readable by others, an auto-updater changing apps
// behind HEMB's back, and a machine that is directly on the internet.

// Replaceable in tests.
var (
	dockerOutput = func(ctx context.Context, args ...string) (string, error) {
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		out, err := exec.CommandContext(c, "docker", args...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	interfaceAddrs = net.InterfaceAddrs
)

func safetyChecks(ctx context.Context, p *engine.Plan, local []*engine.Node, d sysinfo.Docker) []HostCheck {
	var out []HostCheck
	if c, ok := privateFilesCheck(p, local); ok {
		out = append(out, c)
	}
	if d.Reachable {
		if c, ok := autoUpdaterCheck(ctx); ok {
			out = append(out, c)
		}
	}
	if c, ok := publicAddressCheck(); ok {
		out = append(out, c)
	}
	return out
}

// privateFilesCheck (SB-4): the page's key, every secret beside the config and every app's .env must be readable
// by their owner only (0600), since each one is a password or a key.
func privateFilesCheck(p *engine.Plan, local []*engine.Node) (HostCheck, bool) {
	if runtime.GOOS == "windows" { // file modes don't describe who can read a file there
		return HostCheck{}, false
	}
	var files []string
	if cp := p.Cfg.Path(); cp != "" {
		dir := filepath.Dir(cp)
		files = append(files, filepath.Join(dir, "web-key"), filepath.Join(dir, "web-login"), filepath.Join(dir, "web-sessions"))
		if entries, err := os.ReadDir(filepath.Join(dir, "secrets")); err == nil {
			for _, e := range entries {
				if e.Type().IsRegular() {
					files = append(files, filepath.Join(dir, "secrets", e.Name()))
				}
			}
		}
	}
	if p.Cfg.StackDir != "" {
		for _, n := range local {
			files = append(files, filepath.Join(p.Cfg.StackDir, n.Component.ID, ".env"))
		}
	}
	var seen, open []string
	for _, f := range files {
		st, err := os.Stat(f)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		seen = append(seen, f)
		if st.Mode().Perm()&0o077 != 0 {
			open = append(open, f)
		}
	}
	if len(seen) == 0 {
		return HostCheck{}, false
	}
	c := HostCheck{Name: "Safety: secret files are private", OK: len(open) == 0}
	if c.OK {
		c.Detail = fmt.Sprintf("%d secret files, each readable only by its owner", len(seen))
		return c, true
	}
	c.Detail = fmt.Sprintf("%d of %d secret files can be read by other users on this machine: %s", len(open), len(seen), short(open, 3))
	c.Fix = "chmod 600 " + strings.Join(open, " ")
	return c, true
}

// autoUpdaterCheck (SB-11): Watchtower and similar tools pull new images and recreate containers on their own
// schedule, which skips HEMB's snapshot, roll back and route checks. Running one in notify-only mode is fine.
func autoUpdaterCheck(ctx context.Context) (HostCheck, bool) {
	out, err := dockerOutput(ctx, "ps", "--format", "{{.ID}}\t{{.Image}}\t{{.Names}}")
	if err != nil {
		return HostCheck{}, false
	}
	c := HostCheck{Name: "Safety: no automatic updater", OK: true, Detail: "no Watchtower or similar auto-updater is running"}
	var updating, notifying []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 3 || !autoUpdater(f[1]) {
			continue
		}
		cfg, _ := dockerOutput(ctx, "inspect", "--format", "{{json .Config.Env}} {{json .Args}}", f[0])
		if strings.Contains(cfg, "WATCHTOWER_MONITOR_ONLY=true") || strings.Contains(cfg, "--monitor-only") {
			notifying = append(notifying, f[2])
		} else {
			updating = append(updating, f[2])
		}
	}
	switch {
	case len(updating) > 0:
		c.OK = false
		c.Detail = "an automatic updater is running (" + strings.Join(updating, ", ") + "): it updates apps behind HEMB's back, skipping its backups and checks"
		c.Fix = "stop it, or run Watchtower in notify-only mode (WATCHTOWER_MONITOR_ONLY=true); for update notices HEMB can set up Diun"
	case len(notifying) > 0:
		c.Detail = "Watchtower is running in notify-only mode (" + strings.Join(notifying, ", ") + ")"
	}
	return c, true
}

func autoUpdater(image string) bool {
	name := strings.ToLower(image)
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name, _, _ = strings.Cut(name, ":")
	name, _, _ = strings.Cut(name, "@")
	return name == "watchtower" || name == "ouroboros"
}

// publicAddressCheck (SB-1): on a home network the router stands between the apps and the internet. A machine
// with a public IPv4 address on one of its own interfaces (a rented server, or a modem in bridge mode) has
// nothing in front of it, and Docker's published ports skip host firewalls such as ufw. Only reported when found.
func publicAddressCheck() (HostCheck, bool) {
	addrs, err := interfaceAddrs()
	if err != nil {
		return HostCheck{}, false
	}
	var public []string
	for _, a := range addrs {
		pfx, err := netip.ParsePrefix(a.String())
		if err != nil {
			continue
		}
		ip := pfx.Addr()
		if publicIPv4(ip) {
			public = append(public, ip.String())
		}
	}
	if len(public) == 0 {
		return HostCheck{}, false
	}
	sort.Strings(public)
	return HostCheck{
		Name:   "Safety: not directly on the internet",
		Detail: "this machine has a public address (" + strings.Join(public, ", ") + "), so every app port Docker publishes can be reached from the internet",
		Fix:    "put it behind a router or a firewall in front of the machine (Docker's ports skip ufw), and use a VPN such as Tailscale to reach the apps from outside",
	}, true
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10") // carrier-grade NAT and Tailscale addresses: not reachable from the internet

func publicIPv4(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() && !cgnat.Contains(ip)
}

func short(list []string, n int) string {
	if len(list) <= n {
		return strings.Join(list, ", ")
	}
	return strings.Join(list[:n], ", ") + fmt.Sprintf(" and %d more", len(list)-n)
}
