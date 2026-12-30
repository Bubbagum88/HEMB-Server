package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/paths"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
)

const proxmoxUsage = `hemb proxmox connect <address> --token <user@realm!name> [--fingerprint AB:CD:...]
    connect to a Proxmox VE host or cluster with an API token (docs/proxmox.md). Shows the host's certificate to
    compare with Node > System > Certificates, then asks for the token's secret (kept beside the config)
hemb proxmox facts                        what HEMB read from each node, and what the rules make of it
hemb proxmox plan                         the guests HEMB proposes for the apps you chose: which apps share one,
    LXC or VM, which node, size, storage, address, and why
hemb proxmox set <guest> key=value ...    change a proposed guest; HEMB checks it and shows what that changes.
    Keys: node, kind (lxc, vm), cores, ram_mb, disk_gb, storage, bridge, address (192.168.1.56/24 or dhcp),
    apps (a list, or +id / -id to move one app in or out), skip (yes, no). An empty value goes back to HEMB's choice
hemb proxmox apply [guest ...] [--dry-run] [--yes]
    make the planned guests on their nodes: LXC containers with HEMB's agent in each, paired, and the guest's apps
    moved there (then sudo hemb apply installs them), and Home Assistant OS in a VM when you chose that:
    hemb proxmox set haos kind=vm apps=home-assistant. Each step checks first, so running it again is safe
hemb proxmox undo <guest> [--force]      remove a guest HEMB made that isn't finished yet (a make cut off half way
    and that can't be finished), so apply makes it again. Only HEMB's own (tagged hemb); --force when HEMB has no
    record of making it
hemb proxmox usb                          the USB sticks (Zigbee, Z-Wave) plugged into the nodes, and which guest has them
hemb proxmox usb give <guest> [stick]     hand one to Home Assistant's guest (stick: part of its name, its ID like
    10c4:ea60, or its /dev/serial/by-id path); take <guest> [stick] takes it out again
hemb proxmox backup storage=<id> [schedule=03:30] [keep=3,2,1] [all=yes]
    have Proxmox back up the guests HEMB made (all=yes: every guest) every night to that storage, keeping so many
    daily, weekly and monthly ones. Without settings: which storage can take backups, or how the backups stand.
    now [guest ...] makes them at once; off takes the job away and leaves the backups
hemb proxmox backup server <address> --datastore <name> --user <user@pbs> [--storage hemb-pbs] [--namespace <name>]
    add a Proxmox Backup Server to Proxmox and back the guests up there. Shows its certificate, asks its password
hemb proxmox grouping purpose|one|each    how apps share guests: by purpose (home, voice, media, files), all in
    one, or one guest per app
hemb proxmox packing comfortable|tight    how much memory to leave spare: comfortable (room in RAM for the apps'
    peaks), or tight (everyday use in RAM, peaks in swap, a small host margin: every megabyte of an old machine)
hemb proxmox node <node> key=value ...    what the API can't tell about a node. Keys: link_mbps (100, 1000...),
    battery (yes, no), power_on, role (main, spare, test), address_pool (192.168.1.52-192.168.1.63).
    An empty value removes it`

