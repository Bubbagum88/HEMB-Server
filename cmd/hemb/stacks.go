package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
)

// cmdStacks lists the containers already on this machine, by Compose project; with --adopt it asks, program by program,
// whether HEMB should connect to them. Adopted programs go in the config with install off and their stack
// named, so apply never touches them.
func cmdStacks(path string, args []string) error {
	adopt := len(args) > 0 && args[0] == "--adopt"
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg = config.Default().WithPath(path)
	} else if err != nil {
		return err
	}
	list, err := stacks.ListAll(context.Background(), cat)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Println("No containers on this machine.")
		return nil
	}
	have := map[string]config.Instance{}
	for _, in := range cfg.Components {
		have[in.ID] = in
	}
	var offer []offerItem
	for _, p := range list {
		head := p.Name
		if p.Name == "" {
			head = "On its own, not in a Compose project"
		} else if p.HEMB {
			head += " (made by HEMB)"
		} else if p.Dir != "" {
			head += " (" + p.Dir + ")"
		}
		fmt.Println(head)
		for _, s := range p.Services {
			what := "not in the catalog"
			if s.Component != "" {
				in, known := have[s.Component]
				switch {
				case p.HEMB:
					what = s.CompName
				case known && in.InstallsHere():
					what = s.CompName + ": your config also installs one; two copies would clash (hemb options or remove it from hemb.json)"
				case known:
					what = s.CompName + ": already connected"
				default:
					what = s.CompName + ": HEMB can connect to it"
					offer = append(offer, offerItem{p, s})
				}
			}
			fmt.Printf("  %-18s %-40s %-8s %s\n", s.Name, s.Image, s.State, what)
		}
	}
	if !adopt {
		if len(offer) > 0 {
			fmt.Println("\nhemb stacks --adopt asks about each one. HEMB connects to them and never changes these stacks.")
		}
		return nil
	}
	if len(offer) == 0 {
		fmt.Println("\nNothing new to connect to.")
		return nil
	}
	in := bufio.NewReader(os.Stdin)
	added := 0
	for _, o := range offer {
		where := "service " + o.s.Name + " in " + o.p.Name
		if o.p.Name == "" {
			where = "container " + o.s.Name
		}
		q := fmt.Sprintf("\nConnect HEMB to %s (%s)? HEMB won't change it. [y/N] ", o.s.CompName, where)
		if ask(in, q, "", "y", "n") != "y" {
			continue
		}
		inst := config.Instance{ID: o.s.Component, Stack: o.p.Name, Ports: o.s.Ports}
		cfg.Components = append(cfg.Components, inst)
		have[inst.ID] = inst
		added++
		if c, _ := cat.Get(o.s.Component); c.Login != nil {
			fmt.Printf("  Its API key lets HEMB set it up through its API: hemb login %s\n", c.ID)
		}
		if c, _ := cat.Get(o.s.Component); len(c.Provides) > 0 && !o.s.HostNet && len(o.s.Ports) == 0 {
			if _, ok := o.s.Published[c.Provides[0].Port]; !ok {
				fmt.Printf("  Its port %d isn't published by this container, so check its address: hemb check, and set \"ports\" in hemb.json if it's elsewhere.\n", c.Provides[0].Port)
			}
		}
	}
	if added == 0 {
		fmt.Println("\nNothing added.")
		return nil
	}
	if err := cfg.Save(path); err != nil {
		return err
	}
	fmt.Printf("\nAdded %d. hemb plan shows how they connect; hemb check tests them.\n", added)
	return nil
}

type offerItem struct {
	p stacks.Project
	s stacks.Service
}
