// Package health collects what protects the media: drives (SMART), free space, temperatures,
// the apps' containers, memory, CPU and battery. Every reader is best-effort: a missing tool or
// file becomes a note in Errors, never a crash.
package health

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Bubbagum88/hemb-server/manager/internal/sysinfo"
)

type Snapshot struct {
	Time       time.Time   `json:"time"`
	UptimeSec  float64     `json:"uptime_sec"`
	Load1      float64     `json:"load1"`
	CPUPct     float64     `json:"cpu_pct"`
	MemUsedPct float64     `json:"mem_used_pct"`
	MemAvailMB int         `json:"mem_available_mb"`
	Disks      []Disk      `json:"disks"`
	Drives     []Drive     `json:"drives"`
	Temps      []Temp      `json:"temps"`
	Battery    *Battery    `json:"battery,omitempty"`
	Containers []Container `json:"containers"`
	Errors     []string    `json:"errors,omitempty"`
}

type Disk struct {
	Label   string  `json:"label"` // data, media, or the mount point
	Path    string  `json:"path"`
	TotalGB float64 `json:"total_gb"`
	FreeGB  float64 `json:"free_gb"`
	UsedPct float64 `json:"used_pct"`
}

type Drive struct {
	Device       string `json:"device"`
	Model        string `json:"model"`
	Serial       string `json:"serial"`
	Passed       bool   `json:"passed"`
	TempC        int    `json:"temp_c"`
	PowerOnHours int    `json:"power_on_hours"`
	Reallocated  int    `json:"reallocated"`
	Pending      int    `json:"pending"`
	Uncorrect    int    `json:"uncorrectable"`
	Error        string `json:"error,omitempty"`
}

// Problem is true when the drive is failing or showing the early signs (bad sectors).
func (d Drive) Problem() bool {
	return d.Error == "" && (!d.Passed || d.Reallocated > 0 || d.Pending > 0 || d.Uncorrect > 0)
}

type Temp struct {
	Label string  `json:"label"`
	C     float64 `json:"c"`
}

type Battery struct {
	Pct    int    `json:"pct"`
	Status string `json:"status"`
}

type Container struct {
	Service string `json:"service"`
	Name    string `json:"name"`
	State   string `json:"state"`
	Status  string `json:"status"`
}

// Paths to watch for free space, labelled.
type Paths map[string]string

type Collector struct {
	Paths      Paths
	Project    string // compose project whose containers to report
	DockerSock string
	Smartctl   string
	prevIdle   uint64
	prevTotal  uint64
}

func NewCollector(paths Paths, project string) *Collector {
	c := &Collector{Paths: paths, Project: project, DockerSock: "/var/run/docker.sock"}
	if p, err := exec.LookPath("smartctl"); err == nil {
		c.Smartctl = p
	}
	c.cpuPct() // prime the CPU counters
	return c
}

func (c *Collector) Collect(ctx context.Context) Snapshot {
	s := Snapshot{Time: time.Now()}
	note := func(err error) {
		if err != nil {
			s.Errors = append(s.Errors, err.Error())
		}
	}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		fmt.Sscanf(string(b), "%f", &s.UptimeSec)
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		fmt.Sscanf(string(b), "%f", &s.Load1)
	}
	s.CPUPct = c.cpuPct()
	mi := sysinfo.MemInfo()
	if t := mi["MemTotal"]; t > 0 {
		s.MemAvailMB = mi["MemAvailable"] / 1024
		s.MemUsedPct = round1(100 * float64(t-mi["MemAvailable"]) / float64(t))
	}
	s.Disks = c.disks()
	var err error
	s.Drives, err = c.drives(ctx)
	note(err)
	s.Temps = temps()
	s.Battery = battery()
	s.Containers, err = c.containers(ctx)
	note(err)
	return s
}

func (c *Collector) cpuPct() float64 {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return 0
	}
	fields := strings.Fields(sc.Text())[1:]
	var total, idle uint64
	for i, v := range fields {
		n, _ := strconv.ParseUint(v, 10, 64)
		total += n
		if i == 3 || i == 4 { // idle + iowait
			idle += n
		}
	}
	first := c.prevTotal == 0
	dt, di := total-c.prevTotal, idle-c.prevIdle
	c.prevTotal, c.prevIdle = total, idle
	if first || dt == 0 {
		return 0
	}
	return round1(100 * float64(dt-di) / float64(dt))
}

func (c *Collector) disks() []Disk {
	labels := make([]string, 0, len(c.Paths))
	for l := range c.Paths {
		labels = append(labels, l)
	}
	sort.Strings(labels)
	var out []Disk
	seenDev := map[uint64]bool{}
	for _, l := range labels {
		p := c.Paths[l]
		var st syscall.Statfs_t
		if err := syscall.Statfs(p, &st); err != nil {
			continue
		}
		var fi syscall.Stat_t
		if syscall.Stat(p, &fi) == nil {
			if seenDev[uint64(fi.Dev)] && l != "data" {
				continue // same filesystem as one already listed
			}
			seenDev[uint64(fi.Dev)] = true
		}
		total := float64(st.Blocks) * float64(st.Bsize)
		free := float64(st.Bavail) * float64(st.Bsize)
		if total == 0 {
			continue
		}
		out = append(out, Disk{Label: l, Path: p, TotalGB: round1(total / 1e9), FreeGB: round1(free / 1e9),
			UsedPct: round1(100 * (total - free) / total)})
	}
	return out
}