func cmdProxmox(cfgPath string, args []string) error {
	if len(args) == 0 {
		return errors.New("usage:\n" + proxmoxUsage)
	}
	cfg, err := config.Load(cfgPath)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no config at %s yet: run hemb setup", cfgPath)
	} else if err != nil {
		return err
	}
	fs := flag.NewFlagSet("proxmox", flag.ContinueOnError)
	token := fs.String("token", "", "API token ID, like hemb@pve!hemb")
	fingerprint := fs.String("fingerprint", "", "the certificate fingerprint, when already known")
	dry := fs.Bool("dry-run", false, "show what would be made")
	yes := fs.Bool("yes", false, "don't ask before making guests")
	force := fs.Bool("force", false, "undo a guest HEMB has no record of making")
	var bs backupServerFlags
	fs.StringVar(&bs.datastore, "datastore", "", "backup server: the datastore's name")
	fs.StringVar(&bs.user, "user", "", "backup server: the user or token, like hemb@pbs")
	fs.StringVar(&bs.storage, "storage", "hemb-pbs", "backup server: what Proxmox calls it")
	fs.StringVar(&bs.namespace, "namespace", "", "backup server: the namespace, if you use one")
	pos, err := parseInterleaved(fs, args[1:])
	if err != nil {
		return err
	}
	switch args[0] {
	case "connect":
		if len(pos) != 1 || *token == "" {
			return errors.New("usage:\n" + proxmoxUsage)
		}
		return proxmoxConnect(cfg, pos[0], *token, *fingerprint, bufio.NewReader(os.Stdin), os.Stdout)
	case "facts":
		return proxmoxFacts(cfg, os.Stdout)
	case "node":
		if len(pos) < 2 {
			return errors.New("usage:\n" + proxmoxUsage)
		}
		if cfg.Proxmox == nil {
			cfg.Proxmox = &config.Proxmox{}
		}
		for _, kv := range pos[1:] {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return fmt.Errorf("%q is not key=value", kv)
			}
			if err := cfg.Proxmox.SetProxmoxNode(pos[0], k, v); err != nil {
				return err
			}
		}
		return cfg.Save(cfg.Path())
	case "plan":
		p, err := proxmoxPlan(cfg)
		if err != nil {
			return err
		}
		printPlan(os.Stdout, p)
		return nil
	case "set":
		if len(pos) < 2 {
			return errors.New("usage:\n" + proxmoxUsage)
		}
		return proxmoxSet(cfg, pos[0], pos[1:], os.Stdout)
	case "apply":
		return proxmoxApply(cfg, pos, *dry, *yes, bufio.NewReader(os.Stdin), os.Stdout)
	case "backup":
		bs.fingerprint = *fingerprint
		return proxmoxBackup(cfg, pos, bs, bufio.NewReader(os.Stdin), os.Stdout)
	case "usb":
		return proxmoxUSB(cfg, pos, os.Stdout)
	case "undo":
		if len(pos) != 1 {
			return errors.New("usage: hemb proxmox undo <guest> [--force]")
		}
		return proxmoxUndo(cfg, pos[0], *force, os.Stdout)
	case "grouping":
		if len(pos) != 1 || !slices.Contains(config.ProxmoxGroupings, pos[0]) {
			return errors.New("usage: hemb proxmox grouping purpose|one|each")
		}
		if cfg.Proxmox == nil {
			cfg.Proxmox = &config.Proxmox{}
		}
		cfg.Proxmox.Grouping = pos[0]
		return cfg.Save(cfg.Path())
	case "packing":
		if len(pos) != 1 || !slices.Contains(config.ProxmoxPackings, pos[0]) {
			return errors.New("usage: hemb proxmox packing comfortable|tight")
		}
		if cfg.Proxmox == nil {
			cfg.Proxmox = &config.Proxmox{}
		}
		cfg.Proxmox.Packing = pos[0]
		return cfg.Save(cfg.Path())
	case "help", "-h", "--help":
		fmt.Println(proxmoxUsage)
		return nil
	}
	return errors.New("usage:\n" + proxmoxUsage)
}

