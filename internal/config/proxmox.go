package config

import (
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
)

// Proxmox is how HEMB reaches a Proxmox VE host or cluster, and what the person told it about each node that the
// API can't tell (docs/proxmox.md). The token's secret is kept beside the config (ProxmoxSecret), never here.
type Proxmox struct {
	URL         string `json:"url"`         // https://192.168.1.50:8006
	TokenID     string `json:"token_id"`    // hemb@pve!hemb
	Fingerprint string `json:"fingerprint"` // the node's certificate, confirmed by the person at connect
	// Nodes are the person's answers per node, by node name.
	Nodes map[string]ProxmoxNode `json:"nodes,omitempty"`
	// InGuests: apps HEMB installs go into the planned guests on the cluster (made by hemb proxmox apply, or by the
	// web page's Install), not onto the machine HEMB runs on. The wizard sets it when the person chooses the cluster.
	InGuests bool `json:"in_guests,omitempty"`
	// Grouping is how the planner puts apps into guests: purpose (the default: one guest each for home, voice,
	// media and files), one (a single guest for everything) or each (one guest per app).
	Grouping string `json:"grouping,omitempty"`
	// Guests are the person's changes to the proposed guests, by guest name. Only what they chose is kept;
	// everything else is worked out again on every plan, from the node the guest is on.
	Guests map[string]ProxmoxGuest `json:"guests,omitempty"`
}

// ProxmoxGuest is what the person changed about one guest in the plan. Zero values mean "let the planner decide".
type ProxmoxGuest struct {
	Node    string   `json:"node,omitempty"`
	Kind    string   `json:"kind,omitempty"` // lxc or vm
	Cores   int      `json:"cores,omitempty"`
	RAMMB   int      `json:"ram_mb,omitempty"`
	DiskGB  int      `json:"disk_gb,omitempty"`
	Storage string   `json:"storage,omitempty"` // a storage ID on its node
	Bridge  string   `json:"bridge,omitempty"`
	Address string   `json:"address,omitempty"` // 192.168.1.56/24, or dhcp
	Apps    []string `json:"apps,omitempty"`    // apps moved into this guest from wherever the planner put them
	Skip    bool     `json:"skip,omitempty"`    // don't make this guest (its apps stay where they are)
}

// ProxmoxGroupings are the values of grouping.
var ProxmoxGroupings = []string{"purpose", "one", "each"}

// SetProxmoxGuest sets one change to a guest from key=value; an empty value removes it. apps takes a comma-separated
// list; +id adds one app and -id takes it out again.
func (p *Proxmox) SetProxmoxGuest(guest, key, value string) error {
	if p.Guests == nil {
		p.Guests = map[string]ProxmoxGuest{}
	}
	g := p.Guests[guest]
	num := func(what string) (int, error) {
		if value == "" {
			return 0, nil
		}
		v, err := strconv.Atoi(value)
		if err != nil || v <= 0 {
			return 0, fmt.Errorf("%s is a whole number above 0, not %q", what, value)
		}
		return v, nil
	}
	var err error
	switch key {
	case "node":
		g.Node = value
	case "kind":
		if value != "" && value != "lxc" && value != "vm" {
			return fmt.Errorf("kind is lxc or vm, not %q", value)
		}
		g.Kind = value
	case "cores":
		g.Cores, err = num("cores")
	case "ram_mb":
		g.RAMMB, err = num("ram_mb")
	case "disk_gb":
		g.DiskGB, err = num("disk_gb")
	case "storage":
		g.Storage = value
	case "bridge":
		g.Bridge = value
	case "address":
		if value != "" && value != "dhcp" {
			if _, perr := netip.ParsePrefix(value); perr != nil {
				return fmt.Errorf("address is like 192.168.1.56/24, or dhcp, not %q", value)
			}
		}
		g.Address = value
	case "apps":
		switch {
		case strings.HasPrefix(value, "+"):
			if id := value[1:]; !contains(g.Apps, id) {
				g.Apps = append(g.Apps, id)
			}
		case strings.HasPrefix(value, "-"):
			var keep []string
			for _, a := range g.Apps {
				if a != value[1:] {
					keep = append(keep, a)
				}
			}
			g.Apps = keep
		default:
			g.Apps = nil
			for _, a := range strings.Split(value, ",") {
				if a = strings.TrimSpace(a); a != "" {
					g.Apps = append(g.Apps, a)
				}
			}
		}
	case "skip":
		switch strings.ToLower(value) {
		case "", "no", "false":
			g.Skip = false
		case "yes", "true":
			g.Skip = true
		default:
			return fmt.Errorf("skip is yes or no, not %q", value)
		}
	default:
		return fmt.Errorf("unknown key %q (node, kind, cores, ram_mb, disk_gb, storage, bridge, address, apps, skip)", key)
	}
	if err != nil {
		return err
	}
	if g.Node == "" && g.Kind == "" && g.Cores == 0 && g.RAMMB == 0 && g.DiskGB == 0 && g.Storage == "" &&
		g.Bridge == "" && g.Address == "" && len(g.Apps) == 0 && !g.Skip {
		delete(p.Guests, guest)
	} else {
		p.Guests[guest] = g
	}
	return nil
}

