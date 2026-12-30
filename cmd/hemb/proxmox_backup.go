package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
)

const backupUsage = `usage:
hemb proxmox backup storage=<id> [schedule=03:30] [keep=3,2,1] [all=yes]
hemb proxmox backup server <address> --datastore <name> --user <user@pbs> [--storage hemb-pbs] [--namespace <name>]
hemb proxmox backup                  set up what differs, and show the newest backup of each guest
hemb proxmox backup now [guest ...]  back them up now
hemb proxmox backup off              take HEMB's backup job away (the backups stay)`

// backupServerFlags are the flags of hemb proxmox backup server.
type backupServerFlags struct{ datastore, user, storage, namespace, fingerprint string }

func proxmoxBackup(cfg config.Config, args []string, sf backupServerFlags, in *bufio.Reader, out io.Writer) error {
	c, err := proxmoxClient(cfg)
	if err != nil {
		return err
	}
	mk := proxmox.Maker{Client: c, Log: func(who, msg string) { fmt.Fprintf(out, "%s: %s\n", who, msg) }}
	return backupCmd(mk, cfg, args, sf, in, out)
}

func backupCmd(mk proxmox.Maker, cfg config.Config, args []string, sf backupServerFlags, in *bufio.Reader, out io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	what := ""
	if len(args) > 0 {
		what = args[0]
	}
	have := cfg.Proxmox.Backup
	switch {
	case what == "off":
		if len(args) != 1 {
			return errors.New(backupUsage)
		}
		step, err := mk.StopBackups(ctx, cfg)
		if err != nil {
			return err
		}
		cfg.Proxmox.Backup = nil
		if err := cfg.Save(cfg.Path()); err != nil {
			return err
		}
		if step != "" {
			fmt.Fprintln(out, "needs you  "+step)
			return nil
		}
		fmt.Fprintln(out, "Proxmox no longer backs the guests up for HEMB. The backups made so far stay where they are.")
		return nil
	case what == "now":
		if have == nil {
			return errors.New("choose where the backups go first: hemb proxmox backup storage=<id>")
		}
		cancel() // backing up whole guests over a home network takes as long as it takes
		long, stop := context.WithTimeout(context.Background(), 12*time.Hour)
		defer stop()
		return mk.BackUpNow(long, *have, args[1:])
	case what == "server":
		if len(args) != 2 || sf.datastore == "" || sf.user == "" {
			return errors.New(backupUsage)
		}
		if err := chooseBackupServer(ctx, &cfg, args[1], sf, in, out); err != nil {
			return err
		}
	case what == "" && have == nil:
		targets, err := proxmox.BackupTargets(ctx, mk.Client)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "The guests aren't backed up. Choose where the backups go: hemb proxmox backup storage=<id>")
		for _, t := range targets {
			note := ""
			if !t.Shared {
				note = "  (on the node itself: lost with its disk)"
			}
			fmt.Fprintf(out, "  %-20s %s on %s, %d GB free%s\n", t.ID, t.Type, strings.Join(t.Nodes, ", "), t.FreeGB, note)
		}
		if len(targets) == 0 {
			fmt.Fprintln(out, "  no storage takes backups yet: add a NAS share with hemb share add --proxmox, or a Proxmox Backup Server with hemb proxmox backup server")
		}
		return nil
	case what != "":
		if err := setBackup(ctx, mk.Client, &cfg, args); err != nil {
			return err
		}
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := cfg.Save(cfg.Path()); err != nil {
		return err
	}
	manual, err := mk.Backups(ctx, cfg)
	for _, m := range manual {
		fmt.Fprintln(out, "needs you  "+m)
	}
	if err != nil {
		return err
	}
	st, err := proxmox.ReadBackups(ctx, mk.Client, *cfg.Proxmox.Backup, time.Now())
	if err != nil {
		return err
	}
	printGuestBackups(out, st)
	return nil
}

// printGuestBackups shows the job and each guest's newest backup, and returns how many need attention.
func printGuestBackups(out io.Writer, st proxmox.BackupState) (bad int) {
	fmt.Fprintf(out, "Guest backups (by Proxmox): %s\n", st.Detail)
	if st.Fix != "" {
		bad++
		fmt.Fprintf(out, "      fix: %s\n", st.Fix)
	}
	for _, g := range st.Guests {
		fmt.Fprintf(out, "  %s %-22s %s\n", mark(g.OK), g.Name, g.Detail)
		if !g.OK {
			bad++
			fmt.Fprintf(out, "      fix: %s\n", g.Fix)
		}
	}
	return bad
}

