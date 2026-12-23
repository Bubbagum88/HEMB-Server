package ops

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/paths"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
)

// Power-cut recovery (docs/power-cut-recovery.md, ROADMAP S3). Two questions:
//
//   - Will everything come back by itself? Read from this machine: Docker and HEMB start at boot, every app's
//     containers have a restart policy that survives a reboot, programs run as system services are enabled, VMs
//     autostart, the shares apps use are mounted and Docker waits for them, and the machine has a battery or a UPS.
//   - Did everything come back? After a restart, which apps still don't answer, and which other machines answer
//     nothing at all (switched off: a laptop without a battery waits for its power button).
//
// Like every check these only look. They never enable a unit, edit fstab or start a VM.

// RecoveryCheck is one thing that decides whether this machine comes back after a power cut.
type RecoveryCheck struct {
	Name string `json:"name"`
	// Status: "ok"; "warn" (it will probably come back, but something could go wrong); "bad" (it won't come
	// back by itself).
	Status string `json:"status"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

// MachineDown is another machine none of whose apps answer: most likely off.
type MachineDown struct {
	Host string   `json:"host"`
	Name string   `json:"name,omitempty"` // from the config's machines notes
	Apps []string `json:"apps"`
	Fix  string   `json:"fix"`
}

// Recovery is the report's power-cut section.
type Recovery struct {
	// UpSec is how long this machine has been running (0: unknown).
	UpSec int64 `json:"up_sec,omitempty"`
	// Settling: it started less than SettleTime ago, so an app that doesn't answer yet may still be starting.
	Settling bool            `json:"settling,omitempty"`
	Checks   []RecoveryCheck `json:"checks,omitempty"`
	Down     []MachineDown   `json:"down,omitempty"`
}

// Bad counts the things that won't come back by themselves.
func (r *Recovery) Bad() int {
	if r == nil {
		return 0
	}
	n := 0
	for _, c := range r.Checks {
		if c.Status == "bad" {
			n++
		}
	}
	return n
}

// SettleTime is how long after a start apps get before "not answering" means "didn't come back". Home Assistant
// OS checks its disk after a hard power cut and can take several minutes; a NAS takes about as long.
const SettleTime = 10 * time.Minute

// HEMBUnit is the systemd unit that runs the dashboard (hemb serve) at boot.
const HEMBUnit = "hemb.service"

// recoveryHost is how the checks read this machine. Tests point root at a fixture folder and replace the commands.
type recoveryHost struct {
	root      string // "/" on a real machine: /proc, /sys and /etc are read under it
	systemctl func(ctx context.Context, args ...string) (string, error)
	virsh     func(ctx context.Context, args ...string) (string, error)
	lookPath  func(string) (string, error)
}

func command(name string, pre ...string) func(context.Context, ...string) (string, error) {
	return func(ctx context.Context, args ...string) (string, error) {
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		out, err := exec.CommandContext(c, name, append(append([]string{}, pre...), args...)...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
}

var recHost = recoveryHost{
	root:      "/",
	systemctl: command("systemctl"),
	virsh:     command("virsh", "-c", "qemu:///system"),
	lookPath:  exec.LookPath,
}

func (h recoveryHost) path(p string) string { return filepath.Join(h.root, p) }

func (h recoveryHost) read(p string) string {
	b, _ := os.ReadFile(h.path(p))
	return strings.TrimSpace(string(b))
}

// recovery builds the power-cut section once the apps have been checked. projects is Docker's list (nil when
// Docker didn't answer).
func recovery(ctx context.Context, p *engine.Plan, nodes []NodeStatus, projects []stacks.Project) *Recovery {
	r := &Recovery{UpSec: upSec(recHost)}
	r.Settling = r.UpSec > 0 && time.Duration(r.UpSec)*time.Second < SettleTime
	r.Down = machinesDown(p.Cfg, nodes)
	if p.Sys.Probed && runtime.GOOS == "linux" {
		r.Checks = recoveryChecks(ctx, recHost, p, projects)
	}
	if len(r.Checks) == 0 && len(r.Down) == 0 && r.UpSec == 0 {
		return nil
	}
	return r
}

func upSec(h recoveryHost) int64 {
	f := strings.Fields(h.read("proc/uptime"))
	if len(f) == 0 {
		return 0
	}
	s, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return 0
	}
	return int64(s)
}

func recoveryChecks(ctx context.Context, h recoveryHost, p *engine.Plan, projects []stacks.Project) []RecoveryCheck {
	var out []RecoveryCheck
	installsHere := false
	for _, n := range p.Nodes {
		installsHere = installsHere || n.Instance.InstallsHere()
	}
	_, err := h.lookPath("systemctl")
	systemd := err == nil
	if systemd {
		if installsHere {
			out = append(out, unitCheck(ctx, h, "Docker starts at boot", "docker.service", "bad",
				"Docker starts the apps, so without it nothing comes back after a power cut",
				"sudo systemctl enable docker"))
		}
		out = append(out, unitCheck(ctx, h, "HEMB's page starts at boot", HEMBUnit, "warn",
			"without it there's no dashboard and no timed checks after a power cut until someone starts hemb serve",
			"sudo hemb service install"))
		out = append(out, bootUnitChecks(ctx, h, p)...)
	}
	if c, ok := restartPolicyCheck(p, projects); ok {
		out = append(out, c)
	}
	out = append(out, vmChecks(ctx, h, systemd, hasBackupPower(ctx, h, systemd))...)
	out = append(out, mountChecks(ctx, h, p, systemd)...)
	out = append(out, powerCheck(ctx, h, systemd))
	return out
}

// unitState is systemctl is-enabled's answer: enabled, disabled, static, masked, not-found...
func unitState(ctx context.Context, h recoveryHost, unit string) string {
	out, _ := h.systemctl(ctx, "is-enabled", unit) // a non-zero exit is how it says "disabled"
	lines := strings.Split(strings.TrimSpace(out), "\n")
	state := strings.TrimSpace(lines[len(lines)-1])
	if state == "" || strings.Contains(out, "No such file") || strings.Contains(out, "not found") {
		return "not-found"
	}
	return state
}

// startsAtBoot: an enabled unit, or one that something enabled pulls in (static, generated by fstab, an alias).
// "indirect" is a unit only a socket or timer starts: Docker started that way doesn't start the apps at boot.
func startsAtBoot(state string) bool {
	switch state {
	case "enabled", "alias", "static", "generated":
		return true
	}
	return false
}

func unitCheck(ctx context.Context, h recoveryHost, name, unit, failStatus, why, fix string) RecoveryCheck {
	c := RecoveryCheck{Name: name}
	switch state := unitState(ctx, h, unit); {
	case startsAtBoot(state):
		c.Status, c.Detail = "ok", unit+" is "+state
	case state == "not-found":
		c.Status, c.Detail, c.Fix = failStatus, unit+" isn't set up on this machine: "+why, fix
	default:
		c.Status, c.Detail, c.Fix = failStatus, unit+" is "+state+": "+why, fix
	}
	return c
}

// bootUnitChecks: programs on this machine that run as a system service (the catalog's boot_units).
func bootUnitChecks(ctx context.Context, h recoveryHost, p *engine.Plan) []RecoveryCheck {
	var out []RecoveryCheck
	for _, n := range p.Nodes {
		if len(n.Component.BootUnits) == 0 || !onThisMachine(p.Cfg, n.Instance) {
			continue
		}
		for _, u := range n.Component.BootUnits {
			if !strings.Contains(u, ".") {
				u += ".service"
			}
			out = append(out, unitCheck(ctx, h, n.Component.Name+" starts at boot", u, "bad",
				"it won't come back after a power cut until someone starts it", "sudo systemctl enable --now "+u))
		}
	}
	return out
}

// onThisMachine: the instance runs here, by name or by address (an adopted program is written down by address).
func onThisMachine(cfg config.Config, in config.Instance) bool {
	if in.Local() {
		return true
	}
	host := in.Host
	if u := in.ParsedURL(); u != nil {
		host = u.Hostname()
	}
	name, _ := os.Hostname()
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1", strings.ToLower(cfg.ServerIP), strings.ToLower(name), strings.ToLower(name) + ".local":
		return host != ""
	}
	return false
}

// restartPolicyCheck: Docker starts a container again when it starts only if its restart policy is always or
// unless-stopped. on-failure and no leave it stopped after a power cut. One-off jobs (exited on purpose) are
// left out, like the Docker health check does.
func restartPolicyCheck(p *engine.Plan, projects []stacks.Project) (RecoveryCheck, bool) {
	if projects == nil {
		return RecoveryCheck{}, false
	}
	mine := map[string]string{} // Compose project -> app name
	for _, n := range p.Nodes {
		switch {
		case n.Instance.InstallsHere():
			mine["hemb-"+n.Component.ID] = n.Component.Name
		case n.Instance.Stack != "":
			mine[n.Instance.Stack] = n.Component.Name
		}
	}
	var stay []string
	seen := 0
	for _, pr := range projects {
		app, ok := mine[pr.Name]
		if !ok {
			continue
		}
		for _, s := range pr.Services {
			if s.State != "running" && s.State != "restarting" {
				continue
			}
			seen++
			if pol := s.Docker.RestartPolicy; pol != "always" && pol != "unless-stopped" {
				if pol == "" {
					pol = "no"
				}
				label := app
				if len(pr.Services) > 1 {
					label += " (" + s.Name + ")"
				}
				stay = append(stay, label+": restart "+pol)
			}
		}
	}
	if seen == 0 {
		return RecoveryCheck{}, false
	}
	c := RecoveryCheck{Name: "Apps restart with Docker", Status: "ok", Detail: fmt.Sprintf("%d running containers, each with restart: always or unless-stopped", seen)}
	if len(stay) > 0 {
		c.Status = "bad"
		c.Detail = "these stay stopped after a power cut: " + short(stay, 4)
		c.Fix = "give them restart: unless-stopped (HEMB's own apps get it from sudo hemb apply; for another stack, in its compose file)"
	}
	return c, true
}

// vmChecks: virtual machines (Home Assistant OS in libvirt) that run now must autostart, and libvirt itself must
// start at boot. With a battery or UPS, libvirt-guests should shut them down cleanly first.
func vmChecks(ctx context.Context, h recoveryHost, systemd, backupPower bool) []RecoveryCheck {
	if _, err := h.lookPath("virsh"); err != nil {
		return nil
	}
	list, err := h.virsh(ctx, "list", "--all", "--name")
	if err != nil {
		return []RecoveryCheck{{Name: "Virtual machines start at boot", Status: "warn",
			Detail: "couldn't list them: " + outLine(list, err), Fix: "run sudo hemb check"}}
	}
	var running, noAuto, auto []string
	for _, name := range strings.Fields(list) {
		info, err := h.virsh(ctx, "dominfo", name)
		if err != nil {
			continue
		}
		state, autostart := field(info, "State"), field(info, "Autostart")
		if autostart == "enable" {
			auto = append(auto, name)
		}
		if state == "running" {
			running = append(running, name)
			if autostart != "enable" {
				noAuto = append(noAuto, name)
			}
		}
	}
	if len(running) == 0 && len(auto) == 0 {
		return nil
	}
	var out []RecoveryCheck
	c := RecoveryCheck{Name: "Virtual machines start at boot", Status: "ok"}
	if len(noAuto) > 0 {
		c.Status = "bad"
		c.Detail = "running but not set to autostart: " + strings.Join(noAuto, ", ")
		c.Fix = "sudo virsh autostart " + noAuto[0]
	} else {
		c.Detail = "autostart on: " + strings.Join(auto, ", ")
		if systemd && !startsAtBoot(unitState(ctx, h, "libvirtd.service")) && !startsAtBoot(unitState(ctx, h, "virtqemud.service")) {
			c.Status = "bad"
			c.Detail += ", but neither libvirtd nor virtqemud starts at boot, so nothing starts them"
			c.Fix = "sudo systemctl enable libvirtd"
		}
	}
	out = append(out, c)
	if systemd && backupPower {
		g := RecoveryCheck{Name: "Virtual machines shut down cleanly on low battery", Status: "ok", Detail: "libvirt-guests is enabled"}
		if !startsAtBoot(unitState(ctx, h, "libvirt-guests.service")) {
			g.Status = "warn"
			g.Detail = "libvirt-guests isn't enabled, so when the battery runs out the VMs are cut off mid-write"
			g.Fix = "set ON_SHUTDOWN=shutdown in libvirt-guests' settings (/etc/default/libvirt-guests or /etc/conf.d/libvirt-guests), then sudo systemctl enable libvirt-guests"
		}
		out = append(out, g)
	}
	return out
}

func field(info, key string) string {
	for _, line := range strings.Split(info, "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func outLine(out string, err error) string {
	if out != "" {
		l, _, _ := strings.Cut(out, "\n")
		return l
	}
	return err.Error()
}

// power is what keeps this machine running, read from /sys/class/power_supply.
type power struct {
	battery, mains, ups bool
}

func readPower(h recoveryHost) power {
	var pw power
	dir := "sys/class/power_supply"
	entries, _ := os.ReadDir(h.path(dir))
	for _, e := range entries {
		base := filepath.Join(dir, e.Name())
		switch h.read(filepath.Join(base, "type")) {
		case "Battery":
			if h.read(filepath.Join(base, "scope")) == "Device" { // a mouse or a phone's battery, not this machine's
				continue
			}
			if present := h.read(filepath.Join(base, "present")); present != "0" {
				pw.battery = true
			}
		case "Mains":
			pw.mains = true
		case "UPS":
			pw.ups = true
		}
	}
	return pw
}

// upsSoftware: NUT or apcupsd watching a UPS, which shuts the machine down before the battery runs out.
func upsSoftware(ctx context.Context, h recoveryHost, systemd bool) string {
	if systemd {
		for _, u := range []string{"nut-monitor.service", "nut-client.service", "apcupsd.service"} {
			if unitState(ctx, h, u) == "enabled" {
				return strings.TrimSuffix(u, ".service")
			}
		}
	}
	return ""
}

func hasBackupPower(ctx context.Context, h recoveryHost, systemd bool) bool {
	pw := readPower(h)
	return pw.battery || pw.ups || upsSoftware(ctx, h, systemd) != ""
}

// laptop reads the firmware's chassis type (SMBIOS: 8 portable, 9 laptop, 10 notebook, 14 sub-notebook,
// 31 convertible, 32 detachable).
func laptop(h recoveryHost) bool {
	switch h.read("sys/class/dmi/id/chassis_type") {
	case "8", "9", "10", "14", "31", "32":
		return true
	}
	return false
}

func powerCheck(ctx context.Context, h recoveryHost, systemd bool) RecoveryCheck {
	pw := readPower(h)
	c := RecoveryCheck{Name: "Battery or UPS"}
	switch sw := upsSoftware(ctx, h, systemd); {
	case pw.battery:
		c.Status, c.Detail = "ok", "it has a working battery, so it rides through short power cuts"
		if action := upowerCritical(h); action != "" && action != "PowerOff" {
			c.Status = "warn"
			c.Detail += ", but at critical battery it tries " + action + " instead of shutting down"
			c.Fix = "set CriticalPowerAction=PowerOff in /etc/UPower/UPower.conf, so it shuts down cleanly and starts again when power is back"
		}
	case sw != "":
		c.Status, c.Detail = "ok", sw+" watches a UPS and shuts the machine down before its battery runs out"
	case pw.ups:
		c.Status, c.Detail = "warn", "a UPS is connected, but nothing shuts the machine down before its battery runs out"
		c.Fix = "install NUT (the nut package) and set it to shut down at low battery"
	case pw.mains || laptop(h):
		c.Status = "bad"
		c.Detail = "a laptop with no working battery: a power cut turns it off like a pulled plug, and it stays off until someone presses its power button"
		c.Fix = "put in a working battery (it then rides through short cuts), or plug it and the router into a small UPS; if its setup screen (BIOS) has \"power on when AC returns\", turn that on"
	default:
		c.Status = "warn"
		c.Detail = "no battery or UPS: after a power cut it starts again only if its setup screen (BIOS) says to"
		c.Fix = "set \"Restore on AC power loss\" (or \"AC back\") to Power On in the BIOS; a small UPS with NUT also rides through short cuts"
	}
	return c
}

func upowerCritical(h recoveryHost) string {
	f, err := os.Open(h.path("etc/UPower/UPower.conf"))
	if err != nil {
		return ""
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == "CriticalPowerAction" {
			return strings.TrimSpace(v)
		}
	}
	return "HybridSleep" // UPower's default when the file doesn't say
}

// fstabEntry is one line of /etc/fstab.
type fstabEntry struct {
	dev, dir, typ string
	opts          map[string]bool
}

func readFstab(h recoveryHost) []fstabEntry {
	f, err := os.Open(h.path("etc/fstab"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []fstabEntry
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fl := strings.Fields(line)
		if len(fl) < 3 || fl[2] == "swap" || !strings.HasPrefix(fl[1], "/") {
			continue
		}
		e := fstabEntry{dev: fl[0], dir: unescapeMount(fl[1]), typ: fl[2], opts: map[string]bool{}}
		if len(fl) > 3 {
			for _, o := range strings.Split(fl[3], ",") {
				e.opts[o] = true
			}
		}
		out = append(out, e)
	}
	return out
}

// unescapeMount undoes fstab's and /proc/mounts' octal escapes (\040 is a space).
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func mounted(h recoveryHost) map[string]bool {
	out := map[string]bool{}
	f, err := os.Open(h.path("proc/self/mounts"))
	if err != nil {
		return out
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if fl := strings.Fields(s.Text()); len(fl) > 1 {
			out[unescapeMount(fl[1])] = true
		}
	}
	return out
}

var networkFS = map[string]bool{"nfs": true, "nfs4": true, "cifs": true, "smb3": true, "smbfs": true, "sshfs": true,
	"fuse.sshfs": true, "glusterfs": true, "ceph": true, "fuse.rclone": true, "davfs": true}

// hembFolders are the folders the apps on this machine use: the config's folders and every folder an app's
// answers point to (a backup disk, a library). name -> path.
func hembFolders(p *engine.Plan) map[string]string {
	out := map[string]string{}
	add := func(name, path string) {
		if strings.HasPrefix(path, "/") && !strings.ContainsAny(path, " \t\n{}") {
			if _, ok := out[path]; !ok {
				out[path] = name
			}
		}
	}
	cfg := p.Cfg
	add("data_dir", cfg.DataDir)
	add("media_dir", cfg.MediaDir)
	add("downloads_dir", cfg.DownloadsDir)
	add("stack_dir", cfg.StackDir)
	for _, n := range p.Nodes {
		if !n.Instance.InstallsHere() {
			continue
		}
		for _, o := range n.Component.Options {
			if o.Type == "secret" {
				continue
			}
			add(n.Component.Name, engine.OptionValue(n, o.Name))
		}
	}
	return out
}

func under(path, dir string) bool {
	dir = strings.TrimSuffix(dir, "/")
	return path == dir || strings.HasPrefix(path, dir+"/")
}

// mountChecks: every fstab mount that holds a folder the apps use must be mounted now, and when it can come up
// late (a network share, or a disk marked nofail) Docker must wait for it. Otherwise Jellyfin starts against an
// empty folder and Sonarr thinks the library was deleted.
func mountChecks(ctx context.Context, h recoveryHost, p *engine.Plan, systemd bool) []RecoveryCheck {
	fstab := readFstab(h)
	for _, e := range shareEntries(p.Cfg) { // the shares HEMB mounts with systemd units, unless fstab has them too
		dup := false
		for _, f := range fstab {
			dup = dup || f.dir == e.dir
		}
		if !dup {
			fstab = append(fstab, e)
		}
	}
	if len(fstab) == 0 {
		return nil
	}
	folders := hembFolders(p)
	users := map[string][]string{} // mount point -> the folders on it
	var entries []fstabEntry
	byDir := map[string]fstabEntry{}
	for path, name := range folders {
		best := ""
		for _, e := range fstab {
			if e.dir != "/" && under(path, e.dir) && len(e.dir) > len(best) {
				best = e.dir
			}
		}
		for _, e := range fstab {
			if e.dir == best && best != "" {
				if _, ok := byDir[best]; !ok {
					entries = append(entries, e)
					byDir[best] = e
				}
				users[best] = append(users[best], name)
			}
		}
	}
	if len(entries) == 0 {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].dir < entries[j].dir })
	now := mounted(h)
	var dockerAfter, dockerMounts string
	if systemd {
		show, _ := h.systemctl(ctx, "show", "docker.service", "-p", "After", "-p", "RequiresMountsFor")
		dockerAfter, dockerMounts = field2(show, "After"), field2(show, "RequiresMountsFor")
	}
	var out []RecoveryCheck
	for _, e := range entries {
		u := users[e.dir]
		sort.Strings(u)
		c := RecoveryCheck{Name: "Share " + e.dir + " is ready before the apps", Status: "ok"}
		late := networkFS[e.typ] || e.opts["nofail"]
		switch {
		case e.opts["noauto"] && !e.opts["x-systemd.automount"]:
			c.Status = "bad"
			c.Detail = e.dir + " is marked noauto, so it isn't mounted at boot (used for: " + strings.Join(u, ", ") + ")"
			c.Fix = "remove noauto from its line in /etc/fstab"
		case !now[e.dir]:
			c.Status = "bad"
			c.Detail = e.dir + " isn't mounted, so the apps see an empty folder there (used for: " + strings.Join(u, ", ") + ")"
			c.Fix = "sudo mount " + e.dir + ", then sudo hemb apply; if it fails, check that the disk or share (" + e.dev + ") is on"
		case late && systemd && !dockerWaits(e, dockerAfter, dockerMounts):
			c.Status = "warn"
			c.Detail = e.dir + " can come up after Docker (" + lateWhy(e) + "), so after a power cut the apps may start against an empty folder"
			c.Fix = "sudo systemctl edit docker, and add: [Unit] RequiresMountsFor=" + e.dir + " (Docker then waits for it)"
		case late && systemd:
			c.Detail = "mounted, and Docker waits for it"
		default:
			c.Detail = "mounted at boot before Docker starts"
		}
		if !e.opts["nofail"] && !networkFS[e.typ] && c.Status == "ok" && removable(e) {
			c.Status = "warn"
			c.Detail += "; if the disk is unplugged, the machine stops at boot in emergency mode"
			c.Fix = "add nofail to its line in /etc/fstab, and RequiresMountsFor=" + e.dir + " to Docker (sudo systemctl edit docker)"
		}
		out = append(out, c)
	}
	return out
}

func field2(show, key string) string {
	for _, line := range strings.Split(show, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && k == key {
			return v
		}
	}
	return ""
}

// dockerWaits: docker.service is ordered after this mount, either by RequiresMountsFor on a path on it, an
// After= on its mount unit, or (for a network share that isn't nofail) After=remote-fs.target.
func dockerWaits(e fstabEntry, after, requiresMounts string) bool {
	for _, p := range strings.Fields(requiresMounts) {
		if under(p, e.dir) {
			return true
		}
	}
	for _, u := range strings.Fields(after) {
		if u == mountUnit(e.dir) || (u == "remote-fs.target" && networkFS[e.typ] && !e.opts["nofail"]) {
			return true
		}
	}
	return false
}

func lateWhy(e fstabEntry) string {
	if networkFS[e.typ] {
		return "a " + e.typ + " network share"
	}
	return "marked nofail"
}

// removable guesses a USB disk from how fstab names it (the backup disk is the usual one).
func removable(e fstabEntry) bool {
	return strings.Contains(e.dev, "usb") || strings.HasPrefix(e.dir, "/media/") || strings.HasPrefix(e.dir, "/mnt/hemb-backup")
}

// mountUnit is systemd's unit name for a mount point (systemd-escape --path --suffix=mount).
func mountUnit(dir string) string {
	dir = strings.Trim(dir, "/")
	if dir == "" {
		return "-.mount"
	}
	var b strings.Builder
	for i := 0; i < len(dir); i++ {
		c := dir[i]
		switch {
		case c == '/':
			b.WriteByte('-')
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == ':', c == '_', c == '.' && i > 0:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, `\x%02x`, c)
		}
	}
	return b.String() + ".mount"
}

// machinesDown: other machines where every checked app fails. One down app is an app problem; all of them is
// a machine that's off (or off the network).
func machinesDown(cfg config.Config, nodes []NodeStatus) []MachineDown {
	type tally struct {
		checked, down int
		apps          []string
		agentUp       bool // its agent told us about its containers: the machine is on, its apps are the problem
	}
	by := map[string]*tally{}
	var hosts []string
	for _, n := range nodes {
		if n.Local || !n.Checked || n.Host == "" {
			continue
		}
		t := by[n.Host]
		if t == nil {
			t = &tally{}
			by[n.Host] = t
			hosts = append(hosts, n.Host)
		}
		t.checked++
		t.apps = append(t.apps, n.Name)
		t.agentUp = t.agentUp || n.Docker != nil
		if !n.Result.OK {
			t.down++
		}
	}
	sort.Strings(hosts)
	var out []MachineDown
	for _, h := range hosts {
		t := by[h]
		if t.down < t.checked || t.agentUp {
			continue
		}
		m := cfg.Machines[h]
		d := MachineDown{Host: h, Name: m.Name, Apps: t.apps, Fix: m.PowerOn}
		if d.Fix == "" {
			d.Fix = "check that it's switched on and connected to the network: after a power cut, a machine without a battery or a \"power on after power loss\" setting stays off"
		}
		if m.Paired() {
			d.Fix += ". If it is on, its address may have changed: hemb machine find " + h
		}
		out = append(out, d)
	}
	return out
}

// Restarts: HEMB's page notices that this machine started again (a power cut or a reboot) by its boot ID, and
// once the apps have had SettleTime, writes down whether everything came back.

// BootRecord is state/boot.json.
type BootRecord struct {
	BootID string    `json:"boot_id"`
	Seen   time.Time `json:"seen"`
	// Reported: the "did everything come back" summary for this boot has been logged.
	Reported bool `json:"reported"`
}

func bootPath(cfg config.Config) string {
	if cfg.Path() == "" {
		return ""
	}
	return filepath.Join(paths.State(cfg.Path()), "boot.json")
}

// NoteBoot compares this boot with the one HEMB saw last. restarted is true the first time a new boot is seen
// (never on the very first run, when there's nothing to compare). pending is true until MarkReported.
func NoteBoot(cfg config.Config) (rec BootRecord, restarted, pending bool) {
	id := recHost.read("proc/sys/kernel/random/boot_id")
	path := bootPath(cfg)
	if id == "" || path == "" {
		return rec, false, false
	}
	var old BootRecord
	b, err := os.ReadFile(path)
	if err == nil && json.Unmarshal(b, &old) == nil && old.BootID == id {
		return old, false, !old.Reported
	}
	first := err != nil
	rec = BootRecord{BootID: id, Seen: time.Now(), Reported: first}
	if err := saveBoot(path, rec); err != nil {
		return rec, false, false // can't remember it, so don't claim a restart every time
	}
	return rec, !first, !first
}

// MarkReported records that this boot's summary was logged.
func MarkReported(cfg config.Config, rec BootRecord) {
	rec.Reported = true
	if path := bootPath(cfg); path != "" {
		_ = saveBoot(path, rec)
	}
}

func saveBoot(path string, rec BootRecord) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(rec, "", "  ")
	return atomicfile.Write(path, append(b, '\n'), 0o644)
}

// NotBack lists what still isn't working: apps that don't answer (or whose containers aren't well) and machines
// that answer nothing.
func NotBack(rep Report) []string {
	var out []string
	down := map[string]bool{}
	if rep.Recovery != nil {
		for _, m := range rep.Recovery.Down {
			label := m.Host
			if m.Name != "" {
				label = m.Name + " (" + m.Host + ")"
			}
			out = append(out, "the machine "+label)
			down[m.Host] = true
		}
	}
	for _, n := range rep.Nodes {
		if down[n.Host] && !n.Local {
			continue
		}
		if (n.Checked && !n.Result.OK) || (n.Docker != nil && !n.Docker.OK) {
			out = append(out, n.Name)
		}
	}
	return out
}
