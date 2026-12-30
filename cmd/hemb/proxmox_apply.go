package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/journal"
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
	state := paths.State(cfg.Path())
	for _, n := range names {
		if _, ok := p.Guest(n); !ok {
			return fmt.Errorf("no planned guest %s (hemb proxmox plan)", n)
		}
	}
	for _, g := range p.Guests {
		if len(names) > 0 && !slices.Contains(names, g.Name) {
			continue
		}
		if done := proxmox.PairedGuest(cfg, g.Name); done != "" && g.Exists != nil && !proxmox.Unfinished(state, g.Name) {
			fmt.Fprintf(out, "%s: already made and paired (%s)\n", g.Name, done)
			continue
		}
		if why, waits := proxmox.WaitsForNode(f, g); waits {
			fmt.Fprintf(out, "%s: %s\n", g.Name, why)
			continue
		}
		todo = append(todo, g)
	}
	if len(todo) == 0 {
		fmt.Fprintln(out, "Nothing to make.")
		if dry {
			return nil
		}
		if err := ga.shares(&cfg); err != nil {
			return err
		}
		if err := ga.sticks(&cfg); err != nil {
			return err
		}
		if err := ga.graphics(&cfg, cat); err != nil {
			return err
		}
		return ga.backups(cfg)
	}
	var blocked []string
	containers := false
	for _, g := range todo {
		switch {
		case g.Blocked():
			blocked = append(blocked, g.Name)
		case g.Kind == "vm" && g.Image == nil:
			blocked = append(blocked, g.Name+" (a VM: HEMB makes those only for apps that come as a whole system, like Home Assistant OS)")
		}
		containers = containers || g.Kind != "vm"
	}
	if len(blocked) > 0 {
		return fmt.Errorf("can't make %s as planned: see hemb proxmox plan, change it with hemb proxmox set, or name the other guests", strings.Join(blocked, ", "))
	}
	if !f.CanCreate && !dry {
		return errors.New("the Proxmox token can read but not create guests. On a node: pveum acl modify / --users hemb@pve --roles PVEAdmin (or PVEVMAdmin plus PVEDatastoreUser), then try again")
	}
	if !dry && containers && (runtime.GOOS != "linux" || runtime.GOARCH != "amd64") {
		return fmt.Errorf("this HEMB is built for %s/%s and is copied into each guest as its agent; run hemb proxmox apply from the Linux amd64 build", runtime.GOOS, runtime.GOARCH)
	}

	fmt.Fprintln(out, "HEMB will make:")
	for _, g := range todo {
		what := "create"
		if g.Exists != nil {
			what = fmt.Sprintf("compare with %s %d", map[bool]string{true: "VM", false: "CT"}[g.Kind == "vm"], g.Exists.ID)
		}
		fmt.Fprintf(out, "  %s: %s, %s on %s, %d cores, %d MB, %d GB on %s, %s %s; apps: %s\n", g.Name, what, strings.ToUpper(g.Kind), g.Node,
			g.Cores, g.RAMMB, g.DiskGB, g.Storage, g.Bridge, g.Address, strings.Join(g.Apps, ", "))
	}
	if dry {
		for _, g := range todo {
			if g.Exists == nil && g.Kind == "vm" {
				fmt.Fprintf(out, "\n%s: POST /nodes/%s/qemu %s\n", g.Name, g.Node, proxmox.VMSpec{Plan: g, Image: g.Templates + ":import/<newest " + g.Image.Name + ">"}.Form().Encode())
			} else if g.Exists == nil {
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

	if err := os.MkdirAll(state, 0o700); err != nil {
		return err
	}
	jr := startJournal(cfg.Path(), journal.Cluster, nil, nil) // hemb resume makes the rest after a cut
	defer jr.Finish(false)
	var failed []string
	for _, g := range todo {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		mk := proxmox.Maker{Client: ga.client, Run: ga.run, Binary: ga.binary, Pair: pairAgentWith, Version: version,
			SSHWait: ga.sshWait, SSHPort: ga.sshPort, Log: func(guest, msg string) {
				fmt.Fprintf(out, "%s: %s\n", guest, msg)
				jr.Step(journal.Step{Component: guest, Label: msg, Status: "done"})
			}, NeedsYou: func(guest, msg string) { fmt.Fprintf(out, "needs you  %s: %s\n", guest, msg) }}
		err := mk.Make(ctx, &cfg, g, state)
		cancel()
		if err != nil {
			jr.Step(journal.Step{Component: g.Name, Label: "make the guest", Status: "failed", Detail: err.Error()})
			fmt.Fprintf(out, "%s: %v\n", g.Name, err)
			failed = append(failed, g.Name)
			continue
		}
		if err := cfg.Save(cfg.Path()); err != nil {
			return err
		}
	}
	if err := ga.shares(&cfg); err != nil {
		return err
	}
	if err := ga.sticks(&cfg); err != nil {
		return err
	}
	if err := ga.graphics(&cfg, cat); err != nil {
		return err
	}
	if err := ga.backups(cfg); err != nil {
		return err
	}
	if len(failed) > 0 {
		return fmt.Errorf("%s not finished: fix what it says and run hemb proxmox apply again (each step checks first)", strings.Join(failed, ", "))
	}
	fmt.Fprintln(out, "Next: sudo hemb apply installs the apps in their guests.")
	return nil
}

// shares sets up the NAS folders and node drives for the guests (hemb share add --proxmox, the wizard's Storage
// step): storage on every node or the drive on its node, then the folder in each guest HEMB made.
func (ga guestApply) shares(cfg *config.Config) error {
	if cfg.Proxmox == nil || len(cfg.Proxmox.Shares)+len(cfg.Proxmox.Drives) == 0 {
		return nil
	}
	out := ga.out
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	mk := proxmox.Maker{Client: ga.client, Log: func(guest, msg string) { fmt.Fprintf(out, "%s: %s\n", guest, msg) }}
	manual, err := mk.Shares(ctx, cfg)
	if err == nil {
		var more []string
		more, err = mk.Drives(ctx, cfg)
		manual = append(manual, more...)
	}
	if serr := cfg.Save(cfg.Path()); serr != nil && err == nil {
		err = serr
	}
	for _, m := range manual {
		fmt.Fprintf(out, "needs you  %s\n", m)
	}
	if err != nil {
		return fmt.Errorf("shares: %w", err)
	}
	if len(manual) > 0 {
		fmt.Fprintln(out, "Then run hemb proxmox apply again: it checks that each guest has its folder.")
	}
	return nil
}

// graphics lends the nodes' graphics to the containers whose apps are set to use them (their gpu option).
func (ga guestApply) graphics(cfg *config.Config, cat *catalog.Catalog) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	mk := proxmox.Maker{Client: ga.client, Log: func(guest, msg string) { fmt.Fprintf(ga.out, "%s: %s\n", guest, msg) }}
	manual, err := mk.Graphics(ctx, cfg, cat)
	if serr := cfg.Save(cfg.Path()); serr != nil && err == nil {
		err = serr
	}
	for _, m := range manual {
		fmt.Fprintf(ga.out, "needs you  %s\n", m)
	}
	if err != nil {
		return fmt.Errorf("graphics: %w", err)
	}
	return nil
}
