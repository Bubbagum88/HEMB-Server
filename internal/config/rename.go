package config

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// MoveMachine records that the machine known as from now answers at to (its address changed, say after DHCP gave it
// a new one): its machines entry, the apps on it, and the keys kept for it beside the config (its agent's key and
// its shares' logins) move to the new address. Nothing on that machine changes. It returns what else in the config
// still names the old address, for the person to check: HEMB doesn't guess what other settings mean.
func (c *Config) MoveMachine(from, to string) (left []string, err error) {
	key := from
	for k := range c.Machines {
		if strings.EqualFold(k, from) {
			key = k
		}
	}
	if m, ok := c.Machines[key]; ok {
		delete(c.Machines, key)
		c.Machines[to] = m
	}
	for i := range c.Components {
		if strings.EqualFold(c.Components[i].Host, from) {
			c.Components[i].Host = to
		}
	}
	// secrets/machine-<host>.<option>: the agent's key, and machine-<host>.share-<at>.<username|password>
	oldPrefix, newPrefix := "machine-"+strings.ToLower(from)+".", "machine-"+strings.ToLower(to)+"."
	dir := filepath.Dir(c.SecretPath("x", "y"))
	if ents, err := os.ReadDir(dir); err == nil {
		for _, e := range ents {
			if !strings.HasPrefix(e.Name(), oldPrefix) || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				return nil, err
			}
			rest := strings.TrimPrefix(e.Name(), oldPrefix)
			comp, opt := newPrefix[:len(newPrefix)-1], rest
			if i := strings.LastIndex(rest, "."); i > 0 { // a share's login: machine-<host>.share-x.username
				comp, opt = newPrefix+rest[:i], rest[i+1:]
			}
			if err := c.SetSecret(comp, opt, strings.TrimSpace(string(b))); err != nil {
				return nil, err
			}
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	if c.ServerIP == from {
		left = append(left, "server_ip")
	}
	for _, in := range c.Components {
		if strings.Contains(in.URL, from) {
			left = append(left, "components."+in.ID+".url")
		}
		for k, v := range in.Vars {
			if strings.Contains(v, from) {
				left = append(left, "components."+in.ID+".vars."+k)
			}
		}
	}
	if strings.Contains(c.HA.URL, from) {
		left = append(left, "ha.url")
	}
	sort.Strings(left)
	return left, nil
}
