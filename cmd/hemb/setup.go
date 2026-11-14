package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/scan"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// hemb setup: the same questions the web setup asks, in the terminal. It starts with the home it's
// walking into: nothing yet, things already running, or a reinstall of an existing mesh.
func cmdSetup(path string) error {
	in := bufio.NewReader(os.Stdin)
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	here, hereErr := config.Load(path)
	haveHere := hereErr == nil

	fmt.Printf("HEMB setup (config file: %s)\n\n", path)
	if haveHere {
		fmt.Printf("There's already a config here with %d component(s).\n\n", len(here.Components))
	}
	fmt.Println("Is anything already set up on your network? (Home Assistant, a voice bridge, an Echo, Jellyfin...)")
	fmt.Println("  1) No, this is a fresh start")
	fmt.Println("  2) Yes, some things are already running")
	fmt.Println("  3) Yes, and this is a reinstall of a HEMB setup (an existing mesh)")
	switch ask(in, "> ", "1", "2", "3") {
	case "1":
		return setupFresh(in, path, cat, haveHere)
	case "2":
		base := config.Default().WithPath(path)
		if haveHere {
			base = here
		}
		res, err := scanNetworkAsk(in, cat)
		if err != nil {
			return err
		}
		return review(in, path, base, res)
	default:
		return setupReinstall(in, path, cat, here, haveHere)
	}
}

func setupReinstall(in *bufio.Reader, path string, cat *catalog.Catalog, here config.Config, haveHere bool) error {
	fmt.Println("\nWhere is the old mesh's config?")
	opts := []string{"1", "2", "3"}
	if haveHere {
		fmt.Printf("  0) The one already here (%s)\n", path)
		opts = append(opts, "0")
	}
	fmt.Println("  1) Look for another HEMB on the network")
	fmt.Println("  2) I have the old hemb.json (from a backup or the old machine)")
	fmt.Println("  3) It's lost: rebuild it from what's still running")
	choice := ask(in, "> ", opts...)

	var base config.Config
	switch choice {
	case "0":
		base = here
	case "2":
		for {
			p := strings.Trim(prompt(in, "Path to the old hemb.json: "), `"' `)
			c, err := config.Load(p)
			if err == nil {
				base = c.WithPath(path)
				break
			}
			fmt.Println("  can't use that:", err)
		}
	default:
		base = config.Default().WithPath(path)
	}

	res, err := scanNetworkAsk(in, cat)
	if err != nil {
		return err
	}
	if choice == "1" {
		switch len(res.Meshes) {
		case 0:
			fmt.Println("\nNo other HEMB answered (it may be on the machine that's being replaced).")
			fmt.Println("Rebuilding from what's still running instead.")
		case 1:
			m := res.Meshes[0]
			fmt.Printf("\nFound HEMB %s on %s (%s) with %d component(s); using its config.\n", m.Version, m.Machine, m.Host, len(m.Config.Components))
			base = m.Config.WithPath(path)
		default:
			fmt.Println("\nMore than one HEMB answered:")
			var nums []string
			for i, m := range res.Meshes {
				nums = append(nums, strconv.Itoa(i+1))
				fmt.Printf("  %d) %s on %s, %d component(s)\n", i+1, m.Machine, m.Host, len(m.Config.Components))
			}
			n, _ := strconv.Atoi(ask(in, "Use which? ", nums...))
			base = res.Meshes[n-1].Config.WithPath(path)
		}
	}
	return review(in, path, base, res)
}

// review shows what the scan means for the config and saves it if the person agrees.
func review(in *bufio.Reader, path string, base config.Config, res scan.Result) error {
	merged, changes := scan.Merge(base, res)
	printChanges(changes, res)
	if len(merged.Components) == 0 {
		fmt.Println("\nNothing to save yet. hemb setup again once something is running, or pick pieces with a fresh start.")
		return nil
	}
	if ask(in, fmt.Sprintf("\nSave this to %s? [Y/n] ", path), "", "y", "n") == "n" {
		fmt.Println("Not saved.")
		return nil
	}
	if err := merged.Save(path); err != nil {
		return err
	}
	fmt.Println("Saved.")
	nextSteps(merged, changes)
	return nil
}

