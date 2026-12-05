package web

import (
	"context"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// Live is what the dashboard's "This machine" and "Storage" boxes show. Everything is read from /proc,
// /sys and statfs; a field the machine can't report is left empty and the page leaves it out.
type Live struct {
	UptimeSec int64  `json:"uptime_sec,omitempty"`
	CPUBusy   int    `json:"cpu_busy"` // percent, over the last few seconds; -1 unknown
	MemUsedMB int    `json:"mem_used_mb,omitempty"`
	MemMB     int    `json:"mem_mb,omitempty"`
	Battery   string `json:"battery,omitempty"` // "100% · on wall power"
	Disks     []Disk `json:"disks"`
}

type Disk struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Machine string `json:"machine,omitempty"` // the other machine it is on; empty: this one
	SizeGB  int    `json:"size_gb"`
	FreeGB  int    `json:"free_gb"`
	// Note says what is odd about it, or why it couldn't be measured (then SizeGB is 0).
	Note string `json:"note,omitempty"`
}

// cpuMeter remembers the last /proc/stat reading so busy % covers the time between two page loads.
type cpuMeter struct {
	mu        sync.Mutex
	idle, tot uint64
	last      int
}

func (m *cpuMeter) busy() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	idle, tot, ok := readCPU()
	if !ok {
		return -1
	}
	if m.tot == 0 || tot <= m.tot { // first reading: take a second one shortly after
		m.idle, m.tot = idle, tot
		time.Sleep(300 * time.Millisecond)
		if idle, tot, ok = readCPU(); !ok {
			return -1
		}
	}
	dTot, dIdle := tot-m.tot, idle-m.idle
	m.idle, m.tot = idle, tot
	if dTot == 0 {
		return m.last
	}
	m.last = int(100 - dIdle*100/dTot)
	return m.last
}

func readCPU() (idle, total uint64, ok bool) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	line, _, _ := strings.Cut(string(b), "\n")
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return 0, 0, false
	}
	for i, v := range f[1:] {
		n, _ := strconv.ParseUint(v, 10, 64)
		total += n
		if i == 3 || i == 4 { // idle, iowait
			idle += n
		}
	}
	return idle, total, true
}

func readLive(m *cpuMeter, disks []Disk) Live {
	l := Live{CPUBusy: m.busy(), Disks: disks}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			if v, err := strconv.ParseFloat(f[0], 64); err == nil {
				l.UptimeSec = int64(v)
			}
		}
	}
	if mi := sysinfo.MemInfo(); mi["MemTotal"] > 0 {
		l.MemMB = mi["MemTotal"] / 1024
		l.MemUsedMB = (mi["MemTotal"] - mi["MemAvailable"]) / 1024
	}
	l.Battery = battery()
	return l
}

func battery() string {
	entries, err := os.ReadDir("/sys/class/power_supply")
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "BAT") {
			continue
		}
		dir := "/sys/class/power_supply/" + e.Name() + "/"
		capacity := strings.TrimSpace(readFile(dir + "capacity"))
		if capacity == "" {
			return ""
		}
		switch strings.TrimSpace(readFile(dir + "status")) {
		case "Discharging":
			return capacity + "% · on battery"
		default:
			return capacity + "% · on wall power"
		}
	}
	return ""
}

func readFile(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

// diskUsage lists the folders worth watching, once per filesystem (media first, then the system).
func diskUsage(mediaDir, dataDir string) []Disk {
	var out []Disk
	seen := map[uint64]bool{}
	for _, d := range []struct{ name, path string }{{"Media", mediaDir}, {"Apps and settings", dataDir}, {"System", "/"}} {
		p := existingParent(d.path)
		if d.name == "Media" && p != d.path {
			continue // no media folder here (it is on another machine): the drive above it isn't the media drive
		}
		if p == "" {
			continue
		}
		size, free, dev, ok := sysinfo.Disk(p)
		if !ok || size == 0 || seen[dev] {
			continue
		}
		seen[dev] = true
		out = append(out, Disk{Name: d.name, Path: d.path, SizeGB: int(size >> 30), FreeGB: int(free >> 30)})
	}
	return out
}

// existingParent: the folder itself, or the nearest parent that exists (setup may not have made it yet).
var existingParent = sysinfo.ExistingParent

// remoteMedia remembers the media drive of the machine that holds the media, asked through its agent at most
// every few minutes, so the dashboard's Storage box shows that drive when the media isn't on this machine.
type remoteMedia struct {
	mu   sync.Mutex
	at   time.Time
	key  string
	disk Disk
}

const (
	remoteMediaEvery     = 5 * time.Minute
	remoteMediaRetryFail = time.Minute // an answer that failed is asked again sooner
)

// askDisk asks a paired machine's agent about the drive holding folder (agent.Client.DiskOf); a variable so
// tests can stand in for the agent.
var askDisk = func(cfg config.Config, host, folder string) (*agent.DiskUse, error) {
	c, err := agent.For(cfg, host)
	if err != nil {
		return nil, err
	}
	c.Timeout = 4 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	return c.DiskOf(ctx, folder)
}

// mediaHost is the paired machine whose media folder the dashboard measures: the first by address, "" when no
// paired machine has a media folder set.
func mediaHost(cfg config.Config) string {
	hosts := make([]string, 0, len(cfg.Machines))
	for h, m := range cfg.Machines {
		if m.MediaDir != "" && m.Paired() {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		return ""
	}
	sort.Strings(hosts)
	return hosts[0]
}

// appsHere: some app runs on the machine HEMB runs on (so its own media folder is one the apps use).
func appsHere(cfg config.Config) bool {
	for _, in := range cfg.Components {
		if in.Local() {
			return true
		}
	}
	return false
}

// storage is what the dashboard's Storage box lists. The media folder on this machine counts when it exists and
// apps here use it (or no other machine holds media); otherwise the media drive is measured where the media is,
// through that machine's agent. When that can't be done, the Media line says why instead of showing a number
// for a drive that isn't the media drive.
func (r *remoteMedia) storage(cfg config.Config) []Disk {
	host := mediaHost(cfg)
	if host == "" || appsHere(cfg) {
		if d := diskUsage(cfg.MediaDir, cfg.DataDir); len(d) > 0 && d[0].Name == "Media" || host == "" {
			return d
		}
	}
	return append([]Disk{r.remote(cfg, host)}, diskUsage("", cfg.DataDir)...)
}

// remote measures the media folder on host, cached.
func (r *remoteMedia) remote(cfg config.Config, host string) Disk {
	m := cfg.Machines[host]
	key := host + "|" + m.MediaDir
	r.mu.Lock()
	defer r.mu.Unlock()
	every := remoteMediaEvery
	if r.disk.SizeGB == 0 {
		every = remoteMediaRetryFail
	}
	if key == r.key && time.Since(r.at) < every {
		return r.disk
	}
	r.key, r.at = key, time.Now()
	d := Disk{Name: "Media", Path: m.MediaDir, Machine: m.Label(host)}
	switch u, err := askDisk(cfg, host, m.MediaDir); {
	case err != nil:
		d.Note = "HEMB couldn't ask " + d.Machine + " how full it is: " + err.Error()
	case u == nil || u.Size == 0:
		d.Note = d.Machine + " didn't say how full " + m.MediaDir + " is (the folder isn't there, or its HEMB agent is older than this HEMB: update it)"
	default:
		d.SizeGB, d.FreeGB = int(u.Size>>30), int(u.Free>>30)
		if u.SystemDisk {
			d.Note = m.MediaDir + " is on " + d.Machine + "'s system disk: no media drive or share is mounted there"
		}
	}
	r.disk = d
	return d
}
