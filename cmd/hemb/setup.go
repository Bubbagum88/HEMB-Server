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
	"github.com/Bubbagum88/hemb-server/internal/setupcopy"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// hemb setup: the same questions the web setup asks, in the terminal. HEMB assumes nothing about the
// home: it asks what kind of situation this is, what the network looks like and which networks it may
// look on, and what devices are there. Only then does it look, and only where it was told to.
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
	home := config.Home{}
	if haveHere && here.Home != nil {
		home = *here.Home
	}

	fmt.Println("What's the situation?")
	fmt.Println("  1) A fresh install: nothing is set up yet")
	fmt.Println("  2) An existing setup: some programs or devices are already running")
	fmt.Println("  3) A reinstall: rebuilding a HEMB setup (a mesh) that existed before")
	fmt.Println("  4) Something else")
	switch ask(in, "> ", "1", "2", "3", "4") {
	case "1":
		home.Kind = "fresh"
	case "2":
		home.Kind = "existing"
	case "3":
		home.Kind = "reinstall"
	default:
		home.Kind = "other"
		home.Note = prompt(in, "Tell me about it in a few words: ")
	}

	askNetwork(in, &home)
	askDevices(in, &home)

	var nets []netip.Prefix
	for _, n := range home.Networks {
		if p, err := netip.ParsePrefix(n); err == nil {
			nets = append(nets, p)
		}
	}
	look := home.Kind == "existing" || home.Kind == "reinstall"
	if home.Kind == "other" {
		look = ask(in, "\nShould I look for programs that are already running? [y/n] ", "y", "n") == "y"
	}
	if look && len(nets) == 0 {
		fmt.Println("\nNo networks to look on, so I won't scan. Add what's running by hand: hemb add <id> <address>")
		look = false
	}

	switch {
	case home.Kind == "fresh":
		return setupFresh(in, path, cat, haveHere, home)
	case home.Kind == "reinstall":
		return setupReinstall(in, path, cat, here, haveHere, home, nets)
	default:
		base := config.Default().WithPath(path)
		if haveHere {
			base = here
		}
		base.Home = &home
		if !look {
			return saveHome(in, path, base)
		}
		res, err := scanNetwork(cat, nets)
		if err != nil {
			return err
		}
		_, err = review(in, path, base, res)
		return err
	}
}

// askNetwork asks what the network looks like and which networks HEMB may look on. The networks this
// machine is on are offered as suggestions only.
func askNetwork(in *bufio.Reader, home *config.Home) {
	fmt.Println("\nWhat does the network look like?")
	fmt.Println("  1) One network: everything is on the same router (mesh Wi-Fi counts as one)")
	fmt.Println("  2) Several networks: separate ones for guests, smart devices (IoT), VLANs, or a second router")
	fmt.Println("  3) Not sure")
	switch ask(in, "> ", "1", "2", "3") {
	case "1":
		home.Layout = "one network"
	case "2":
		home.Layout = "several networks"
	default:
		home.Layout = "not sure"
	}

	seen := scan.Visible()
	fmt.Println("\nWhich networks may I look on for programs and devices?")
	if len(seen) > 0 {
		fmt.Println("This machine is connected to (suggestions, nothing is scanned unless you pick it):")
		for i, s := range seen {
			fmt.Printf("  %d) %s  (this machine is %s on %s)\n", i+1, s.Prefix, s.Addr, s.Iface)
		}
	} else {
		fmt.Println("I can't see which networks this machine is on.")
	}
	if home.Layout != "one network" {
		fmt.Println("Smart devices on a separate network can only be found if that network is listed and this machine can reach it.")
	}
	fmt.Println("Type numbers from the list and/or networks like 192.168.1.0/24, separated by spaces. Enter for none.")
	for {
		home.Networks = nil
		ok := true
		for _, f := range strings.Fields(strings.ReplaceAll(prompt(in, "> "), ",", " ")) {
			if n, err := strconv.Atoi(f); err == nil && n >= 1 && n <= len(seen) {
				home.Networks = append(home.Networks, seen[n-1].Prefix.String())
				continue
			}
			p, err := netip.ParsePrefix(f)
			if err != nil {
				if a, err2 := netip.ParseAddr(f); err2 == nil && a.Is4() {
					p, err = netip.PrefixFrom(a, 24).Masked(), nil
					fmt.Printf("  %s: using the network around it, %s\n", f, p)
				}
			}
			if err != nil {
				fmt.Printf("  %q isn't a list number or a network like 192.168.1.0/24\n", f)
				ok = false
				break
			}
			if _, err := scan.Hosts(p); err != nil {
				fmt.Println(" ", err)
				ok = false
				break
			}
			home.Networks = append(home.Networks, p.Masked().String())
		}
		if ok {
			return
		}
	}
}

var deviceKinds = []string{
	"Home Assistant (a box, a VM, or a Raspberry Pi)",
	"A NAS or file server",
	"A home server or old PC running programs",
	"Smart speakers (Echo, Google/Nest, Sonos, HomePod)",
	"TVs and streaming sticks (Roku, Fire TV, Chromecast, Apple TV, smart TVs)",
	"Game consoles",
	"Phones and tablets",
	"PCs and laptops",
	"Smart home devices (lights, plugs, sensors, cameras)",
}

