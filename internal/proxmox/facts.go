package proxmox

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
)

// Facts is what HEMB read from a Proxmox host or cluster. Nothing here is guessed: what the API can't tell (network
// speed, battery) comes from the person's answers (config.ProxmoxNode).
type Facts struct {
	Version string // 9.3.1
	Cluster string // empty for a single host that isn't in a cluster
	Quorate bool   // a single host is always quorate
	Nodes   []Node
	Guests  []Guest
	// CanCreate: the token holds the privileges to create guests (VM.Allocate, Datastore.AllocateSpace). Read-only
	// tokens are enough for facts and planning.
	CanCreate bool
}

// Node is one Proxmox host.
type Node struct {
	Name    string
	Online  bool
	IP      string
	Votes   int // quorum votes in corosync; 0 when not in a cluster
	Local   bool
	Error   string // what couldn't be read from it (it is offline, or the token may not read it)
	CPU     CPU
	MemMB   int // total
	UsedMB  int
	Storage []Storage
	Bridges []Bridge
}

// CPU is the node's processor as Proxmox reports it.
type CPU struct {
	Model   string
	Threads int
	Flags   map[string]bool
	HVM     bool // hardware virtualisation (VT-x / AMD-V) is there and on: VMs can run
}

// Storage is one storage a node can use.
type Storage struct {
	ID      string
	Type    string          // dir, lvmthin, lvm, zfspool, nfs, cifs, rbd, cephfs, pbs, ...
	Content map[string]bool // images, rootdir, vztmpl, iso, backup, snippets, import
	Shared  bool
	Active  bool
	TotalGB int
	FreeGB  int
}

// Bridge is a Linux bridge (or OVS bridge) guests can be connected to.
type Bridge struct {
	Name    string
	Ports   string // the physical cards in it: nic0, enp5s0
	CIDR    string
	Gateway string // the default gateway, when it is set on this bridge
	Active  bool
}

// Guest is an LXC container or VM that already exists.
type Guest struct {
	ID     int
	Name   string
	Node   string
	Kind   string // lxc or qemu
	Status string
	Tags   []string
	MemMB  int // the memory it may use
	UsedMB int // the memory it uses now (0 when stopped); already counted in its node's used memory
}

// Read reads the facts. A node that is offline or can't be read is kept with its Error, so the plan can say why it
// isn't used; only failing to reach the API at all is an error.
func Read(ctx context.Context, c *Client) (Facts, error) {
	var f Facts
	var ver struct {
		Version string `json:"version"`
	}
	if err := c.Get(ctx, "/version", &ver); err != nil {
		return f, err
	}
	f.Version = ver.Version

	var status []struct {
		Type    string `json:"type"`
		Name    string `json:"name"`
		IP      string `json:"ip"`
		Online  Num    `json:"online"`
		Local   Num    `json:"local"`
		Quorate Num    `json:"quorate"`
	}
	if err := c.Get(ctx, "/cluster/status", &status); err != nil {
		return f, err
	}
	f.Quorate = true
	for _, s := range status {
		switch s.Type {
		case "cluster":
			f.Cluster, f.Quorate = s.Name, s.Quorate == 1
		case "node":
			f.Nodes = append(f.Nodes, Node{Name: s.Name, IP: s.IP, Online: s.Online == 1, Local: s.Local == 1})
		}
	}
	if len(f.Nodes) == 0 { // older versions without node entries: fall back to /nodes
		var nodes []struct {
			Node   string `json:"node"`
			Status string `json:"status"`
		}
		if err := c.Get(ctx, "/nodes", &nodes); err != nil {
			return f, err
		}
		for _, n := range nodes {
			f.Nodes = append(f.Nodes, Node{Name: n.Node, Online: n.Status == "online"})
		}
	}
	sort.Slice(f.Nodes, func(i, j int) bool { return f.Nodes[i].Name < f.Nodes[j].Name })

	if f.Cluster != "" {
		var cn []struct {
			Name  string `json:"name"`
			Votes Num    `json:"quorum_votes"`
		}
		if err := c.Get(ctx, "/cluster/config/nodes", &cn); err == nil {
			for _, x := range cn {
				for i := range f.Nodes {
					if f.Nodes[i].Name == x.Name {
						f.Nodes[i].Votes = int(x.Votes)
					}
				}
			}
		}
	}

	var wg sync.WaitGroup
	for i := range f.Nodes {
		if !f.Nodes[i].Online {
			f.Nodes[i].Error = "offline"
			continue
		}
		wg.Add(1)
		go func(n *Node) {
			defer wg.Done()
			if err := readNode(ctx, c, n); err != nil {
				n.Error = err.Error()
			}
		}(&f.Nodes[i])
	}
	wg.Wait()

	var res []struct {
		VMID   Num    `json:"vmid"`
		Name   string `json:"name"`
		Node   string `json:"node"`
		Type   string `json:"type"`
		Status string `json:"status"`
		Tags   string `json:"tags"`
		MaxMem Num    `json:"maxmem"`
		Mem    Num    `json:"mem"`
	}
	if err := c.Get(ctx, "/cluster/resources?type=vm", &res); err == nil {
		for _, r := range res {
			g := Guest{ID: int(r.VMID), Name: r.Name, Node: r.Node, Kind: r.Type, Status: r.Status, MemMB: int(r.MaxMem) >> 20, UsedMB: int(r.Mem) >> 20,
				Tags: strings.FieldsFunc(r.Tags, func(r rune) bool { return r == ';' || r == ',' || r == ' ' })}
			f.Guests = append(f.Guests, g)
		}
		sort.Slice(f.Guests, func(i, j int) bool { return f.Guests[i].ID < f.Guests[j].ID })
	}

	var perms map[string]map[string]Num
	if err := c.Get(ctx, "/access/permissions", &perms); err == nil {
		f.CanCreate = hasPriv(perms, "VM.Allocate", "/vms") && hasPriv(perms, "Datastore.AllocateSpace", "/storage")
	}
	return f, nil
}

