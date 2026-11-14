package scan

import (
	"context"
	"net"
	"strconv"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

// Change is one difference between a config and what's running on the network.
type Change struct {
	Kind   string `json:"kind"` // found, added, moved, missing, reinstall, here, also
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Host   string `json:"host,omitempty"`
	Was    string `json:"was,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// Resolve turns a host name into addresses; tests swap it out.
var Resolve = func(host string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	addrs, _ := net.DefaultResolver.LookupHost(ctx, host)
	return append(addrs, host)
}

// Merge lays what the scan found over a config (an old mesh, the config already here, or an empty one):
// components it finds are added, ones that moved get their new address, and ones it can't find are
// reported missing (or, for ones HEMB installs, marked for reinstall by `hemb apply`).
func Merge(cfg config.Config, res Result) (config.Config, []Change) {
	cfg.Components = append([]config.Instance(nil), cfg.Components...) // never edit the caller's slice
	byID := map[string][]Found{}
	for _, f := range res.Found {
		if f.Sure {
			byID[f.ID] = append(byID[f.ID], f)
		}
	}
	var changes []Change
	inConfig := map[string]bool{}
	for i, in := range cfg.Components {
		inConfig[in.ID] = true
		found := byID[in.ID]
		if in.Local() {
			kind := "reinstall"
			for _, f := range found {
				if f.Local {
					kind = "here"
				}
			}
			if kind == "reinstall" && !in.Install {
				kind = "missing"
			}
			changes = append(changes, Change{Kind: kind, ID: in.ID, Host: "this machine"})
			continue
		}
		if len(found) == 0 {
			changes = append(changes, Change{Kind: "missing", ID: in.ID, Host: in.Host})
			continue
		}
		addrs := map[string]bool{}
		for _, a := range Resolve(in.Host) {
			addrs[a] = true
		}
		same := false
		for _, f := range found {
			same = same || addrs[f.Host]
		}
		if same {
			changes = append(changes, Change{Kind: "found", ID: in.ID, Host: in.Host, Detail: found[0].Detail})
			continue
		}
		cfg.Components[i].Host = found[0].Host
		changes = append(changes, Change{Kind: "moved", ID: in.ID, Host: found[0].Host, Was: in.Host, Detail: found[0].Detail})
	}
	for _, f := range res.Found {
		if !f.Sure || inConfig[f.ID] {
			continue
		}
		if len(byID[f.ID]) > 0 && byID[f.ID][0] != f {
			changes = append(changes, Change{Kind: "also", ID: f.ID, Name: f.Name, Host: f.Host, Detail: f.Detail})
			continue
		}
		in := config.Instance{ID: f.ID, Host: f.Host}
		if f.Local {
			in.Host = "local"
		}
		cfg.Components = append(cfg.Components, in)
		changes = append(changes, Change{Kind: "added", ID: f.ID, Name: f.Name, Host: f.Host, Detail: f.Detail})
	}
	for _, in := range cfg.Components {
		if in.ID != "home-assistant" {
			continue
		}
		host := in.Host
		if in.Local() {
			host = "localhost"
		}
		port := 8123
		for _, f := range byID["home-assistant"] {
			if f.Host == in.Host {
				port = f.Port
			}
		}
		cfg.HA.URL = "http://" + net.JoinHostPort(host, strconv.Itoa(port))
	}
	return cfg, changes
}
