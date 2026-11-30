package config

import (
	"fmt"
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