// ProxmoxNode is what the Proxmox API can't tell about a node.
type ProxmoxNode struct {
	// LinkMbps is the node's network speed (100, 1000, 2500...); 0 = not asked yet.
	LinkMbps int `json:"link_mbps,omitempty"`
	// Battery: nil = not asked yet; false = it stops on every power cut (an old laptop without a battery, a
	// desktop without a UPS).
	Battery *bool `json:"battery,omitempty"`
	// PowerOn is how to turn it back on after a power cut (same meaning as machines.<host>.power_on).
	PowerOn string `json:"power_on,omitempty"`
	// Role is the person's own preference: main (important guests go here), spare, or test (nothing important).
	Role string `json:"role,omitempty"`
	// AddressPool is the addresses guests on this node may take, outside the router's DHCP range, like
	// 192.168.1.52-192.168.1.63; empty = guests get their address from DHCP.
	AddressPool string `json:"address_pool,omitempty"`
}

// ProxmoxRoles a node can have.
var ProxmoxRoles = []string{"main", "spare", "test"}

// ProxmoxSecret is the API token's secret (secrets/proxmox.token).
func (c Config) ProxmoxSecret() string {
	v, _ := c.Secret("proxmox", "token")
	return v
}

// SetProxmoxSecret keeps it beside the config, mode 0600.
func (c Config) SetProxmoxSecret(v string) error { return c.SetSecret("proxmox", "token", v) }

// SetProxmoxNode sets one answer about a node from key=value; an empty value removes it.
func (p *Proxmox) SetProxmoxNode(node, key, value string) error {
	if p.Nodes == nil {
		p.Nodes = map[string]ProxmoxNode{}
	}
	n := p.Nodes[node]
	switch key {
	case "link_mbps":
		if value == "" {
			n.LinkMbps = 0
			break
		}
		v, err := strconv.Atoi(strings.TrimSuffix(strings.ToLower(value), "mbps"))
		if err != nil || v <= 0 {
			return fmt.Errorf("link_mbps is the network speed in Mb/s, like 100 or 1000, not %q", value)
		}
		n.LinkMbps = v
	case "battery":
		switch strings.ToLower(value) {
		case "":
			n.Battery = nil
		case "yes", "true", "y", "1", "ups":
			t := true
			n.Battery = &t
		case "no", "false", "n", "0":
			f := false
			n.Battery = &f
		default:
			return fmt.Errorf("battery is yes or no, not %q", value)
		}
	case "power_on":
		n.PowerOn = value
	case "role":
		if value != "" && !contains(ProxmoxRoles, value) {
			return fmt.Errorf("role is one of %s, not %q", strings.Join(ProxmoxRoles, ", "), value)
		}
		n.Role = value
	case "address_pool":
		n.AddressPool = value
	default:
		return fmt.Errorf("unknown key %q (link_mbps, battery, power_on, role, address_pool)", key)
	}
	if n == (ProxmoxNode{}) {
		delete(p.Nodes, node)
	} else {
		p.Nodes[node] = n
	}
	return nil
}

// NodeNames in order.
func (p Proxmox) NodeNames() []string {
	var s []string
	for k := range p.Nodes {
		s = append(s, k)
	}
	sort.Strings(s)
	return s
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
