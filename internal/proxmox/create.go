package proxmox

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PollEvery is how often a running Proxmox task is checked (tests make it short).
var PollEvery = 2 * time.Second

// WaitTask waits until a Proxmox task (a UPID) has finished, and returns its error when it failed.
func (c *Client) WaitTask(ctx context.Context, node, upid string) error {
	for {
		var st struct {
			Status     string `json:"status"`
			ExitStatus string `json:"exitstatus"`
		}
		if err := c.Get(ctx, "/nodes/"+url.PathEscape(node)+"/tasks/"+url.PathEscape(upid)+"/status", &st); err != nil {
			return err
		}
		if st.Status == "stopped" {
			if st.ExitStatus != "OK" && !strings.HasPrefix(st.ExitStatus, "WARNINGS") {
				return fmt.Errorf("the Proxmox task failed: %s (its log is under the node's Tasks in the web page)", st.ExitStatus)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for the Proxmox task: %w", ctx.Err())
		case <-time.After(PollEvery):
		}
	}
}

// postTask posts and waits for the task it starts.
func (c *Client) postTask(ctx context.Context, node, path string, form url.Values) error {
	var upid string
	if err := c.Post(ctx, path, form, &upid); err != nil {
		return err
	}
	if upid == "" {
		return nil // done at once
	}
	return c.WaitTask(ctx, node, upid)
}

var debianTemplate = regexp.MustCompile(`^debian-(\d+)-standard_([0-9][^_]*)_amd64\.tar\.(zst|xz|gz)$`)

// EnsureTemplate makes sure a Debian LXC template is on the node's template storage, downloading Proxmox's newest
// one only when none is there yet, and returns its volume ID (local:vztmpl/debian-13-standard_13.1-2_amd64.tar.zst).
func (c *Client) EnsureTemplate(ctx context.Context, node, storage string) (string, error) {
	base := "/nodes/" + url.PathEscape(node)
	var have []struct {
		VolID string `json:"volid"`
	}
	if err := c.Get(ctx, base+"/storage/"+url.PathEscape(storage)+"/content?content=vztmpl", &have); err != nil {
		return "", err
	}
	var avail []struct {
		Template string `json:"template"`
		Section  string `json:"section"`
	}
	if err := c.Get(ctx, base+"/aplinfo", &avail); err != nil {
		return "", err
	}
	var names []string
	for _, a := range avail {
		if a.Section == "system" && debianTemplate.MatchString(a.Template) {
			names = append(names, a.Template)
		}
	}
	// what's already downloaded counts too (an offline node, or a template Proxmox no longer lists)
	for _, h := range have {
		if _, file, ok := strings.Cut(h.VolID, "vztmpl/"); ok && debianTemplate.MatchString(file) {
			names = append(names, file)
		}
	}
	if len(names) == 0 {
		return "", errors.New("Proxmox offers no Debian LXC template: run pveam update on " + node + " and try again")
	}
	sort.Slice(names, func(i, j int) bool { return templateNewer(names[i], names[j]) })
	want := names[0]
	for _, h := range have {
		if strings.HasSuffix(h.VolID, "vztmpl/"+want) {
			return h.VolID, nil
		}
	}
	if err := c.postTask(ctx, node, base+"/aplinfo", url.Values{"storage": {storage}, "template": {want}}); err != nil {
		return "", fmt.Errorf("downloading the template %s: %w", want, err)
	}
	return storage + ":vztmpl/" + want, nil
}

// templateNewer: a's Debian release, then its version, is newer than b's.
func templateNewer(a, b string) bool {
	ma, mb := debianTemplate.FindStringSubmatch(a), debianTemplate.FindStringSubmatch(b)
	ra, _ := strconv.Atoi(ma[1])
	rb, _ := strconv.Atoi(mb[1])
	if ra != rb {
		return ra > rb
	}
	return versionNewer(ma[2], mb[2])
}

// versionNewer compares versions like 13.1-2 and 13.10-1 number by number.
func versionNewer(a, b string) bool {
	split := func(s string) []int {
		var n []int
		for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == '.' || r == '-' }) {
			v, _ := strconv.Atoi(f)
			n = append(n, v)
		}
		return n
	}
	x, y := split(a), split(b)
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return len(x) > len(y)
}

