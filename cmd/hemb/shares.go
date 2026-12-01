package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ops"
)

const shareUsage = `hemb share list                          the NAS folders mounted for the apps, on every machine
hemb share add <source> <at> [--ro] [--on <host>] [--options o1,o2]
    mount a NAS folder at <at> for the apps: source nas.lan:/volume1/media (NFS) or //nas.lan/media (SMB);
    --ro so the apps can't change or delete what's there; --on a paired machine. hemb apply mounts it.
hemb share login <at> [--on <host>]       save an SMB share's user name and password (kept beside the config)
hemb share remove <at> [--on <host>]      take it out of the config (the mount unit stays until you remove it)
hemb share add <source> <at> --proxmox [--media] [--guests g1,g2] [--ro] [--smb-version 2.0] [--storage id]
    for apps in HEMB's guests on Proxmox: Proxmox mounts it on every node and hemb proxmox apply passes it into
    the guests (all of them, or --guests) at <at>; --media makes it their media library. login and remove take
    --proxmox too (docs/proxmox.md, "Shares")`

func cmdShare(cfgPath string, args []string) error {
	if len(args) == 0 {
		return errors.New("usage:\n" + shareUsage)
	}
	cfg, err := config.Load(cfgPath)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no config at %s yet: run hemb setup", cfgPath)
	} else if err != nil {
		return err
	}
	fs := flag.NewFlagSet("share", flag.ContinueOnError)
	on := fs.String("on", "", "a paired machine")
	ro := fs.Bool("ro", false, "read-only")
	opts := fs.String("options", "", "extra mount options")
	pm := fs.Bool("proxmox", false, "for the guests on the Proxmox cluster")
	media := fs.Bool("media", false, "with --proxmox: it is the apps' media library")
	guests := fs.String("guests", "", "with --proxmox: only these guests (comma-separated)")
	smbVer := fs.String("smb-version", "", "with --proxmox: SMB version (2.0, 2.1, 3.0, 3.11)")
	storage := fs.String("storage", "", "with --proxmox: the Proxmox storage ID (default from <at>)")
	pos, err := parseInterleaved(fs, args[1:])
	if err != nil {
		return err
	}
	if *pm {
		return cmdProxmoxShare(&cfg, args[0], pos, config.ProxmoxShare{Share: config.Share{ReadOnly: *ro, Options: *opts},
			Media: *media, SMBVersion: *smbVer, Storage: *storage, Guests: splitList(*guests)})
	}
	switch args[0] {
	case "list":
		printShares("this machine", cfg.Shares)
		if cfg.Proxmox != nil && len(cfg.Proxmox.Shares) > 0 {
			fmt.Println("guests on Proxmox")
			for _, s := range cfg.Proxmox.Shares {
				who := "every guest HEMB made"
				if len(s.Guests) > 0 {
					who = strings.Join(s.Guests, ", ")
				}
				fmt.Printf("  %-28s at %s in %s (storage %s%s)\n", s.Source, s.At, who, s.StorageID(), map[bool]string{true: ", media library"}[s.Media])
			}
		}
		for _, k := range sortedMachineKeys(cfg) {
			if m := cfg.Machines[k]; len(m.Shares) > 0 {
				printShares(m.Label(k), m.Shares)
			}
		}
		return nil
	case "add":
		if len(pos) != 2 {
			return errors.New("usage:\n" + shareUsage)
		}
		s := config.Share{Source: pos[0], At: pos[1], ReadOnly: *ro, Options: *opts}
		if err := editShares(&cfg, *on, func(list []config.Share) ([]config.Share, error) {
			for _, x := range list {
				if path.Clean(x.At) == path.Clean(s.At) {
					return nil, fmt.Errorf("%s already has a share: hemb share remove %s first", s.At, s.At)
				}
			}
			return append(list, s), nil
		}); err != nil {
			return err
		}
		if err := cfg.Save(cfg.Path()); err != nil {
			return err
		}
		fmt.Printf("Added %s at %s. ", s.Source, s.At)
		if s.Type() == "smb" {
			fmt.Printf("Save its login: hemb share login %s%s; then ", s.At, onFlag(*on))
		}
		fmt.Println("hemb apply mounts it and has Docker wait for it at boot.")
		fmt.Printf("Point the apps at it: media_dir %s (hemb.json, or the machine's media_dir with hemb machine set)\n", s.At)
		return nil
	case "remove":
		if len(pos) != 1 {
			return errors.New("usage:\n" + shareUsage)
		}
		found := false
		if err := editShares(&cfg, *on, func(list []config.Share) ([]config.Share, error) {
			var out []config.Share
			for _, x := range list {
				if path.Clean(x.At) == path.Clean(pos[0]) {
					found = true
					continue
				}
				out = append(out, x)
			}
			return out, nil
		}); err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("no share at %s", pos[0])
		}
		if err := cfg.Save(cfg.Path()); err != nil {
			return err
		}
		fmt.Printf("Removed. The mount stays until you take it away: sudo systemctl disable --now %s, then delete it from /etc/systemd/system and /etc/systemd/system/docker.service.d/hemb-shares.conf\n", ops.MountUnit(pos[0]))
		return nil
	case "login":
		if len(pos) != 1 {
			return errors.New("usage:\n" + shareUsage)
		}
		var s *config.Share
		_ = editShares(&cfg, *on, func(list []config.Share) ([]config.Share, error) {
			for i := range list {
				if path.Clean(list[i].At) == path.Clean(pos[0]) {
					s = &list[i]
				}
			}
			return list, nil
		})
		if s == nil {
			return fmt.Errorf("no share at %s%s: hemb share list", pos[0], onFlag(*on))
		}
		if s.Type() != "smb" {
			return errors.New("NFS shares have no login: the NAS allows this machine's address instead (in its NFS permissions)")
		}
		in := bufio.NewReader(os.Stdin)
		user := prompt(in, "User name on "+s.Server()+": ")
		fmt.Println("(the password is shown as you type; it is saved beside the config, mode 0600)")
		pass := prompt(in, "Password: ")
		if user == "" || pass == "" {
			return errors.New("both are needed")
		}
		name := config.ShareSecretName(*on, *s)
		if err := cfg.SetSecret(name, "username", user); err != nil {
			return err
		}
		if err := cfg.SetSecret(name, "password", pass); err != nil {
			return err
		}
		fmt.Println("Saved. hemb apply mounts it.")
		return nil
	}
	return errors.New("usage:\n" + shareUsage)
}