// setBackup takes key=value settings.
func setBackup(ctx context.Context, c *proxmox.Client, cfg *config.Config, args []string) error {
	b := config.ProxmoxBackup{Schedule: "03:30", Since: time.Now().UTC().Truncate(time.Second)}
	if cfg.Proxmox.Backup != nil {
		b = *cfg.Proxmox.Backup
	}
	for _, kv := range args {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return errors.New(backupUsage)
		}
		switch k {
		case "storage":
			if v != b.Storage {
				b.Server, b.Since = nil, time.Now().UTC().Truncate(time.Second) // nothing is there yet
			}
			b.Storage = v
		case "schedule":
			b.Schedule = strings.ToLower(v)
		case "keep":
			f := strings.Split(v, ",")
			if len(f) != 3 {
				return errors.New("keep is three numbers, daily,weekly,monthly: keep=7,4,6")
			}
			for i, to := range []*int{&b.KeepDaily, &b.KeepWeekly, &b.KeepMonthly} {
				n, err := strconv.Atoi(strings.TrimSpace(f[i]))
				if err != nil {
					return errors.New("keep is three numbers, daily,weekly,monthly: keep=7,4,6")
				}
				*to = n
			}
		case "all":
			if v != "yes" && v != "no" {
				return errors.New("all is yes (every guest on the cluster) or no (the guests HEMB made)")
			}
			b.All = v == "yes"
		default:
			return fmt.Errorf("no setting %s\n%s", k, backupUsage)
		}
	}
	server := false
	if targets, err := proxmox.BackupTargets(ctx, c); err == nil {
		for _, t := range targets {
			server = server || t.ID == b.Storage && t.Type == "pbs"
		}
	}
	b.DefaultKeep(server)
	cfg.Proxmox.Backup = &b
	return nil
}

func chooseBackupServer(ctx context.Context, cfg *config.Config, addr string, sf backupServerFlags, in *bufio.Reader, out io.Writer) error {
	seen, err := proxmox.PeerFingerprint(ctx, "https://"+net.JoinHostPort(addr, proxmox.BackupServerPort))
	if err != nil {
		return fmt.Errorf("can't reach a Proxmox Backup Server at %s: %w", addr, err)
	}
	if sf.fingerprint != "" {
		want, err := proxmox.NormalizeFingerprint(sf.fingerprint)
		if err != nil {
			return err
		}
		if want != seen {
			return fmt.Errorf("%s shows certificate %s, not the one given: nothing was sent", addr, proxmox.FormatFingerprint(seen))
		}
	} else {
		fmt.Fprintf(out, "%s shows this certificate:\n  %s\n", addr, proxmox.FormatFingerprint(seen))
		fmt.Fprintln(out, "Compare it with the backup server's web page: Dashboard > Show Fingerprint.")
		if a := ask(in, "Is it the same? [y/n] ", "y", "yes", "n", "no"); a[0] != 'y' {
			return errors.New("not added: the certificate didn't match, so nothing was sent")
		}
	}
	b := config.ProxmoxBackup{Schedule: "03:30"}
	if cfg.Proxmox.Backup != nil {
		b = *cfg.Proxmox.Backup
	}
	if b.Storage != sf.storage {
		b.Since = time.Now().UTC().Truncate(time.Second)
	}
	b.Storage = sf.storage
	b.Server = &config.ProxmoxBackupServer{Address: addr, Datastore: sf.datastore, Namespace: sf.namespace, Username: sf.user, Fingerprint: seen}
	b.DefaultKeep(true)
	cfg.Proxmox.Backup = &b
	if err := cfg.Validate(); err != nil { // before asking for a password
		return err
	}
	fmt.Fprintln(out, "(the password is shown as you type; it is saved beside the config, mode 0600, and given to Proxmox)")
	pass := prompt(in, "Password of "+sf.user+" (or the token's secret): ")
	if pass == "" {
		return errors.New("no password given")
	}
	return cfg.SetSecret(config.BackupServerSecret, "password", pass)
}

// backups brings the guests' nightly backup in line after guests were made.
func (ga guestApply) backups(cfg config.Config) error {
	if cfg.Proxmox == nil || cfg.Proxmox.Backup == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	mk := proxmox.Maker{Client: ga.client, Log: func(who, msg string) { fmt.Fprintf(ga.out, "%s: %s\n", who, msg) }}
	manual, err := mk.Backups(ctx, cfg)
	for _, m := range manual {
		fmt.Fprintf(ga.out, "needs you  %s\n", m)
	}
	if err != nil {
		return fmt.Errorf("guest backups: %w", err)
	}
	return nil
}