// askDevices records what's in the home, in the person's terms.
func askDevices(in *bufio.Reader, home *config.Home) {
	fmt.Println("\nWhat devices are in the home? (numbers separated by spaces; Enter for none)")
	for i, d := range deviceKinds {
		fmt.Printf("  %d) %s\n", i+1, d)
	}
	fmt.Printf("  %d) Something else (you'll type it)\n", len(deviceKinds)+1)
	home.Devices = nil
	for _, f := range strings.Fields(strings.ReplaceAll(prompt(in, "> "), ",", " ")) {
		n, err := strconv.Atoi(f)
		switch {
		case err == nil && n >= 1 && n <= len(deviceKinds):
			home.Devices = append(home.Devices, deviceKinds[n-1])
		case err == nil && n == len(deviceKinds)+1:
			if o := prompt(in, "What else? "); o != "" {
				home.Devices = append(home.Devices, o)
			}
		default:
			fmt.Printf("  skipping %q\n", f)
		}
	}
}

// saveHome saves the answers when there's nothing to scan.
func saveHome(in *bufio.Reader, path string, c config.Config) error {
	if ask(in, fmt.Sprintf("\nSave these answers to %s? [Y/n] ", path), "", "y", "n") == "n" {
		fmt.Println("Not saved.")
		return nil
	}
	if err := c.Save(path); err != nil {
		return err
	}
	fmt.Println("Saved. Next: hemb add <id> for each program (hemb catalog lists them), then hemb check.")
	if c.Home != nil && c.Home.Kind == "existing" {
		fmt.Println("Programs already running here in Docker Compose: hemb stacks --adopt connects HEMB to them without changing them.")
	}
	return nil
}

func setupReinstall(in *bufio.Reader, path string, cat *catalog.Catalog, here config.Config, haveHere bool, home config.Home, nets []netip.Prefix) error {
	fmt.Println("\nWhere is the old mesh's config?")
	opts := []string{"1", "2", "3"}
	if haveHere {
		fmt.Printf("  0) The one already here (%s)\n", path)
		opts = append(opts, "0")
	}
	fmt.Println("  1) Look for another HEMB on the network")
	fmt.Println("  2) On this machine: the old data folder (HEMB keeps a copy of its setup there), or an old hemb.json")
	fmt.Println("  3) It's lost: rebuild it from what's still running")
	choice := ask(in, "> ", opts...)

	var base config.Config
	var old setupcopy.Copy
	switch choice {
	case "0":
		base = here
	case "2":
		for {
			p := strings.Trim(prompt(in, "The old data folder (like /srv/hemb), or the path to the old hemb.json: "), `"' `)
			c, err := setupcopy.At(p)
			if err == nil {
				old, base = c, c.Moved(path, "")
				fmt.Printf("Using the setup of %s, saved %s, with %d saved password(s) and key(s). Its data: %s\n", base.ServerName, c.Saved.Local().Format("2 Jan 2006 15:04"), c.Secrets, base.DataDir)
				break
			}
			fmt.Println("  can't use that:", err)
		}
	default:
		base = config.Default().WithPath(path)
	}

	var res scan.Result
	if len(nets) > 0 {
		r, err := scanNetwork(cat, nets)
		if err != nil {
			return err
		}
		res = r
	} else {
		fmt.Println("\nNo networks to look on: nothing will be marked as found or missing, and no other HEMB can be found.")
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
	base.Home = &home
	saved, err := review(in, path, base, res)
	if err != nil || !saved || old.Path == "" {
		return err
	}
	// the passwords its databases were made with; the ones already on this machine stay
	return old.BringSecrets(base, false)
}

// review shows what the scan means for the config and saves it if the person agrees.
func review(in *bufio.Reader, path string, base config.Config, res scan.Result) (saved bool, err error) {
	merged, changes := scan.Merge(base, res)
	printChanges(changes, res)
	if len(merged.Components) == 0 {
		fmt.Println("\nNothing to save yet. hemb setup again once something is running, or pick pieces with a fresh start.")
		return false, nil
	}
	if ask(in, fmt.Sprintf("\nSave this to %s? [Y/n] ", path), "", "y", "n") == "n" {
		fmt.Println("Not saved.")
		return false, nil
	}
	if err := merged.Save(path); err != nil {
		return false, err
	}
	fmt.Println("Saved.")
	nextSteps(merged, changes)
	return true, nil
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

func setupFresh(in *bufio.Reader, path string, cat *catalog.Catalog, haveHere bool, home config.Home) error {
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
	c.Home = &home
	for _, p := range picks {
		if canInstall(p) && !p.ConnectFirst {
			inst := config.Instance{ID: p.ID, Install: true}
			if err := askOptions(in, c, cat, &inst, false); err != nil {
				return err
			}
			c.Components = append(c.Components, inst)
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
	if len(nets) == 0 {
		if cfg, err := config.Load(path); err == nil && cfg.Home != nil {
			for _, n := range cfg.Home.Networks {
				if p, err := netip.ParsePrefix(n); err == nil {
					nets = append(nets, p)
				}
			}
		}
	}
	if len(nets) == 0 {
		var sugg []string
		for _, s := range scan.Visible() {
			sugg = append(sugg, s.Prefix.String())
		}
		msg := "which network should I look on? HEMB doesn't guess: hemb scan 192.168.1.0/24, or list your networks with hemb setup"
		if len(sugg) > 0 {
			msg += " (this machine is on " + strings.Join(sugg, ", ") + ")"
		}
		return errors.New(msg)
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

func scanNetwork(cat *catalog.Catalog, nets []netip.Prefix) (scan.Result, error) {
	_, own := scan.Networks()
	if len(nets) == 0 {
		return scan.Result{}, fmt.Errorf("no network to look on: give one (hemb scan 192.168.1.0/24) or list them with hemb setup")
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
