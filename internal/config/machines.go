package config

import (
	"fmt"
	"net/netip"
	"sort"
	"strings"
)

// Machine is what the family knows about one other machine that HEMB can't read for itself (docs/machines.md).
// HEMB reads this machine (the one it runs on) itself; these entries are for the others, keyed by the host
// written in the components that run there.
type Machine struct {
	Name string `json:"name,omitempty"` // what they call it: "the laptop by the TV"
	// PowerOn is how to turn it back on when it doesn't come back by itself after a power cut ("press its power
	// button: it has no battery").
	PowerOn string `json:"power_on,omitempty"`

	// Platform is what runs on it (Platforms). haos is an appliance: HEMB connects to it and never installs into it.
	Platform string `json:"platform,omitempty"`
	Arch     string `json:"arch,omitempty"` // amd64, arm64, arm (the names catalog requires.arch uses)
	Cores    int    `json:"cores,omitempty"`
	RAMMB    int    `json:"ram_mb,omitempty"`
	// GPU is the graphics apps there can use for video: none, intel-amd or nvidia (the values of the gpu option).
	GPU string `json:"gpu,omitempty"`
	// DataDir and MediaDir are where app data and the media library are on that machine.
	DataDir  string `json:"data_dir,omitempty"`
	MediaDir string `json:"media_dir,omitempty"`
	// PUID and PGID are the user and group that own the media there. Apps on different machines that share one
	// library need the same numbers, or one of them can't read (or write) what the other made.
	PUID int `json:"puid,omitempty"`
	PGID int `json:"pgid,omitempty"`
	// Network is the home network it is on, like 192.168.20.0/24. Discovery (mDNS, Cast, DLNA) doesn't cross
	// networks, and a router or firewall between them must let each connection through.
	Network string `json:"network,omitempty"`
	// Agent is set once the machine is paired (hemb machine pair): HEMB installs and checks apps there through the
	// hemb agent running on it. Its key is kept beside the config like any secret (AgentTokenPath), never here.
	Agent *AgentLink `json:"agent,omitempty"`
	// Shares are folders on a NAS mounted there for its apps; HEMB sets them up through the agent.
	Shares []Share `json:"shares,omitempty"`
	// ProxmoxGuest is the name of the Proxmox guest this machine is, when HEMB made it (hemb proxmox apply).
	ProxmoxGuest string `json:"proxmox_guest,omitempty"`
	// ProxmoxNode is the Proxmox node this machine is, when HEMB's agent runs on the node itself (for its drives
	// and to pass folders into containers; no apps run there).
	ProxmoxNode string `json:"proxmox_node,omitempty"`
}

// AgentLink is how to reach a paired machine's agent.
type AgentLink struct {
	Port int `json:"port"`
	// Fingerprint is the SHA-256 of the agent's certificate ("sha256:<hex>"), learned when pairing: HEMB talks only
	// to the agent that holds it.
	Fingerprint string `json:"fingerprint"`
}

// DefaultAgentPort is where hemb agent listens.
const DefaultAgentPort = 8781

// Paired: HEMB can install on that machine through its agent.
func (m Machine) Paired() bool { return m.Agent != nil && m.Agent.Fingerprint != "" }

// AgentToken is the key this HEMB uses with a paired machine's agent (empty when it isn't paired).
func (c Config) AgentToken(host string) string {
	v, _ := c.Secret(agentSecret(host), "agent-token")
	return v
}

// SetAgentToken keeps that key beside the config (secrets/machine-<host>.agent-token, mode 0600).
func (c Config) SetAgentToken(host, token string) error {
	return c.SetSecret(agentSecret(host), "agent-token", token)
}

func agentSecret(host string) string { return "machine-" + strings.ToLower(host) }

// Platforms HEMB knows a machine can be.
var Platforms = []string{"linux", "haos", "proxmox", "truenas", "unraid", "synology", "omv", "windows", "macos"}

// Appliance: HEMB connects to programs there but never installs into it (Home Assistant OS).
func (m Machine) Appliance() bool { return m.Platform == "haos" }

// Label is how a machine is named to people: "Awexa laptop (192.168.1.20)", or the host alone.
func (m Machine) Label(host string) string {
	if m.Name == "" {
		return host
	}
	return m.Name + " (" + host + ")"
}