// hasPriv: the token holds priv on path or on a parent of it (Proxmox ACLs are inherited when propagated, and
// /access/permissions lists the effective ones per path).
func hasPriv(perms map[string]map[string]Num, priv, path string) bool {
	for p := path; ; {
		if perms[p][priv] != 0 {
			return true
		}
		if p == "/" {
			return false
		}
		if i := strings.LastIndex(p, "/"); i > 0 {
			p = p[:i]
		} else {
			p = "/"
		}
	}
}

func readNode(ctx context.Context, c *Client, n *Node) error {
	base := "/nodes/" + url.PathEscape(n.Name)
	var st struct {
		CPUInfo struct {
			Model string `json:"model"`
			CPUs  Num    `json:"cpus"`
			Flags string `json:"flags"`
			HVM   Num    `json:"hvm"`
		} `json:"cpuinfo"`
		Memory struct {
			Total Num `json:"total"`
			Used  Num `json:"used"`
		} `json:"memory"`
	}
	if err := c.Get(ctx, base+"/status", &st); err != nil {
		return err
	}
	n.CPU = CPU{Model: st.CPUInfo.Model, Threads: int(st.CPUInfo.CPUs), Flags: map[string]bool{}}
	for _, fl := range strings.Fields(st.CPUInfo.Flags) {
		n.CPU.Flags[fl] = true
	}
	// Linux drops the vmx/svm flag when virtualisation is off in the firmware, so the flags are the best answer;
	// older versions send no flags, only hvm.
	if st.CPUInfo.Flags != "" {
		n.CPU.HVM = n.CPU.Flags["vmx"] || n.CPU.Flags["svm"]
	} else {
		n.CPU.HVM = st.CPUInfo.HVM == 1
	}
	n.MemMB = int(st.Memory.Total / (1 << 20))
	n.UsedMB = int(st.Memory.Used / (1 << 20))

	var errs []string
	var stor []struct {
		Storage string `json:"storage"`
		Type    string `json:"type"`
		Content string `json:"content"`
		Shared  Num    `json:"shared"`
		Active  Num    `json:"active"`
		Enabled *Num   `json:"enabled"`
		Total   Num    `json:"total"`
		Avail   Num    `json:"avail"`
	}
	if err := c.Get(ctx, base+"/storage", &stor); err != nil {
		errs = append(errs, "storage: "+err.Error())
	}
	for _, s := range stor {
		if s.Enabled != nil && *s.Enabled == 0 {
			continue
		}
		x := Storage{ID: s.Storage, Type: s.Type, Shared: s.Shared == 1, Active: s.Active == 1,
			TotalGB: int(s.Total / (1 << 30)), FreeGB: int(s.Avail / (1 << 30)), Content: map[string]bool{}}
		for _, ct := range strings.Split(s.Content, ",") {
			if ct = strings.TrimSpace(ct); ct != "" {
				x.Content[ct] = true
			}
		}
		n.Storage = append(n.Storage, x)
	}
	sort.Slice(n.Storage, func(i, j int) bool { return n.Storage[i].ID < n.Storage[j].ID })

	var nets []struct {
		Iface  string `json:"iface"`
		Type   string `json:"type"`
		Ports  string `json:"bridge_ports"`
		OVS    string `json:"ovs_ports"`
		CIDR   string `json:"cidr"`
		GW     string `json:"gateway"`
		Active Num    `json:"active"`
	}
	if err := c.Get(ctx, base+"/network", &nets); err != nil {
		errs = append(errs, "network: "+err.Error())
	}
	for _, x := range nets {
		if x.Type != "bridge" && x.Type != "OVSBridge" {
			continue
		}
		ports := x.Ports
		if ports == "" {
			ports = x.OVS
		}
		n.Bridges = append(n.Bridges, Bridge{Name: x.Iface, Ports: ports, CIDR: x.CIDR, Gateway: x.GW, Active: x.Active == 1})
	}
	sort.Slice(n.Bridges, func(i, j int) bool { return n.Bridges[i].Name < n.Bridges[j].Name })
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// Node returns the node with that name.
func (f Facts) Node(name string) (Node, bool) {
	for _, n := range f.Nodes {
		if n.Name == name {
			return n, true
		}
	}
	return Node{}, false
}

// FreeMB is RAM not in use right now.
func (n Node) FreeMB() int { return n.MemMB - n.UsedMB }

// String is one line about the node, for hemb proxmox facts.
func (n Node) String() string {
	if n.Error != "" && n.CPU.Threads == 0 {
		return fmt.Sprintf("%s: %s", n.Name, n.Error)
	}
	return fmt.Sprintf("%s: %s, %d threads, %d MB RAM (%d MB free)", n.Name, n.CPU.Model, n.CPU.Threads, n.MemMB, n.FreeMB())
}
