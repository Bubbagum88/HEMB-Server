package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/scan"
)

// The finder's surroundings, replaced in tests.
var (
	findAgent  = agent.Find
	agentFacts = func(ctx context.Context, cfg config.Config, host string) error {
		c, err := agent.For(cfg, host)
		if err != nil {
			return err
		}
		_, err = c.Facts(ctx)
		return err
	}
)

// machineFind is hemb machine find <host> [network...]: a paired machine that no longer answers at its address is
// looked for by its agent's certificate on the listed networks (and only there), and HEMB's notes move to the
// address it answers at now.
func machineFind(path, host string, extra []string, out io.Writer) error {
	cfg, err := config.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no config at %s yet: run hemb setup", path)
	} else if err != nil {
		return err
	}
	key := ""
	for k := range cfg.Machines {
		if strings.EqualFold(k, host) {
			key = k
		}
	}
	m, ok := cfg.Machines[key]
	if !ok || !m.Paired() {
		return fmt.Errorf("%s isn't a paired machine: HEMB finds a machine again by its agent's certificate, which it learns when pairing (hemb machine pair)", host)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c, cancelOne := context.WithTimeout(ctx, 5*time.Second)
	err = agentFacts(c, cfg, key)
	cancelOne()
	if err == nil {
		fmt.Fprintf(out, "%s still answers at %s: nothing to change.\n", m.Label(key), key)
		return nil
	}

	var nets []string
	if cfg.Home != nil {
		nets = append(nets, cfg.Home.Networks...)
	}
	if m.Network != "" {
		nets = append(nets, m.Network)
	}
	nets = append(nets, extra...)
	if len(nets) == 0 {
		return fmt.Errorf("which network should I look on? HEMB only looks where you say: hemb machine find %s 192.168.1.0/24, or list your networks with hemb setup", host)
	}
	var addrs []netip.Addr
	seen := map[netip.Prefix]bool{}
	var looked []string
	for _, n := range nets {
		p, err := netip.ParsePrefix(n)
		if err != nil {
			return fmt.Errorf("%q isn't a network like 192.168.1.0/24", n)
		}
		if p = p.Masked(); seen[p] {
			continue
		}
		seen[p] = true
		hs, err := scan.Hosts(p)
		if err != nil {
			return err
		}
		addrs = append(addrs, hs...)
		looked = append(looked, p.String())
	}
	fmt.Fprintf(out, "%s doesn't answer at %s (%v). Looking for its agent on %s ...\n", m.Label(key), key, err, strings.Join(looked, ", "))
	found := findAgent(ctx, addrs, m.Agent.Port, m.Agent.Fingerprint)
	if found == "" {
		return fmt.Errorf("its agent didn't answer anywhere on %s: is the machine on, and hemb agent running there? (if it was reinstalled, pair it again)", strings.Join(looked, ", "))
	}
	if strings.EqualFold(found, key) {
		fmt.Fprintf(out, "It answers at %s again.\n", key)
		return nil
	}
	left, err := cfg.MoveMachine(key, found)
	if err != nil {
		return err
	}
	if err := cfg.Save(path); err != nil {
		return err
	}
	apps := 0
	for _, in := range cfg.Components {
		if strings.EqualFold(in.Host, found) {
			apps++
		}
	}
	fmt.Fprintf(out, "Found it at %s (same agent certificate). Moved HEMB's notes for it and its %d app(s) there.\n", found, apps)
	if len(left) > 0 {
		fmt.Fprintf(out, "These settings still name %s; check them: %s\n", key, strings.Join(left, ", "))
	}
	fmt.Fprintln(out, "Run hemb apply so the links between apps use the new address. To keep the address from changing, reserve it for this machine in your router (DHCP reservation).")
	return nil
}
