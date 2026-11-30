package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/paths"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
)

// guestApply is what hemb proxmox apply needs from the outside world; tests replace the SSH client and the binary.
type guestApply struct {
	client  *proxmox.Client
	run     proxmox.Runner
	binary  string
	sshWait time.Duration
	sshPort string
	out     io.Writer
}

// proxmoxApply creates the planned guests (all, or the ones named), puts HEMB's agent in each, pairs with it and moves
// the guest's apps there. One HEMB does it all: nothing else is installed on the nodes.
func proxmoxApply(cfg config.Config, names []string, dry, yes bool, in *bufio.Reader, out io.Writer) error {
	c, err := proxmoxClient(cfg)
	if err != nil {
		return err
	}
	f, err := readFacts(cfg)
	if err != nil {
		return err
	}
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	ga := guestApply{client: c, run: proxmox.SSH, binary: bin, out: out}
	return ga.apply(cfg, f, cat, names, dry, yes, in)
}

func (ga guestApply) apply(cfg config.Config, f proxmox.Facts, cat *catalog.Catalog, names []string, dry, yes bool, in *bufio.Reader) error {
	out := ga.out
	p, err := planWith(cfg, f, cat)
	if err != nil {
		return err
	}
	var todo []proxmox.GuestPlan
	for _, n := range names {
		if _, ok := p.Guest(n); !ok {
			return fmt.Errorf("no planned guest %s (hemb proxmox plan)", n)
		}
	}
	for _, g := range p.Guests {
		if len(names) > 0 && !slices.Contains(names, g.Name) {
			continue
		}
		if done := pairedGuest(cfg, g.Name); done != "" && g.Exists != nil {
			fmt.Fprintf(out, "%s: already made and paired (%s)\n", g.Name, done)
			continue
		}
		todo = append(todo, g)
	}
	if len(todo) == 0 {
		fmt.Fprintln(out, "Nothing to make.")
		return nil
	}
	var blocked []string
	for _, g := range todo {
		switch {
		case g.Blocked():
			blocked = append(blocked, g.Name)
		case g.Kind == "vm":
			blocked = append(blocked, g.Name+" (a VM: HEMB makes only LXC containers so far)")
		}
	}
	if len(blocked) > 0 {
		return fmt.Errorf("can't make %s as planned: see hemb proxmox plan, change it with hemb proxmox set, or name the other guests", strings.Join(blocked, ", "))
	}
	if !f.CanCreate && !dry {
		return errors.New("the Proxmox token can read but not create guests. On a node: pveum acl modify / --users hemb@pve --roles PVEAdmin (or PVEVMAdmin plus PVEDatastoreUser), then try again")
	}
	if !dry && (runtime.GOOS != "linux" || runtime.GOARCH != "amd64") {
		return fmt.Errorf("this HEMB is built for %s/%s and is copied into each guest as its agent; run hemb proxmox apply from the Linux amd64 build", runtime.GOOS, runtime.GOARCH)
	}

	fmt.Fprintln(out, "HEMB will make:")
	for _, g := range todo {
		what := "create"
		if g.Exists != nil {
			what = fmt.Sprintf("compare with CT %d", g.Exists.ID)
		}
		fmt.Fprintf(out, "  %s: %s, LXC on %s, %d cores, %d MB, %d GB on %s, %s %s; apps: %s\n", g.Name, what, g.Node,
			g.Cores, g.RAMMB, g.DiskGB, g.Storage, g.Bridge, g.Address, strings.Join(g.Apps, ", "))
	}
	if dry {
		for _, g := range todo {
			if g.Exists == nil {
				fmt.Fprintf(out, "\n%s: POST /nodes/%s/lxc %s\n", g.Name, g.Node, proxmox.LXCSpec{ID: 0, Template: g.Templates + ":vztmpl/<newest debian>", Plan: g, SSHKey: "<one-time key>"}.Form().Encode())
			}
		}
		fmt.Fprintln(out, "\nDry run: nothing was made.")
		return nil
	}
	if !yes {
		if a := ask(in, "Make them now? [y/n] ", "y", "yes", "n", "no"); a[0] != 'y' {
			return errors.New("nothing was made")
		}
	}

	state := paths.State(cfg.Path())
	if err := os.MkdirAll(state, 0o700); err != nil {
		return err
	}
	var failed []string
	for _, g := range todo {
		if err := ga.makeGuest(&cfg, f, g, state); err != nil {
			fmt.Fprintf(out, "%s: %v\n", g.Name, err)
			failed = append(failed, g.Name)
			continue
		}
		if err := cfg.Save(cfg.Path()); err != nil {
			return err
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%s not finished: fix what it says and run hemb proxmox apply again (each step checks first)", strings.Join(failed, ", "))
	}
	fmt.Fprintln(out, "Next: sudo hemb apply installs the apps in their guests.")
	return nil
}

// pairedGuest is the machine HEMB made for that guest and paired with ("" when none).
func pairedGuest(cfg config.Config, guest string) string {
	for k, m := range cfg.Machines {
		if m.ProxmoxGuest == guest && m.Paired() {
			return k
		}
	}
	return ""
}

func (ga guestApply) makeGuest(cfg *config.Config, f proxmox.Facts, g proxmox.GuestPlan, state string) error {
	out := ga.out
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	if g.Exists != nil {
		// made before: bring the safe settings in line, and pair if that didn't happen
		if g.Exists.Node != g.Node {
			return fmt.Errorf("it already exists on %s, not %s: move it in Proxmox (Migrate), or plan it on %s", g.Exists.Node, g.Node, g.Exists.Node)
		}
		lc, err := ga.client.LXCConfig(ctx, g.Node, g.Exists.ID)
		if err != nil {
			return err
		}
		if d := lc.Differences(g); len(d) > 0 {
			fmt.Fprintf(out, "%s: CT %d has %s; changing it\n", g.Name, g.Exists.ID, strings.Join(d, ", "))
			if err := ga.client.UpdateLXC(ctx, g.Node, g.Exists.ID, g); err != nil {
				return err
			}
		}
		if pairedGuest(*cfg, g.Name) == "" {
			return fmt.Errorf("CT %d exists but its agent isn't paired. In its Console in Proxmox run: sudo hemb agent code, then here: hemb machine pair <its address> <code>", g.Exists.ID)
		}
		return nil
	}

	key, err := proxmox.NewOneTimeKey("hemb-setup-" + g.Name)
	if err != nil {
		return err
	}
	keyFile := filepath.Join(state, "proxmox-setup-"+g.Name+".key")
	if err := os.WriteFile(keyFile, key.Private, 0o600); err != nil {
		return err
	}
	defer os.Remove(keyFile)

	fmt.Fprintf(out, "%s: getting the LXC template on %s\n", g.Name, g.Node)
	tmpl, err := ga.client.EnsureTemplate(ctx, g.Node, g.Templates)
	if err != nil {
		return err
	}
	id, err := ga.client.NextID(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: creating CT %d on %s\n", g.Name, id, g.Node)
	spec := proxmox.LXCSpec{ID: id, Template: tmpl, Plan: g, SSHKey: key.Public}
	if err := ga.client.CreateLXC(ctx, spec); err != nil {
		// Proxmox lets only root@pam set some feature flags (keyctl): an API token gets nesting alone
		if !strings.Contains(strings.ToLower(err.Error()), "feature") || !slices.Contains(g.Features, "keyctl=1") {
			return err
		}
		spec.Plan.Features = slices.DeleteFunc(slices.Clone(g.Features), func(s string) bool { return s == "keyctl=1" })
		if err := ga.client.CreateLXC(ctx, spec); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s: Proxmox allows only root to turn on keyctl, so CT %d has nesting only. Docker usually runs fine; if it fails with keyring errors, run on %s: pct set %d --features nesting=1,keyctl=1\n", g.Name, id, g.Node, id)
	}
	addr, err := ga.client.LXCAddress(ctx, g.Node, id)
	if err != nil {
		return err
	}
	host := addr.String()
	b := proxmox.Bootstrap{Addr: host, KeyFile: keyFile, KnownHosts: filepath.Join(state, "proxmox_known_hosts"),
		Binary: ga.binary, Run: ga.run, Wait: ga.sshWait, Port: ga.sshPort,
		Log: func(s string) { fmt.Fprintf(out, "%s: %s\n", g.Name, s) }}
	code, err := b.Do(ctx)
	if err != nil {
		return err
	}
	if cfg.Machines == nil {
		cfg.Machines = map[string]config.Machine{}
	}
	m := cfg.Machines[host]
	m.Name, m.Platform, m.ProxmoxGuest = g.Name, "linux", g.Name
	cfg.Machines[host] = m
	m, _, err = pairAgent(ctx, cfg, host, host, config.DefaultAgentPort, code)
	if err != nil {
		return fmt.Errorf("pairing with its agent: %w", err)
	}
	if err := b.RemoveKey(ctx, key.Public); err != nil {
		fmt.Fprintf(out, "%s: couldn't take the one-time key out (%v): remove the hemb-setup line from /root/.ssh/authorized_keys in it\n", g.Name, err)
	}
	var moved []string
	for i, inst := range cfg.Components {
		if inst.Install && inst.Local() && slices.Contains(g.Apps, inst.ID) {
			cfg.Components[i].Host = host
			moved = append(moved, inst.ID)
		}
	}
	fmt.Fprintf(out, "%s: ready at %s (CT %d on %s), paired: %s\n", g.Name, host, id, g.Node, m.Facts())
	if len(moved) > 0 {
		fmt.Fprintf(out, "%s: %s now install there; a copy already running on this machine keeps running until you stop it\n", g.Name, strings.Join(moved, ", "))
	}
	return nil
}
