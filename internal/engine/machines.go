package engine

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

// A Place is one machine and the components on it, for "which app runs where" (hemb plan, the dashboard).
type Place struct {
	Host    string // the host written in the components; "" for this machine
	Local   bool
	Machine config.Machine // what the family told HEMB about it (empty for this machine: HEMB reads it)
	Network string         // the home network it is on, when known
	Nodes   []*Node
}

// Label names the machine for people.
func (pl Place) Label() string {
	if pl.Local {
		return "this machine"
	}
	return pl.Machine.Label(pl.Host)
}

// Places groups the plan's components by the machine they run on: this machine first, then the others by host.
func (p *Plan) Places() []Place {
	local := Place{Local: true, Network: p.Cfg.NetworkOf(p.Cfg.ServerIP)}
	by := map[string]*Place{}
	var hosts []string
	for _, n := range p.Nodes {
		if n.Instance.Local() {
			local.Nodes = append(local.Nodes, n)
			continue
		}
		key := strings.ToLower(n.Host)
		pl := by[key]
		if pl == nil {
			m, _ := p.Cfg.MachineFor(n.Host)
			pl = &Place{Host: n.Host, Machine: m, Network: p.Cfg.NetworkOf(n.Host)}
			by[key] = pl
			hosts = append(hosts, key)
		}
		pl.Nodes = append(pl.Nodes, n)
	}
	sort.Strings(hosts)
	out := []Place{local}
	for _, h := range hosts {
		out = append(out, *by[h])
	}
	return out
}

// CrossMachine: the route's two ends run on different machines.
func (r Route) CrossMachine() bool {
	if r.Provider == nil {
		return false
	}
	c, pr := r.Consumer, r.Provider
	if c.Instance.Local() && pr.Instance.Local() {
		return false
	}
	return !strings.EqualFold(c.Host, pr.Host)
}

// machineWarnings: what HEMB can tell from the machines section without reaching the machines.
func machineWarnings(p *Plan) []string {
	var w []string
	cfg := p.Cfg
	used := map[string]bool{strings.ToLower(hostOf(cfg.HA.URL)): true}
	for _, n := range p.Nodes {
		if !n.Instance.Local() {
			used[strings.ToLower(n.Host)] = true
			used[strings.ToLower(n.Instance.Host)] = true
		}
	}
	keys := make([]string, 0, len(cfg.Machines))
	for k := range cfg.Machines {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		m := cfg.Machines[k]
		if !used[strings.ToLower(k)] && m.MediaDir == "" { // a machine that only holds the media runs no app
			w = append(w, fmt.Sprintf("machines.%s: no component runs there (is a component's host spelled differently?)", k))
		}
		if m.MediaDir != "" && (m.PUID > 0 || m.PGID > 0) && (m.PUID != cfg.PUID || m.PGID != cfg.PGID) {
			w = append(w, fmt.Sprintf("the media on %s belongs to %d:%d, but the apps on this machine run as %d:%d: apps that share one library need the same user and group numbers, or one of them can't read or change what the other made", m.Label(k), m.PUID, m.PGID, cfg.PUID, cfg.PGID))
		}
	}
	seen := map[string]bool{}
	for _, r := range p.Routes {
		if !r.CrossMachine() {
			continue
		}
		from, to := netOf(cfg, r.Consumer), netOf(cfg, r.Provider)
		if from == "" || to == "" || from == to {
			continue
		}
		key := r.Consumer.Component.ID + ">" + r.Provider.Component.ID
		if seen[key] {
			continue
		}
		seen[key] = true
		w = append(w, fmt.Sprintf("%s (on %s) reaches %s on another network (%s): your router or firewall must let %s through to port %d, and discovery (Cast, DLNA, mDNS) won't cross between them", r.Consumer.Component.Name, from, r.Provider.Component.Name, to, r.Provider.Host, r.Endpoint.Port))
	}
	return w
}

func netOf(cfg config.Config, n *Node) string {
	if n.Instance.Local() {
		return cfg.NetworkOf(cfg.ServerIP)
	}
	return cfg.NetworkOf(n.Host)
}
