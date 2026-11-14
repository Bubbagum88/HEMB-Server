// Package engine turns the config and the catalog into a plan: the components in this home, where each
// runs, and the routes between them (every need matched to a provider that speaks its protocol).
package engine

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

type Node struct {
	Instance  config.Instance
	Component catalog.Component
	Host      string // resolved address (this machine's IP for local ones)
}

// Route connects one consumer need to one provider endpoint.
type Route struct {
	Consumer   *Node
	Need       catalog.Need
	Provider   *Node            // nil: nothing in this home provides it yet
	Endpoint   catalog.Endpoint // the provider's endpoint used
	Candidates []string         // catalog components that could provide it (for "add a piece")
	Choices    []string         // providers in this home that could serve it
}

func (r Route) Name() string {
	p := "(missing)"
	if r.Provider != nil {
		p = r.Provider.Component.Name
	}
	return fmt.Sprintf("%s → %s %s (%s)", p, r.Consumer.Component.Name, r.Need.Kind, r.Need.Protocol)
}

type Plan struct {
	Cfg      config.Config
	Nodes    []*Node
	Routes   []Route
	Warnings []string
	Unknown  []string // component ids in the config that aren't in the catalog
}

func Build(cfg config.Config, cat *catalog.Catalog, sys sysinfo.Info) *Plan {
	p := &Plan{Cfg: cfg}
	for _, in := range cfg.Components {
		c, ok := cat.Get(in.ID)
		if !ok {
			p.Unknown = append(p.Unknown, in.ID)
			continue
		}
		host := in.Host
		if in.Local() {
			host = cfg.ServerIP
			if host == "" {
				host = "127.0.0.1"
			}
		}
		c.Provides = append([]catalog.Endpoint(nil), c.Provides...) // own copy: never change the shared catalog
		for i, e := range c.Provides {                              // a moved port applies everywhere this component is used
			if port, ok := in.Ports[e.Kind]; ok && port > 0 {
				c.Provides[i].Port = port
			}
		}
		p.Nodes = append(p.Nodes, &Node{Instance: in, Component: c, Host: host})
	}
	p.Warnings = append(p.Warnings, fit(p.Nodes, sys)...)
	for _, n := range p.Nodes {
		for _, need := range n.Component.Needs {
			r := Route{Consumer: n, Need: need}
			for _, cand := range cat.Providers(need.Kind, need.Protocol) {
				r.Candidates = append(r.Candidates, cand.ID)
			}
			var found []*Node
			for _, other := range p.Nodes {
				if other == n {
					continue
				}
				if ep, ok := endpoint(other.Component, need.Kind, need.Protocol); ok {
					_ = ep
					found = append(found, other)
					r.Choices = append(r.Choices, other.Component.ID)
				}
			}
			pick := n.Instance.Use[need.Kind]
			for _, f := range found {
				if pick == "" || f.Component.ID == pick {
					r.Provider = f
					r.Endpoint, _ = endpoint(f.Component, need.Kind, need.Protocol)
					break
				}
			}
			if pick != "" && r.Provider == nil {
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s: use.%s = %q, but that isn't in this home", n.Component.ID, need.Kind, pick))
			}
			if r.Provider == nil && !need.Optional {
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s needs %s (%s): add one of %s", n.Component.Name, need.Kind, need.Protocol, strings.Join(r.Candidates, ", ")))
			}
			if r.Provider != nil || !need.Optional {
				p.Routes = append(p.Routes, r)
			}
		}
	}
	sort.SliceStable(p.Routes, func(i, j int) bool { return p.Routes[i].Consumer.Component.ID < p.Routes[j].Consumer.Component.ID })
	return p
}

func endpoint(c catalog.Component, kind, protocol string) (catalog.Endpoint, bool) {
	for _, e := range c.Provides {
		if e.Kind == kind && e.Protocol == protocol {
			return e, true
		}
	}
	return catalog.Endpoint{}, false
}

// fit warns about components this machine can't run well.
func fit(nodes []*Node, sys sysinfo.Info) []string {
	var w []string
	ram := 600 // the system itself
	for _, n := range nodes {
		if !n.Instance.Install {
			continue
		}
		req := n.Component.Requires
		ram += req.RAMMB
		if req.X86V2 && !sys.X86V2() {
			w = append(w, fmt.Sprintf("%s needs a newer processor (x86-64-v2, about 2012 on) than this one", n.Component.Name))
		}
		if len(req.Arch) > 0 && !contains(req.Arch, sys.Arch) {
			w = append(w, fmt.Sprintf("%s has no build for %s (only %s)", n.Component.Name, sys.Arch, strings.Join(req.Arch, ", ")))
		}
	}
	if sys.RAMMB > 0 && ram > sys.RAMMB {
		w = append(w, fmt.Sprintf("the components installed here typically need about %d MB; this machine has %d MB", ram, sys.RAMMB))
	}
	return w
}

// Vars are the values {placeholders} in steps expand to, for one node (and its route's provider, if any).
func (p *Plan) Vars(n *Node, provider *Node, ep *catalog.Endpoint) map[string]string {
	c := p.Cfg
	v := map[string]string{
		"server_name": c.ServerName, "server_ip": c.ServerIP, "tz": c.TZ,
		"puid": strconv.Itoa(c.PUID), "pgid": strconv.Itoa(c.PGID),
		"data_dir": c.DataDir, "media_dir": c.MediaDir, "stack_dir": c.StackDir,
		"ha_url": c.HA.URL, "ha_host": hostOf(c.HA.URL),
	}
	for k, val := range c.Vars {
		v[k] = val
	}
	if n != nil {
		v["id"], v["host"] = n.Component.ID, n.Host
		if len(n.Component.Provides) > 0 && n.Component.Provides[0].Port > 0 {
			v["port"] = strconv.Itoa(n.Component.Provides[0].Port)
		}
		for k, val := range n.Instance.Vars {
			v[k] = val
		}
	}
	if provider != nil {
		v["provider.id"], v["provider.name"], v["provider.host"] = provider.Component.ID, provider.Component.Name, provider.Host
		if ep != nil {
			v["provider.port"] = strconv.Itoa(ep.Port)
			v["provider.path"] = ep.Path
		}
	}
	return v
}

// Expand replaces {name} with vars[name]; unknown names stay as they are (so they're visible).
func Expand(s string, vars map[string]string) string {
	if !strings.Contains(s, "{") {
		return s
	}
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '{')
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		j := strings.IndexByte(s[i:], '}')
		if j < 0 {
			b.WriteString(s)
			return b.String()
		}
		key := s[i+1 : i+j]
		if val, ok := vars[key]; ok && !strings.ContainsAny(key, " \n\t\"") {
			b.WriteString(s[:i])
			b.WriteString(val)
		} else {
			b.WriteString(s[:i+j+1])
		}
		s = s[i+j+1:]
	}
}

func hostOf(u string) string {
	pu, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return pu.Hostname()
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