// NextID asks the cluster for a free guest ID.
func (c *Client) NextID(ctx context.Context) (int, error) {
	var id Num
	if err := c.Get(ctx, "/cluster/nextid", &id); err != nil {
		return 0, err
	}
	return int(id), nil
}

// LXCSpec is what HEMB creates: a planned guest with its template, ID and the one-time SSH key.
type LXCSpec struct {
	ID       int
	Template string // volume ID from EnsureTemplate
	Plan     GuestPlan
	SSHKey   string // public key (authorized_keys line) put into root's account for the first setup
}

// Form is the create request, kept separate so tests can read it.
func (s LXCSpec) Form() url.Values {
	g := s.Plan
	net := "name=eth0,bridge=" + g.Bridge
	if g.Address == "" || g.Address == "dhcp" {
		net += ",ip=dhcp"
	} else {
		net += ",ip=" + g.Address
		if g.Gateway != "" {
			net += ",gw=" + g.Gateway
		}
	}
	f := url.Values{
		"vmid":         {strconv.Itoa(s.ID)},
		"ostemplate":   {s.Template},
		"hostname":     {g.Name},
		"cores":        {strconv.Itoa(g.Cores)},
		"memory":       {strconv.Itoa(g.RAMMB)},
		"swap":         {strconv.Itoa(g.SwapMB)},
		"rootfs":       {fmt.Sprintf("%s:%d", g.Storage, g.DiskGB)},
		"net0":         {net},
		"unprivileged": {"1"},
		"onboot":       {"1"},
		"start":        {"1"},
		"tags":         {"hemb"},
		"description":  {"Made by HEMB for: " + strings.Join(g.Apps, ", ")},
	}
	if len(g.Features) > 0 {
		f.Set("features", strings.Join(g.Features, ","))
	}
	if s.SSHKey != "" {
		f.Set("ssh-public-keys", s.SSHKey)
	}
	return f
}

// CreateLXC creates the container and waits until Proxmox has made and started it.
func (c *Client) CreateLXC(ctx context.Context, s LXCSpec) error {
	return c.postTask(ctx, s.Plan.Node, "/nodes/"+url.PathEscape(s.Plan.Node)+"/lxc", s.Form())
}

// StartLXC starts a container that exists but is stopped.
func (c *Client) StartLXC(ctx context.Context, node string, id int) error {
	return c.power(ctx, "lxc", node, id, "start")
}