// Facts is one line about what the machine is ("Debian on amd64, 4 cores, 8 GB, intel-amd graphics"), empty when
// nothing is known.
func (m Machine) Facts() string {
	var f []string
	if m.Platform != "" {
		f = append(f, platformName[m.Platform])
	}
	if m.Arch != "" {
		f = append(f, m.Arch)
	}
	if m.Cores > 0 {
		f = append(f, fmt.Sprintf("%d cores", m.Cores))
	}
	if m.RAMMB > 0 {
		f = append(f, fmt.Sprintf("%d MB", m.RAMMB))
	}
	if m.GPU != "" && m.GPU != "none" {
		f = append(f, m.GPU+" graphics")
	}
	if m.MediaDir != "" {
		media := "media at " + m.MediaDir
		if m.PUID > 0 || m.PGID > 0 {
			media += fmt.Sprintf(" (%d:%d)", m.PUID, m.PGID)
		}
		f = append(f, media)
	}
	if m.Network != "" {
		f = append(f, "on "+m.Network)
	}
	return strings.Join(f, ", ")
}

var platformName = map[string]string{
	"linux": "Linux", "haos": "Home Assistant OS", "proxmox": "Proxmox", "truenas": "TrueNAS", "unraid": "Unraid",
	"synology": "Synology", "omv": "OpenMediaVault", "windows": "Windows", "macos": "macOS",
}

// MachineFor finds the entry for a host written in a component (or a component's url host), case-insensitive.
func (c Config) MachineFor(host string) (Machine, bool) {
	if host == "" {
		return Machine{}, false
	}
	if m, ok := c.Machines[host]; ok {
		return m, true
	}
	for k, m := range c.Machines {
		if strings.EqualFold(k, host) {
			return m, true
		}
	}
	return Machine{}, false
}

// NetworkOf is the home network an address is on: the machine entry's network when it has one, else the first
// network in machines or home.networks that contains it (when it is an IP address). Empty: not known.
func (c Config) NetworkOf(host string) string {
	if m, ok := c.MachineFor(host); ok && m.Network != "" {
		return m.Network
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return ""
	}
	var nets []string
	for _, k := range sortedKeys(c.Machines) {
		if n := c.Machines[k].Network; n != "" {
			nets = append(nets, n)
		}
	}
	if c.Home != nil {
		nets = append(nets, c.Home.Networks...)
	}
	for _, n := range nets {
		if p, err := netip.ParsePrefix(n); err == nil && p.Contains(a.Unmap()) {
			return p.Masked().String()
		}
	}
	return ""
}

func sortedKeys(m map[string]Machine) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (c Config) validateMachines() []string {
	var errs []string
	for _, host := range sortedKeys(c.Machines) {
		m := c.Machines[host]
		bad := func(f string, a ...any) { errs = append(errs, "machines."+host+": "+fmt.Sprintf(f, a...)) }
		if strings.TrimSpace(host) == "" || host == "local" {
			errs = append(errs, "machines: each entry is named by the host written in the components that run there (this machine needs none)")
			continue
		}
		if m.Platform != "" && platformName[m.Platform] == "" {
			bad("platform %q isn't one of %s", m.Platform, strings.Join(Platforms, ", "))
		}
		switch m.Arch {
		case "", "amd64", "arm64", "arm":
		default:
			bad("arch %q isn't one of amd64, arm64, arm", m.Arch)
		}
		switch m.GPU {
		case "", "none", "intel-amd", "nvidia":
		default:
			bad("gpu %q isn't one of none, intel-amd, nvidia", m.GPU)
		}
		if m.Cores < 0 || m.RAMMB < 0 || m.PUID < 0 || m.PGID < 0 {
			bad("cores, ram_mb, puid and pgid can't be negative")
		}
		for _, d := range [][2]string{{"data_dir", m.DataDir}, {"media_dir", m.MediaDir}} {
			if p := d[1]; p != "" && !strings.HasPrefix(p, "/") && !(len(p) > 2 && p[1] == ':') {
				bad("%s must be an absolute path", d[0])
			}
		}
		if m.Network != "" {
			if _, err := netip.ParsePrefix(m.Network); err != nil {
				bad("network must be like 192.168.20.0/24")
			}
		}
		errs = append(errs, validateShares("machines."+host+": ", m.Shares)...)
		if len(m.Shares) > 0 && !m.Paired() {
			bad("shares on another machine are set up through its agent: pair it first (hemb machine pair %s <code>)", host)
		}
		if a := m.Agent; a != nil {
			if a.Port <= 0 || a.Port > 65535 || !strings.HasPrefix(a.Fingerprint, "sha256:") {
				bad("agent needs a port and the sha256: fingerprint from pairing (pair again: hemb machine pair %s <code>)", host)
			}
			if m.Appliance() {
				bad("Home Assistant OS can't run the HEMB agent: HEMB connects to it instead")
			}
		}
	}
	return errs
}
