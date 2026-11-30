package proxmox

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

// CPU types for VMs, newest first, with the flags each one needs on the host on top of the one after it
// (QEMU's x86-64 levels; Proxmox offers them under these names). kvm64 runs on any 64-bit x86 host.
var cpuLevels = []struct {
	Name  string
	Needs []string
}{
	{"x86-64-v4", []string{"avx512f", "avx512bw", "avx512cd", "avx512dq", "avx512vl"}},
	{"x86-64-v3", []string{"avx", "avx2", "bmi1", "bmi2", "f16c", "fma", "movbe", "xsave", "abm"}},
	{"x86-64-v2-AES", []string{"aes"}},
	{"x86-64-v2", []string{"cx16", "lahf_lm", "popcnt", "sse4_1", "sse4_2", "ssse3"}},
	{"kvm64", nil},
}

// level index of a type in cpuLevels (0 = newest); -1 when unknown.
func level(name string) int {
	for i, l := range cpuLevels {
		if l.Name == name {
			return i
		}
	}
	return -1
}

// CPUType is the newest VM CPU type a node can run, and the flags it lacks for the next one up (none for v4).
// x86-64-v2-AES needs v2 plus aes; v3 builds on v2-AES (every v3 processor has AES).
func CPUType(c CPU) (name string, missing []string) {
	for i := len(cpuLevels) - 2; i >= 0; i-- {
		for _, f := range cpuLevels[i].Needs {
			if !c.Flags[f] {
				missing = append(missing, f)
			}
		}
		if len(missing) > 0 {
			return cpuLevels[i+1].Name, missing
		}
	}
	return cpuLevels[0].Name, nil
}

// CPUTypeOK: a VM with this CPU type starts on a node with that processor.
func CPUTypeOK(c CPU, typ string) bool {
	best, _ := CPUType(c)
	l := level(typ)
	return l < 0 || l >= level(best) // unknown types (host, custom models) are the person's call
}

// Level is how serious a finding is.
type Level string

const (
	Info  Level = "info"  // worth knowing
	Warn  Level = "warn"  // works, but think about it
	Block Level = "block" // this node can't be used for that
	Ask   Level = "ask"   // a question for the person: the API can't tell
)

// Finding is one thing the rules concluded, with the reason in plain words.
type Finding struct {
	Level Level
	Node  string // empty for the whole cluster
	Rule  string // short name, stable for tests and the web page: cpu-type, no-vt, ...
	Text  string
}

// NodeRules is what the rules decided about one node: what it can run and where guests' disks and templates can go.
type NodeRules struct {
	Name      string
	Usable    bool   // online and readable
	CPUType   string // newest VM CPU type it can run
	VMs       bool   // hardware virtualisation: VMs can run (LXC always can)
	X86V2     bool   // apps that need x86-64-v2 (catalog requires.x86_v2) can run here
	BudgetMB  int    // RAM free for new guests now, after what runs and a small margin for the host
	LinkMbps  int    // from the person's answer (0 = not asked)
	Battery   *bool  // from the person's answer (nil = not asked)
	Role      string // from the person's answer
	Disks     []string
	Templates []string
	Bridges   []string
}

// Rules is what the rules concluded about the whole host or cluster.
type Rules struct {
	CPUType  string // the newest VM CPU type every usable node runs, so a VM starts anywhere and can move
	CPUWhy   string
	Nodes    []NodeRules
	Findings []Finding
}

// hostMarginMB is kept free on every node for Proxmox itself to grow into (its page cache, a backup running).
const hostMarginMB = 256

// slowLinkMbps: below this a node is a poor home for big disks, a media library or backups.
const slowLinkMbps = 1000

