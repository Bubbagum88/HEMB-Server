package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
)

const usbUsage = `usage:
hemb proxmox usb                        the sticks plugged into the nodes, and which guest has them
hemb proxmox usb give <guest> [stick]   stick: part of its name, its ID (10c4:ea60) or its /dev/serial/by-id path
hemb proxmox usb take <guest> [stick]`

func proxmoxUSB(cfg config.Config, args []string, out io.Writer) error {
	c, err := proxmoxClient(cfg)
	if err != nil {
		return err
	}
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	mk := proxmox.Maker{Client: c, Log: func(who, msg string) { fmt.Fprintf(out, "%s: %s\n", who, msg) },
		NeedsYou: func(guest, msg string) { fmt.Fprintf(out, "needs you  %s: %s\n", guest, msg) }}
	return usbCmd(mk, cfg, cat, args, out)
}

func usbCmd(mk proxmox.Maker, cfg config.Config, cat *catalog.Catalog, args []string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	f, err := proxmox.Read(ctx, mk.Client)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		listSticks(ctx, mk, cfg, f, out)
		return nil
	}
	if len(args) < 2 {
		return errors.New(usbUsage)
	}
	guest, which := args[1], strings.Join(args[2:], " ")
	var want []config.ProxmoxUSB
	for _, u := range cfg.Proxmox.USB {
		if !u.Remove {
			want = append(want, u)
		}
	}
	had := cfg.Proxmox.USB
	switch args[0] {
	case "give":
		node := ""
		for _, g := range f.Guests {
			if g.Name == guest {
				node = g.Node
			}
		}
		if node == "" {
			return fmt.Errorf("no guest called %s on the cluster yet: hemb proxmox apply makes the planned ones", guest)
		}
		u, err := findStick(ctx, mk, cfg, node, guest, which)
		if err != nil {
			return err
		}
		var rest []config.ProxmoxUSB
		for _, w := range want { // it moves if another guest had it
			if w.Node != u.Node || w.ID != u.ID || w.Path != u.Path || w.Port != u.Port {
				rest = append(rest, w)
			}
		}
		want = append(rest, u)
	case "take":
		var rest, out []config.ProxmoxUSB
		for _, u := range want {
			if u.Guest == guest && stickIs(u.Name, u.ID, u.Path, which) {
				out = append(out, u)
			} else {
				rest = append(rest, u)
			}
		}
		if len(out) != 1 {
			return fmt.Errorf("%d sticks of %s fit that: hemb proxmox usb lists them", len(out), guest)
		}
		want = rest
	default:
		return errors.New(usbUsage)
	}
	cfg.Proxmox.SetUSB(want, had)
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := cfg.Save(cfg.Path()); err != nil {
		return err
	}
	return applySticks(ctx, mk, &cfg, cat, out)
}

// applySticks hands the sticks out and saves what came of it.
func applySticks(ctx context.Context, mk proxmox.Maker, cfg *config.Config, cat *catalog.Catalog, out io.Writer) error {
	manual, err := mk.USB(ctx, cfg, cat)
	if serr := cfg.Save(cfg.Path()); serr != nil && err == nil {
		err = serr
	}
	for _, m := range manual {
		fmt.Fprintln(out, "needs you  "+m)
	}
	if err != nil {
		return fmt.Errorf("usb sticks: %w", err)
	}
	if len(manual) == 0 {
		fmt.Fprintln(out, "If the app runs in a container, sudo hemb apply lets it know about the change.")
	}
	return nil
}

// sticks brings the guests' USB sticks in line after guests were made.
func (ga guestApply) sticks(cfg *config.Config) error {
	if cfg.Proxmox == nil || len(cfg.Proxmox.USB) == 0 {
		return nil
	}
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	mk := proxmox.Maker{Client: ga.client, Log: func(who, msg string) { fmt.Fprintf(ga.out, "%s: %s\n", who, msg) },
		NeedsYou: func(guest, msg string) { fmt.Fprintf(ga.out, "needs you  %s: %s\n", guest, msg) }}
	return applySticks(ctx, mk, cfg, cat, ga.out)
}

func stickIs(name, id, path, which string) bool {
	return which == "" || strings.EqualFold(which, id) || which == path || strings.Contains(strings.ToLower(name), strings.ToLower(which))
}

func listSticks(ctx context.Context, mk proxmox.Maker, cfg config.Config, f proxmox.Facts, out io.Writer) {
	for _, n := range f.Nodes {
		fmt.Fprintf(out, "%s\n", n.Name)
		found, err := mk.Sticks(ctx, cfg, n.Name)
		if err != nil {
			fmt.Fprintf(out, "  can't look: %v\n", err)
		} else if len(found) == 0 {
			fmt.Fprintln(out, "  no USB stick an app could use")
		}
		for _, d := range found {
			has := ""
			for _, u := range cfg.Proxmox.USB {
				if u.Node == n.Name && u.ID == d.ID && u.Path == d.Path && !u.Remove && (u.Port == "" || u.Port == d.Port) {
					has = "  -> " + u.Guest
				}
			}
			fmt.Fprintf(out, "  %s  %s%s\n", d.ID, d.Name, has)
			if d.Path != "" {
				fmt.Fprintf(out, "             %s\n", d.Path)
			}
		}
	}
}

var typedUSB = regexp.MustCompile(`^[0-9a-f]{4}:[0-9a-f]{4}$`)

// findStick is the stick the person means. Without HEMB's agent on the node HEMB can't look, so for a VM the ID
// lsusb shows is enough.
func findStick(ctx context.Context, mk proxmox.Maker, cfg config.Config, node, guest, which string) (config.ProxmoxUSB, error) {
	none := config.ProxmoxUSB{}
	all, err := mk.Sticks(ctx, cfg, node)
	if err != nil {
		if id := strings.ToLower(which); typedUSB.MatchString(id) {
			return config.ProxmoxUSB{Node: node, Guest: guest, ID: id, Name: "USB device " + id}, nil
		}
		return none, fmt.Errorf("%w. For a virtual machine the stick's ID is enough (lsusb in the Shell of %s shows it): hemb proxmox usb give %s 10c4:ea60", err, node, guest)
	}
	var fit []agent.USBDevice
	for _, d := range all {
		if stickIs(d.Name, d.ID, d.Path, which) {
			fit = append(fit, d)
		}
	}
	if len(fit) != 1 {
		var names []string
		for _, d := range all {
			names = append(names, d.ID+" "+d.Name)
		}
		if len(names) == 0 {
			return none, fmt.Errorf("no USB stick an app could use is plugged into %s, where %s runs", node, guest)
		}
		return none, fmt.Errorf("%d sticks on %s fit that; say which one: %s", len(fit), node, strings.Join(names, "; "))
	}
	return proxmox.StickFor(node, guest, fit[0], all), nil
}
