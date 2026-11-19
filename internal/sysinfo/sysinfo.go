// Package sysinfo reads what kind of machine HEMB is on (Linux /proc and /sys), so setup can
// suggest what fits and the agent can report it.
package sysinfo

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
)

type Info struct {
	Hostname string
	Arch     string
	OS       string // PRETTY_NAME from os-release
	Kernel   string
	CPUModel string
	Cores    int
	RAMMB    int
	SwapMB   int // swap and zram swap (SwapTotal)
	Flags    map[string]bool
	Laptop   bool
	Debian   bool // apt-based (Debian, Ubuntu, OpenMediaVault, Raspberry Pi OS)
	Graphics Graphics
	Probed   bool // read from a real machine (false: a zero Info, as in tests and "hemb options")
}

func Read() Info {
	i := Info{Arch: runtime.GOARCH, Flags: map[string]bool{}, Probed: true}
	i.Hostname, _ = os.Hostname()
	i.OS = osRelease("PRETTY_NAME")
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		i.Kernel = strings.TrimSpace(string(b))
	}
	if f, err := os.Open("/proc/cpuinfo"); err == nil {
		s := bufio.NewScanner(f)
		s.Buffer(make([]byte, 64*1024), 1024*1024)
		for s.Scan() {
			k, v, ok := strings.Cut(s.Text(), ":")
			if !ok {
				continue
			}
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			switch k {
			case "model name", "Model":
				if i.CPUModel == "" {
					i.CPUModel = v
				}
			case "processor":
				i.Cores++
			case "flags", "Features":
				if len(i.Flags) == 0 {
					for _, fl := range strings.Fields(v) {
						i.Flags[fl] = true
					}
				}
			}
		}
		f.Close()
	}
	mem := MemInfo()
	i.RAMMB, i.SwapMB = mem["MemTotal"]/1024, mem["SwapTotal"]/1024
	if entries, err := os.ReadDir("/sys/class/power_supply"); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "BAT") {
				i.Laptop = true
			}
		}
	}
	_, err := os.Stat("/usr/bin/apt-get")
	i.Debian = err == nil
	if runtime.GOOS == "linux" {
		i.Graphics = readGraphics("/")
		i.Graphics.NVIDIAToolkit = nvidiaToolkit()
	} else {
		i.Graphics.RenderGID = -1
	}
	return i
}

// X86V2 reports whether an amd64 CPU meets x86-64-v2 (SSE4.2, POPCNT, SSSE3, CX16): about 2009+ Intel, 2011+ AMD.
// Some apps (Immich's machine learning) need it. Always true on other architectures.
func (i Info) X86V2() bool {
	if i.Arch != "amd64" {
		return true
	}
	return i.Flags["sse4_2"] && i.Flags["popcnt"] && i.Flags["ssse3"] && i.Flags["cx16"]
}

// MemInfo returns /proc/meminfo values in kB.
func MemInfo() map[string]int {
	out := map[string]int{}
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return out
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		k, v, ok := strings.Cut(s.Text(), ":")
		if !ok {
			continue
		}
		fields := strings.Fields(v)
		if len(fields) > 0 {
			n, _ := strconv.Atoi(fields[0])
			out[k] = n
		}
	}
	return out
}

func osRelease(key string) string {
	b, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return runtime.GOOS
	}
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && k == key {
			return strings.Trim(v, `"`)
		}
	}
	return runtime.GOOS
}