// LXCAddress waits until the container reports an IPv4 address on eth0 (from DHCP or its static setting).
func (c *Client) LXCAddress(ctx context.Context, node string, id int) (netip.Addr, error) {
	for {
		var ifs []struct {
			Name string `json:"name"`
			Inet string `json:"inet"`
		}
		err := c.Get(ctx, fmt.Sprintf("/nodes/%s/lxc/%d/interfaces", url.PathEscape(node), id), &ifs)
		if err == nil {
			for _, i := range ifs {
				if i.Name == "eth0" && i.Inet != "" {
					if p, perr := netip.ParsePrefix(i.Inet); perr == nil {
						return p.Addr(), nil
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			if err != nil {
				return netip.Addr{}, err
			}
			return netip.Addr{}, errors.New("the container got no address: is DHCP working on that network?")
		case <-time.After(PollEvery):
		}
	}
}

// LXCConfig reads a container's settings, for comparing an existing guest with its plan.
type LXCConfig struct {
	Cores    int
	MemoryMB int
	SwapMB   int
	OnBoot   bool
	Tags     []string
	Net0     string
	Lock     string // "create", "backup"...: Proxmox is still working on it
}

func (c *Client) LXCConfig(ctx context.Context, node string, id int) (LXCConfig, error) {
	var raw struct {
		Cores  Num    `json:"cores"`
		Memory Num    `json:"memory"`
		Swap   Num    `json:"swap"`
		OnBoot Num    `json:"onboot"`
		Tags   string `json:"tags"`
		Net0   string `json:"net0"`
		Lock   string `json:"lock"`
	}
	if err := c.Get(ctx, fmt.Sprintf("/nodes/%s/lxc/%d/config", url.PathEscape(node), id), &raw); err != nil {
		return LXCConfig{}, err
	}
	return LXCConfig{Cores: int(raw.Cores), MemoryMB: int(raw.Memory), SwapMB: int(raw.Swap), OnBoot: raw.OnBoot == 1,
		Net0: raw.Net0, Lock: raw.Lock, Tags: strings.FieldsFunc(raw.Tags, func(r rune) bool { return r == ';' || r == ',' || r == ' ' })}, nil
}

// Differences says how an existing container differs from its plan. Only these are compared: what a person can
// safely change on a running container. Disk size, storage and address are left as they are.
func (l LXCConfig) Differences(g GuestPlan) []string {
	var d []string
	if l.Cores != g.Cores && l.Cores != 0 {
		d = append(d, fmt.Sprintf("cores %d, planned %d", l.Cores, g.Cores))
	}
	if l.MemoryMB != g.RAMMB {
		d = append(d, fmt.Sprintf("RAM %d MB, planned %d", l.MemoryMB, g.RAMMB))
	}
	if !l.OnBoot {
		d = append(d, "doesn't start at boot")
	}
	return d
}

// UpdateLXC changes cores, RAM and start-at-boot of an existing container (safe while it runs).
func (c *Client) UpdateLXC(ctx context.Context, node string, id int, g GuestPlan) error {
	return c.do(ctx, "PUT", fmt.Sprintf("/nodes/%s/lxc/%d/config", url.PathEscape(node), id),
		url.Values{"cores": {strconv.Itoa(g.Cores)}, "memory": {strconv.Itoa(g.RAMMB)}, "onboot": {"1"}}, nil)
}

// SetLXCMemory changes a container's memory (Proxmox applies it while the container runs).
func (c *Client) SetLXCMemory(ctx context.Context, node string, id, mb int) error {
	return c.do(ctx, "PUT", fmt.Sprintf("/nodes/%s/lxc/%d/config", url.PathEscape(node), id), url.Values{"memory": {strconv.Itoa(mb)}}, nil)
}

// AddressWait is how long a new container gets to report its address (DHCP), and LockWait how long HEMB waits for
// Proxmox to finish a task it is still running on a container (a create that went on while HEMB was down).
var (
	AddressWait = 5 * time.Minute
	LockWait    = 10 * time.Minute
)

// guestPath is a guest's place in the API: containers are under lxc, VMs under qemu.
func guestPath(kind, node string, id int) string {
	if kind != "lxc" {
		kind = "qemu"
	}
	return fmt.Sprintf("/nodes/%s/%s/%d", url.PathEscape(node), kind, id)
}

// power starts or stops a guest and waits until Proxmox has done it.
func (c *Client) power(ctx context.Context, kind, node string, id int, action string) error {
	return c.postTask(ctx, node, guestPath(kind, node, id)+"/status/"+action, url.Values{})
}

// running reads whether a guest runs.
func (c *Client) running(ctx context.Context, kind, node string, id int) (bool, error) {
	var st struct {
		Status string `json:"status"`
	}
	if err := c.Get(ctx, guestPath(kind, node, id)+"/status/current", &st); err != nil {
		return false, err
	}
	return st.Status == "running", nil
}

// waitUnlocked waits until Proxmox has no task running on the guest: a create that carried on in Proxmox while
// HEMB was down (Proxmox runs it by itself) finishes or fails there first.
func (c *Client) waitUnlocked(ctx context.Context, kind, node string, id int) error {
	deadline := time.Now().Add(LockWait)
	for {
		var gc struct {
			Lock string `json:"lock"`
		}
		if err := c.Get(ctx, guestPath(kind, node, id)+"/config", &gc); err != nil {
			return err
		}
		if gc.Lock == "" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s %d is still locked (%s) by a Proxmox task: see the node's Tasks in Proxmox's web page", kindName(kind), id, gc.Lock)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(PollEvery):
		}
	}
}

// StopLXC stops a container at once (no clean shutdown: used only to undo one that holds nothing yet).
func (c *Client) StopLXC(ctx context.Context, node string, id int) error {
	return c.power(ctx, "lxc", node, id, "stop")
}

// destroy removes a stopped guest and its disks.
func (c *Client) destroy(ctx context.Context, kind, node string, id int) error {
	var upid string
	if err := c.do(ctx, "DELETE", guestPath(kind, node, id)+"?purge=1&destroy-unreferenced-disks=1", nil, &upid); err != nil {
		return err
	}
	if upid == "" {
		return nil
	}
	return c.WaitTask(ctx, node, upid)
}