// Apply runs the rules over what was read and what the person answered.
func Apply(f Facts, answers map[string]config.ProxmoxNode) Rules {
	var r Rules
	add := func(l Level, node, rule, format string, a ...any) {
		r.Findings = append(r.Findings, Finding{Level: l, Node: node, Rule: rule, Text: fmt.Sprintf(format, a...)})
	}

	if f.Cluster != "" && !f.Quorate {
		add(Block, "", "no-quorum", "cluster %s has lost quorum: Proxmox won't start, create or change guests until enough nodes are back", f.Cluster)
	}
	if f.Cluster != "" && len(f.Nodes) == 2 {
		add(Warn, "", "two-nodes", "a two-node cluster needs both nodes (or a QDevice) to keep quorum; without one, HEMB won't turn on high availability")
	}

	common := -1
	var limiter string
	for _, n := range f.Nodes {
		a := answers[n.Name]
		nr := NodeRules{Name: n.Name, LinkMbps: a.LinkMbps, Battery: a.Battery, Role: a.Role}
		if !n.Online || n.CPU.Threads == 0 {
			why := n.Error
			if why == "" {
				why = "it couldn't be read"
			}
			add(Block, n.Name, "unusable", "%s can't be used now: %s", n.Name, why)
			r.Nodes = append(r.Nodes, nr)
			continue
		}
		nr.Usable = true
		if n.Error != "" {
			add(Warn, n.Name, "partly-read", "%s was only partly read: %s", n.Name, n.Error)
		}
		var missing []string
		nr.CPUType, missing = CPUType(n.CPU)
		nr.VMs = n.CPU.HVM
		nr.X86V2 = level(nr.CPUType) <= level("x86-64-v2")
		if l := level(nr.CPUType); l > common {
			common, limiter = l, n.Name
			if len(missing) > 0 {
				limiter += " (no " + strings.ToUpper(strings.ReplaceAll(strings.Join(missing, ", "), "_", ".")) + ")"
			}
		}
		if !nr.VMs {
			add(Block, n.Name, "no-vt", "%s has no hardware virtualisation (VT-x / AMD-V off in its firmware, or missing): LXC containers only, no VMs", n.Name)
		}
		if !nr.X86V2 {
			add(Warn, n.Name, "no-x86-v2", "%s's processor is older than x86-64-v2 (no SSE4.2): apps that need a newer processor can't run there, in any guest", n.Name)
		}
		nr.BudgetMB = max(n.FreeMB()-hostMarginMB, 0)
		if nr.BudgetMB < 1024 {
			add(Warn, n.Name, "low-ram", "%s has %d MB free for new guests: only small LXC containers fit", n.Name, nr.BudgetMB)
		}
		for _, s := range n.Storage {
			if !s.Active {
				continue
			}
			if s.Content["images"] || s.Content["rootdir"] {
				nr.Disks = append(nr.Disks, s.ID)
			}
			if s.Content["vztmpl"] {
				nr.Templates = append(nr.Templates, s.ID)
			}
		}
		if len(nr.Disks) == 0 {
			add(Block, n.Name, "no-disk-storage", "%s has no active storage for guest disks (content images or rootdir)", n.Name)
		}
		if len(nr.Templates) == 0 {
			add(Warn, n.Name, "no-template-storage", "%s has no storage for LXC templates (content vztmpl): only VMs, or turn on vztmpl for a storage", n.Name)
		}
		for _, b := range n.Bridges {
			if b.Active {
				nr.Bridges = append(nr.Bridges, b.Name)
			}
		}
		if len(nr.Bridges) == 0 {
			add(Block, n.Name, "no-bridge", "%s has no active network bridge for guests (usually vmbr0)", n.Name)
		}
		switch {
		case a.LinkMbps == 0:
			add(Ask, n.Name, "link-speed", "how fast is %s's network connection (100, 1000, 2500 Mb/s)? The API can't tell: hemb proxmox node %s link_mbps=1000", n.Name, n.Name)
		case a.LinkMbps < slowLinkMbps:
			add(Warn, n.Name, "slow-link", "%s's network is %d Mb/s: not a good home for a media library, big downloads or backups, and moving guests to or from it is slow", n.Name, a.LinkMbps)
		}
		switch {
		case a.Battery == nil:
			add(Ask, n.Name, "battery", "does %s keep running through a short power cut (laptop battery or UPS)? hemb proxmox node %s battery=yes|no", n.Name, n.Name)
		case !*a.Battery:
			add(Warn, n.Name, "no-battery", "%s stops on every power cut: important guests (Home Assistant, backups, HEMB itself) are better elsewhere", n.Name)
		}
		r.Nodes = append(r.Nodes, nr)
	}
	if common >= 0 {
		r.CPUType = cpuLevels[common].Name
		usable := 0
		for _, n := range r.Nodes {
			if n.Usable {
				usable++
			}
		}
		if usable > 1 && common > 0 {
			r.CPUWhy = fmt.Sprintf("the newest type every node can run, set by %s: a newer type would not start there, or after a move to it", limiter)
		} else {
			r.CPUWhy = "the newest type this processor can run"
		}
		add(Info, "", "cpu-type", "VM CPU type %s: %s", r.CPUType, r.CPUWhy)
	}
	for name := range answers {
		if _, ok := f.Node(name); !ok {
			add(Warn, name, "unknown-node", "the answers for %s are kept, but Proxmox has no node with that name (renamed?)", name)
		}
	}
	sort.SliceStable(r.Findings, func(i, j int) bool { return r.Findings[i].Node < r.Findings[j].Node })
	return r
}