func printChanges(changes []scan.Change, res scan.Result) {
	label := map[string]string{
		"found":     "✓ still there",
		"added":     "+ found",
		"moved":     "→ moved",
		"missing":   "✗ not found",
		"reinstall": "↻ reinstall",
		"here":      "✓ running here",
		"also":      "  also answering",
	}
	fmt.Println("\nWhat's on the network:")
	if len(changes) == 0 {
		fmt.Println("  nothing HEMB recognizes")
	}
	for _, c := range changes {
		line := fmt.Sprintf("  %-17s %-22s %s", label[c.Kind], c.ID, c.Host)
		if c.Was != "" {
			line += " (was " + c.Was + ")"
		}
		if c.Detail != "" {
			line += "  " + c.Detail
		}
		fmt.Println(line)
	}
	for _, f := range res.Found {
		if !f.Sure {
			fmt.Printf("  ? maybe            %-22s %s:%d  (only the port matched)\n", f.ID, f.Host, f.Port)
		}
	}
}

func nextSteps(c config.Config, changes []scan.Change) {
	reinstall, missing := 0, 0
	for _, ch := range changes {
		switch ch.Kind {
		case "reinstall":
			reinstall++
		case "missing":
			missing++
		}
	}
	fmt.Println("\nNext:")
	if c.Token() == "" {
		fmt.Printf("  - Home Assistant token (lets HEMB check and wire integrations): in HA open your profile >\n")
		fmt.Printf("    Security > Long-lived access tokens > Create, and save it in %s\n", c.TokenPath())
	}
	if missing > 0 {
		fmt.Println("  - Pieces marked ✗ weren't answering: turn them on, or fix their address in the config")
	}
	if reinstall > 0 {
		fmt.Println("  - Pieces marked ↻ get reinstalled by: sudo hemb apply (on the Linux server, with this config)")
	}
	fmt.Println("  - hemb check   tests every connection and names the broken link")
	fmt.Println("  - hemb serve   the web page (map, checks, settings links)")
}

func setupFresh(in *bufio.Reader, path string, cat *catalog.Catalog, haveHere bool) error {
	if haveHere && ask(in, fmt.Sprintf("\nStart over and replace %s? [y/N] ", path), "", "y", "n") != "y" {
		fmt.Println("Kept the existing config.")
		return nil
	}
	list := sortedByCategory(cat.List)
	fmt.Println("\nWhich pieces do you want? (numbers separated by spaces or commas)")
	cur := ""
	for i, c := range list {
		if c.Category != cur {
			cur = c.Category
			fmt.Printf("  %s\n", strings.ToUpper(cur))
		}
		fmt.Printf("    %2d) %-22s %s\n", i+1, c.Name, c.What)
	}
	var picks []catalog.Component
	for len(picks) == 0 {
		for _, f := range strings.FieldsFunc(prompt(in, "> "), func(r rune) bool { return r == ',' || r == ' ' }) {
			n, err := strconv.Atoi(f)
			if err != nil || n < 1 || n > len(list) {
				fmt.Printf("  skipping %q\n", f)
				continue
			}
			picks = append(picks, list[n-1])
		}
	}
	c := config.Default().WithPath(path)
	c.ServerName = sysinfo.Read().Hostname
	for _, p := range picks {
		canInstall := false
		for _, s := range p.Install {
			canInstall = canInstall || s.Verb == "install"
		}
		if canInstall {
			c.Components = append(c.Components, config.Instance{ID: p.ID, Install: true})
			continue
		}
		host := prompt(in, fmt.Sprintf("Address of %s (HEMB doesn't install it; Enter if it isn't set up yet): ", p.Name))
		if host == "" {
			fmt.Printf("  left out; add it later with hemb setup once %s is running\n", p.Name)
			continue
		}
		c.Components = append(c.Components, config.Instance{ID: p.ID, Host: host})
		if p.ID == "home-assistant" {
			c.HA.URL = "http://" + host + ":8123"
		}
	}
	if err := c.Save(path); err != nil {
		return err
	}
	fmt.Printf("\nSaved %s. Pieces HEMB installs are marked for the machine that runs hemb apply,\n", path)
	fmt.Println("so copy this file to the Linux server if that isn't this machine. Then:")
	fmt.Println("  hemb plan          the routes between the pieces")
	fmt.Println("  sudo hemb apply    install and connect them (on the server)")
	return nil
}