func proxmoxConnect(cfg config.Config, addr, tokenID, fp string, in *bufio.Reader, out io.Writer) error {
	base, err := proxmox.NormalizeURL(addr)
	if err != nil {
		return err
	}
	if !strings.Contains(tokenID, "@") || !strings.Contains(tokenID, "!") {
		return fmt.Errorf("%q is not a token ID: it looks like user@realm!name (hemb@pve!hemb)", tokenID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	seen, err := proxmox.PeerFingerprint(ctx, base)
	if err != nil {
		return fmt.Errorf("can't reach %s: %w", base, err)
	}
	if fp != "" {
		want, err := proxmox.NormalizeFingerprint(fp)
		if err != nil {
			return err
		}
		if want != seen {
			return fmt.Errorf("%s shows certificate %s, not the one given: nothing was sent", base, proxmox.FormatFingerprint(seen))
		}
	} else {
		fmt.Fprintf(out, "%s shows this certificate:\n  %s\n", base, proxmox.FormatFingerprint(seen))
		fmt.Fprintln(out, "Compare it with the Proxmox web page: the node > System > Certificates > pve-ssl.pem > Fingerprint.")
		if a := ask(in, "Is it the same? [y/n] ", "y", "yes", "n", "no"); a[0] != 'y' {
			return errors.New("not connected: the certificate didn't match, so nothing was sent")
		}
	}
	fmt.Fprintln(out, "(the secret is shown as you type; it is saved beside the config, mode 0600)")
	secret := prompt(in, "Secret of token "+tokenID+": ")
	if secret == "" {
		return errors.New("no secret given")
	}
	c := &proxmox.Client{BaseURL: base, TokenID: tokenID, Secret: secret, Fingerprint: seen}
	f, err := proxmox.Read(ctx, c)
	if err != nil {
		return err
	}
	if err := cfg.SetProxmoxSecret(secret); err != nil {
		return err
	}
	if cfg.Proxmox == nil {
		cfg.Proxmox = &config.Proxmox{}
	}
	cfg.Proxmox.URL, cfg.Proxmox.TokenID, cfg.Proxmox.Fingerprint = base, tokenID, seen
	if err := cfg.Save(cfg.Path()); err != nil {
		return err
	}
	where := "a single host"
	if f.Cluster != "" {
		where = "cluster " + f.Cluster
	}
	fmt.Fprintf(out, "Connected to Proxmox VE %s, %s, %d node(s). Next: hemb proxmox facts\n", f.Version, where, len(f.Nodes))
	return nil
}

func proxmoxClient(cfg config.Config) (*proxmox.Client, error) {
	p := cfg.Proxmox
	if p == nil || p.URL == "" {
		return nil, errors.New("not connected to Proxmox yet: hemb proxmox connect <address> --token hemb@pve!hemb")
	}
	secret := cfg.ProxmoxSecret()
	if secret == "" {
		return nil, errors.New("the Proxmox token's secret is missing: hemb proxmox connect again")
	}
	return &proxmox.Client{BaseURL: p.URL, TokenID: p.TokenID, Secret: secret, Fingerprint: p.Fingerprint}, nil
}

func proxmoxFacts(cfg config.Config, out io.Writer) error {
	c, err := proxmoxClient(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f, err := proxmox.Read(ctx, c)
	if err != nil {
		return err
	}
	printProxmox(out, f, proxmox.Apply(f, cfg.Proxmox.Nodes))
	return nil
}

func printProxmox(out io.Writer, f proxmox.Facts, r proxmox.Rules) {
	head := "Proxmox VE " + f.Version + ", single host"
	if f.Cluster != "" {
		q := "quorate"
		if !f.Quorate {
			q = "NOT quorate"
		}
		head = fmt.Sprintf("Proxmox VE %s, cluster %s (%s)", f.Version, f.Cluster, q)
	}
	fmt.Fprintln(out, head)
	for i, n := range f.Nodes {
		nr := r.Nodes[i]
		fmt.Fprintf(out, "\n%s\n", n)
		if !nr.Usable {
			continue
		}
		vm := "LXC and VMs"
		if !nr.VMs {
			vm = "LXC only"
		}
		fmt.Fprintf(out, "  runs:     %s; newest VM CPU type %s\n", vm, nr.CPUType)
		if n.Votes > 0 {
			fmt.Fprintf(out, "  quorum:   %d vote(s)\n", n.Votes)
		}
		for _, s := range n.Storage {
			var ct []string
			for _, k := range []string{"images", "rootdir", "vztmpl", "iso", "backup", "snippets", "import"} {
				if s.Content[k] {
					ct = append(ct, k)
				}
			}
			shared := ""
			if s.Shared {
				shared = ", shared"
			}
			fmt.Fprintf(out, "  storage:  %s (%s%s) %d of %d GB free: %s\n", s.ID, s.Type, shared, s.FreeGB, s.TotalGB, strings.Join(ct, ", "))
		}
		for _, b := range n.Bridges {
			fmt.Fprintf(out, "  bridge:   %s on %s %s\n", b.Name, b.Ports, b.CIDR)
		}
		var told []string
		if nr.LinkMbps > 0 {
			told = append(told, fmt.Sprintf("%d Mb/s", nr.LinkMbps))
		}
		if nr.Battery != nil {
			told = append(told, map[bool]string{true: "has a battery", false: "no battery"}[*nr.Battery])
		}
		if nr.Role != "" {
			told = append(told, "role "+nr.Role)
		}
		if len(told) > 0 {
			fmt.Fprintf(out, "  you said: %s\n", strings.Join(told, ", "))
		}
	}
	if len(f.Guests) > 0 {
		fmt.Fprintf(out, "\nguests: ")
		var g []string
		for _, x := range f.Guests {
			g = append(g, fmt.Sprintf("%d %s (%s on %s, %s)", x.ID, x.Name, x.Kind, x.Node, x.Status))
		}
		fmt.Fprintln(out, strings.Join(g, "; "))
	}
	if !f.CanCreate {
		fmt.Fprintln(out, "\nThe token can read but not create guests: fine for facts and planning (creating needs PVEVMAdmin and PVEDatastoreUser).")
	}
	mark := map[proxmox.Level]string{proxmox.Info: "  ", proxmox.Warn: "! ", proxmox.Block: "x ", proxmox.Ask: "? "}
	if len(r.Findings) > 0 {
		fmt.Fprintln(out)
	}
	for _, x := range r.Findings {
		fmt.Fprintln(out, mark[x.Level]+x.Text)
	}
}

// planWith plans the config's apps with what was read.
func planWith(cfg config.Config, f proxmox.Facts, cat *catalog.Catalog) (proxmox.Plan, error) {
	return proxmox.PlanConfig(cfg, f, cat)
}

func readFacts(cfg config.Config) (proxmox.Facts, error) {
	c, err := proxmoxClient(cfg)
	if err != nil {
		return proxmox.Facts{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	return proxmox.Read(ctx, c)
}

func proxmoxPlan(cfg config.Config) (proxmox.Plan, error) {
	f, err := readFacts(cfg)
	if err != nil {
		return proxmox.Plan{}, err
	}
	cat, err := catalog.Load()
	if err != nil {
		return proxmox.Plan{}, err
	}
	return planWith(cfg, f, cat)
}

// proxmoxSet changes a guest, then shows what the change does to it: a move to another node re-derives its CPU
// type, storage, bridge and address there.
func proxmoxSet(cfg config.Config, guest string, kvs []string, out io.Writer) error {
	if cfg.Proxmox == nil || cfg.Proxmox.URL == "" {
		return errors.New("not connected to Proxmox yet: hemb proxmox connect <address> --token hemb@pve!hemb")
	}
	f, err := readFacts(cfg)
	if err != nil {
		return err
	}
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	return setGuest(cfg, f, cat, guest, kvs, out)
}

func setGuest(cfg config.Config, f proxmox.Facts, cat *catalog.Catalog, guest string, kvs []string, out io.Writer) error {
	before, err := planWith(cfg, f, cat)
	if err != nil {
		return err
	}
	for _, kv := range kvs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return fmt.Errorf("%q is not key=value", kv)
		}
		if err := cfg.Proxmox.SetProxmoxGuest(guest, k, v); err != nil {
			return err
		}
	}
	after, err := planWith(cfg, f, cat)
	if err != nil {
		return err
	}
	if err := cfg.Save(cfg.Path()); err != nil {
		return err
	}
	a, inAfter := after.Guest(guest)
	b, inBefore := before.Guest(guest)
	switch {
	case !inAfter && slices.Contains(after.Skipped, guest):
		fmt.Fprintf(out, "%s won't be made.\n", guest)
	case !inAfter:
		fmt.Fprintf(out, "Saved, but no apps go in %s now.\n", guest)
	case !inBefore:
		fmt.Fprintf(out, "New guest %s:\n", guest)
		printGuest(out, a)
	default:
		ch := proxmox.Changes(b, a)
		if len(ch) == 0 {
			fmt.Fprintf(out, "%s: nothing changes.\n", guest)
		} else {
			fmt.Fprintf(out, "%s:\n", guest)
			for _, c := range ch {
				fmt.Fprintln(out, "  "+c)
			}
		}
		if a.Blocked() {
			fmt.Fprintf(out, "%s can't be created like this; see hemb proxmox plan.\n", guest)
		}
	}
	// other guests can move too (a node filled up, an app moved out of them)
	for _, g := range after.Guests {
		if g.Name == guest {
			continue
		}
		if old, ok := before.Guest(g.Name); ok {
			if ch := proxmox.Changes(old, g); len(ch) > 0 {
				fmt.Fprintf(out, "%s also changes: %s\n", g.Name, strings.Join(ch, "; "))
			}
		}
	}
	return nil
}

func printPlan(out io.Writer, p proxmox.Plan) {
	mark := map[proxmox.Level]string{proxmox.Info: "  ", proxmox.Warn: "! ", proxmox.Block: "x ", proxmox.Ask: "? "}
	for _, x := range p.Rules.Findings {
		if x.Level == proxmox.Ask || x.Level == proxmox.Block {
			fmt.Fprintln(out, mark[x.Level]+x.Text)
		}
	}
	for _, x := range p.Findings {
		fmt.Fprintln(out, mark[x.Level]+x.Text)
	}
	for _, g := range p.Guests {
		fmt.Fprintln(out)
		printGuest(out, g)
	}
	for _, s := range p.Skipped {
		fmt.Fprintf(out, "\nguest %s: skipped (you chose it; hemb proxmox set %s skip=no)\n", s, s)
	}
	if len(p.Guests) > 0 {
		fmt.Fprintln(out, "\nChange anything with hemb proxmox set <guest> key=value (hemb proxmox help).")
	}
}

func printGuest(out io.Writer, g proxmox.GuestPlan) {
	node := g.Node
	if node == "" {
		node = "(no node)"
	}
	head := fmt.Sprintf("guest %s  %s on %s  %d cores  %d MB  %d GB", g.Name, strings.ToUpper(g.Kind), node, g.Cores, g.RAMMB, g.DiskGB)
	if g.Storage != "" {
		head += " on " + g.Storage
	}
	if g.Bridge != "" {
		head += "  " + g.Bridge + " " + g.Address
	}
	if g.CPUType != "" {
		head += "  cpu " + g.CPUType
	}
	if g.Blocked() {
		head += "  CAN'T BE CREATED"
	}
	fmt.Fprintln(out, head)
	fmt.Fprintln(out, "  apps:  "+strings.Join(g.Apps, ", "))
	if len(g.Chosen) > 0 {
		fmt.Fprintln(out, "  yours: "+strings.Join(g.Chosen, ", "))
	}
	if g.Exists != nil {
		fmt.Fprintf(out, "  exists: %d on %s (%s): apply compares it instead of making a new one\n", g.Exists.ID, g.Exists.Node, g.Exists.Status)
	}
	for i, w := range g.Why {
		label := "  why:   "
		if i > 0 {
			label = "         "
		}
		fmt.Fprintln(out, label+w)
	}
	mark := map[proxmox.Level]string{proxmox.Info: "  note: ", proxmox.Warn: "  ! ", proxmox.Block: "  x "}
	for _, x := range g.Problems {
		fmt.Fprintln(out, mark[x.Level]+x.Text)
	}
}

// proxmoxUndo removes an unfinished guest HEMB made, so the next apply makes it again from the start.
func proxmoxUndo(cfg config.Config, guest string, force bool, out io.Writer) error {
	c, err := proxmoxClient(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	f, err := proxmox.Read(ctx, c)
	if err != nil {
		return err
	}
	mk := proxmox.Maker{Client: c, Log: func(g, msg string) { fmt.Fprintf(out, "%s: %s\n", g, msg) }}
	if err := mk.Undo(ctx, cfg, f, guest, paths.State(cfg.Path()), force); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s is removed. hemb proxmox apply makes it again.\n", guest)
	return nil
}
