package web

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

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
	Name   string `json:"name"`
	Path   string `json:"path"`
	SizeGB int    `json:"size_gb"`
	FreeGB int    `json:"free_gb"`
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
		if p == "" {
			continue
		}
		size, free, dev, ok := statDisk(p)
		if !ok || size == 0 || seen[dev] {
			continue
		}
		seen[dev] = true
		out = append(out, Disk{Name: d.name, Path: d.path, SizeGB: int(size >> 30), FreeGB: int(free >> 30)})
	}
	return out
}

// existingParent: the folder itself, or the nearest parent that exists (setup may not have made it yet).
func existingParent(p string) string {
	for p != "" {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p
		}
		i := strings.LastIndex(strings.TrimRight(p, "/"), "/")
		if i <= 0 {
			if _, err := os.Stat("/"); err == nil {
				return "/"
			}
			return ""
		}
		p = p[:i]
	}
	return ""
}