func (c *Collector) drives(ctx context.Context) ([]Drive, error) {
	if c.Smartctl == "" {
		return nil, fmt.Errorf("smartctl not installed: drive health unknown")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, c.Smartctl, "--scan", "-j").Output()
	var scan struct {
		Devices []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(out, &scan); err != nil {
		return nil, fmt.Errorf("smartctl --scan: %v", err)
	}
	var drives []Drive
	for _, d := range scan.Devices {
		raw, _ := exec.CommandContext(ctx, c.Smartctl, "-j", "-a", "-n", "standby", "-d", d.Type, d.Name).Output()
		drives = append(drives, ParseSmart(d.Name, raw))
	}
	return drives, nil
}

// ParseSmart reads `smartctl -j -a` output (ATA and NVMe).
func ParseSmart(dev string, raw []byte) Drive {
	d := Drive{Device: dev}
	var j struct {
		ModelName   string `json:"model_name"`
		Serial      string `json:"serial_number"`
		SmartStatus *struct {
			Passed bool `json:"passed"`
		} `json:"smart_status"`
		Temperature struct {
			Current int `json:"current"`
		} `json:"temperature"`
		PowerOn struct {
			Hours int `json:"hours"`
		} `json:"power_on_time"`
		ATA struct {
			Table []struct {
				ID  int `json:"id"`
				Raw struct {
					Value int `json:"value"`
				} `json:"raw"`
			} `json:"table"`
		} `json:"ata_smart_attributes"`
		NVMe *struct {
			MediaErrors int `json:"media_errors"`
		} `json:"nvme_smart_health_information_log"`
		Smartctl struct {
			Messages []struct {
				String string `json:"string"`
			} `json:"messages"`
		} `json:"smartctl"`
	}
	if err := json.Unmarshal(raw, &j); err != nil {
		d.Error = "no SMART data"
		return d
	}
	d.Model, d.Serial = j.ModelName, j.Serial
	d.TempC, d.PowerOnHours = j.Temperature.Current, j.PowerOn.Hours
	if j.SmartStatus == nil {
		d.Error = "SMART unavailable"
		if len(j.Smartctl.Messages) > 0 {
			d.Error = j.Smartctl.Messages[0].String
		}
		return d
	}
	d.Passed = j.SmartStatus.Passed
	for _, a := range j.ATA.Table {
		switch a.ID {
		case 5:
			d.Reallocated = a.Raw.Value
		case 197:
			d.Pending = a.Raw.Value
		case 198:
			d.Uncorrect = a.Raw.Value
		}
	}
	if j.NVMe != nil {
		d.Uncorrect = j.NVMe.MediaErrors
	}
	return d
}

func temps() []Temp {
	var out []Temp
	hw, _ := filepath.Glob("/sys/class/hwmon/hwmon*")
	for _, h := range hw {
		name := readTrim(filepath.Join(h, "name"))
		inputs, _ := filepath.Glob(filepath.Join(h, "temp*_input"))
		for _, in := range inputs {
			v, err := strconv.Atoi(readTrim(in))
			if err != nil || v <= 0 {
				continue
			}
			label := readTrim(strings.TrimSuffix(in, "_input") + "_label")
			if label == "" {
				label = strings.TrimSuffix(filepath.Base(in), "_input")
			}
			out = append(out, Temp{Label: name + " " + label, C: round1(float64(v) / 1000)})
		}
	}
	return out
}

func battery() *Battery {
	bats, _ := filepath.Glob("/sys/class/power_supply/BAT*")
	if len(bats) == 0 {
		return nil
	}
	pct, err := strconv.Atoi(readTrim(filepath.Join(bats[0], "capacity")))
	if err != nil {
		return nil
	}
	return &Battery{Pct: pct, Status: readTrim(filepath.Join(bats[0], "status"))}
}

func (c *Collector) containers(ctx context.Context) ([]Container, error) {
	if _, err := os.Stat(c.DockerSock); err != nil {
		return nil, nil // no Docker on this machine: nothing to report
	}
	cl := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", c.DockerSock)
		}}}
	filter := fmt.Sprintf(`{"label":["com.docker.compose.project=%s"]}`, c.Project)
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://docker/containers/json?all=1&filters="+urlEscape(filter), nil)
	resp, err := cl.Do(req)
	if err != nil {
		return nil, fmt.Errorf("docker: %v", err)
	}
	defer resp.Body.Close()
	var list []struct {
		Names  []string          `json:"Names"`
		State  string            `json:"State"`
		Status string            `json:"Status"`
		Labels map[string]string `json:"Labels"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, fmt.Errorf("docker: %v", err)
	}
	var out []Container
	for _, x := range list {
		name := ""
		if len(x.Names) > 0 {
			name = strings.TrimPrefix(x.Names[0], "/")
		}
		out = append(out, Container{Service: x.Labels["com.docker.compose.service"], Name: name, State: x.State, Status: x.Status})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Service < out[j].Service })
	return out, nil
}

func urlEscape(s string) string {
	var b strings.Builder
	for _, r := range []byte(s) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.IndexByte("-_.~", r) >= 0 {
			b.WriteByte(r)
		} else {
			fmt.Fprintf(&b, "%%%02X", r)
		}
	}
	return b.String()
}

func readTrim(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func round1(f float64) float64 { return float64(int64(f*10+0.5)) / 10 }
