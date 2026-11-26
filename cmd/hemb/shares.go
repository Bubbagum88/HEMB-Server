package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ops"
)

const shareUsage = `hemb share list                          the NAS folders mounted for the apps, on every machine
hemb share add <source> <at> [--ro] [--on <host>] [--options o1,o2]
    mount a NAS folder at <at> for the apps: source nas.lan:/volume1/media (NFS) or //nas.lan/media (SMB);
    --ro so the apps can't change or delete what's there; --on a paired machine. hemb apply mounts it.
hemb share login <at> [--on <host>]       save an SMB share's user name and password (kept beside the config)
hemb share remove <at> [--on <host>]      take it out of the config (the mount unit stays until you remove it)`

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
	pos, err := parseInterleaved(fs, args[1:])
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		printShares("this machine", cfg.Shares)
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