// editShares changes this machine's shares, or a paired machine's.
func editShares(cfg *config.Config, host string, f func([]config.Share) ([]config.Share, error)) error {
	if host == "" {
		list, err := f(cfg.Shares)
		if err == nil {
			cfg.Shares = list
		}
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
		return fmt.Errorf("%s isn't paired: shares on another machine are set up through its agent (hemb machine pair %s <code>)", host, host)
	}
	list, err := f(m.Shares)
	if err != nil {
		return err
	}
	m.Shares = list
	cfg.Machines[key] = m
	return nil
}

func printShares(where string, list []config.Share) {
	if len(list) == 0 {
		return
	}
	fmt.Println(where)
	for _, s := range list {
		mode := "read-write"
		if s.ReadOnly {
			mode = "read-only"
		}
		fmt.Printf("  %-28s at %s (%s, %s)\n", s.Source, s.At, s.Type(), mode)
	}
}

func onFlag(host string) string {
	if host == "" {
		return ""
	}
	return " --on " + host
}

// parseInterleaved parses flags wherever they are among the words (flag stops at the first plain word).
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) > 0 {
			pos = append(pos, args[0])
			args = args[1:]
		}
	}
	return pos, nil
}

// cmdProxmoxShare: shares for the guests on the Proxmox cluster (add, login, remove).
func cmdProxmoxShare(cfg *config.Config, verb string, pos []string, s config.ProxmoxShare) error {
	if cfg.Proxmox == nil || cfg.Proxmox.URL == "" {
		return errors.New("connect to Proxmox first: hemb proxmox connect (or the setup wizard)")
	}
	p := cfg.Proxmox
	find := func(at string) int {
		for i, x := range p.Shares {
			if path.Clean(x.At) == path.Clean(at) {
				return i
			}
		}
		return -1
	}
	switch {
	case verb == "add" && len(pos) == 2:
		s.Source, s.At = pos[0], pos[1]
		if find(s.At) >= 0 {
			return fmt.Errorf("%s already has a share: hemb share remove %s --proxmox first", s.At, s.At)
		}
		p.Shares = append(p.Shares, s)
		if err := cfg.Save(cfg.Path()); err != nil {
			return err
		}
		fmt.Printf("Added %s at %s for the guests (Proxmox storage %s). ", s.Source, s.At, s.StorageID())
		if s.Type() == "smb" {
			fmt.Printf("If it needs a login: hemb share login %s --proxmox. ", s.At)
		}
		fmt.Println("Then hemb proxmox apply adds it to Proxmox and passes it into the guests.")
		return nil
	case verb == "login" && len(pos) == 1:
		i := find(pos[0])
		if i < 0 {
			return fmt.Errorf("no Proxmox share at %s: hemb share list", pos[0])
		}
		x := p.Shares[i]
		if x.Type() != "smb" {
			return errors.New("NFS shares have no login: the NAS allows the nodes' addresses instead (in its NFS permissions)")
		}
		in := bufio.NewReader(os.Stdin)
		user := prompt(in, "User name on "+x.Server()+": ")
		fmt.Println("(the password is shown as you type; it is saved beside the config, mode 0600, and given to Proxmox)")
		pass := prompt(in, "Password: ")
		if user == "" || pass == "" {
			return errors.New("both are needed")
		}
		if err := cfg.SetSecret(x.SecretName(), "username", user); err != nil {
			return err
		}
		if err := cfg.SetSecret(x.SecretName(), "password", pass); err != nil {
			return err
		}
		fmt.Println("Saved. hemb proxmox apply adds it to Proxmox.")
		return nil
	case verb == "remove" && len(pos) == 1:
		i := find(pos[0])
		if i < 0 {
			return fmt.Errorf("no Proxmox share at %s", pos[0])
		}
		x := p.Shares[i]
		p.Shares = slices.Delete(p.Shares, i, i+1)
		if err := cfg.Save(cfg.Path()); err != nil {
			return err
		}
		fmt.Printf("Removed from the config. Proxmox keeps storage %s and the guests keep the folder until you take them away: "+
			"pct set <id> --delete mpN on the node for each guest, then Datacenter, Storage, %s, Remove.\n", x.StorageID(), x.StorageID())
		return nil
	}
	return errors.New("usage:\n" + shareUsage)
}

func splitList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}