// hemb scan: sweep the network, print what answers; --write lays it over the config.
func cmdScan(path string, args []string) error {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	write := fs.Bool("write", false, "add what's found to the config")
	asJSON := fs.Bool("json", false, "print the raw result")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var nets []netip.Prefix
	for _, a := range fs.Args() {
		p, err := netip.ParsePrefix(a)
		if err != nil {
			return fmt.Errorf("%q: give a network like 192.168.1.0/24", a)
		}
		nets = append(nets, p)
	}
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	res, err := scanNetwork(cat, nets)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	base, err := config.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		base = config.Default().WithPath(path)
	} else if err != nil {
		return err
	}
	merged, changes := scan.Merge(base, res)
	printChanges(changes, res)
	for _, m := range res.Meshes {
		fmt.Printf("\nAnother HEMB answered: %s on %s (%d components). hemb setup can take over its config.\n", m.Machine, m.Host, len(m.Config.Components))
	}
	if !*write {
		fmt.Println("\n(hemb scan --write saves this to the config)")
		return nil
	}
	if err := merged.Save(path); err != nil {
		return err
	}
	fmt.Println("\nSaved to", path)
	return nil
}

// scanNetworkAsk scans the networks this machine is on, or asks for one when it can't tell.
func scanNetworkAsk(in *bufio.Reader, cat *catalog.Catalog) (scan.Result, error) {
	if auto, _ := scan.Networks(); len(auto) > 0 {
		return scanNetwork(cat, nil)
	}
	fmt.Println("\nI can't tell which home network this machine is on.")
	for {
		p, err := netip.ParsePrefix(prompt(in, "Your network (like 192.168.1.0/24): "))
		if err == nil {
			return scanNetwork(cat, []netip.Prefix{p})
		}
		fmt.Println("  that isn't a network address; it looks like 192.168.1.0/24")
	}
}

func scanNetwork(cat *catalog.Catalog, nets []netip.Prefix) (scan.Result, error) {
	auto, own := scan.Networks()
	if len(nets) == 0 {
		nets = auto
	}
	if len(nets) == 0 {
		return scan.Result{}, fmt.Errorf("this machine isn't on a home network HEMB can see (give one: hemb scan 192.168.1.0/24)")
	}
	var names []string
	for _, n := range nets {
		names = append(names, n.String())
	}
	fmt.Printf("\nLooking for running pieces on %s ...\n", strings.Join(names, ", "))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	last := -1
	res, err := scan.Run(ctx, cat, nets, own, func(done, total int) {
		if pct := done * 100 / total; pct/10 != last/10 {
			last = pct
			fmt.Fprintf(os.Stderr, "\r  %3d%%", pct)
		}
	})
	fmt.Fprintln(os.Stderr, "\r  done ")
	if err == nil {
		fmt.Printf("  %d machine(s) answered\n", res.Live)
	}
	return res, err
}

// ask repeats until the answer is one of opts ("" in opts accepts Enter).
func ask(in *bufio.Reader, q string, opts ...string) string {
	for {
		a := strings.ToLower(prompt(in, q))
		for _, o := range opts {
			if a == o {
				return a
			}
		}
		if a == "" && len(opts) > 0 && opts[0] == "" {
			return ""
		}
		fmt.Printf("  please answer %s\n", strings.Join(nonEmpty(opts), ", "))
	}
}

func prompt(in *bufio.Reader, q string) string {
	fmt.Print(q)
	s, err := in.ReadString('\n')
	if err == io.EOF && s == "" {
		fmt.Println()
		os.Exit(1) // input closed: stop instead of asking forever
	}
	return strings.TrimSpace(s)
}

func nonEmpty(xs []string) []string {
	var out []string
	for _, x := range xs {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}
