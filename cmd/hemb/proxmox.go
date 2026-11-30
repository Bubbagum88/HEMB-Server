package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
)

const proxmoxUsage = `hemb proxmox connect <address> --token <user@realm!name> [--fingerprint AB:CD:...]
    connect to a Proxmox VE host or cluster with an API token (docs/proxmox.md). Shows the host's certificate to
    compare with Node > System > Certificates, then asks for the token's secret (kept beside the config)
hemb proxmox facts                        what HEMB read from each node, and what the rules make of it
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
