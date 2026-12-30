package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"

	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/journal"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// cmdRemove takes an app out of this home and keeps its data: hemb remove <id> [--dry-run] [--yes].
func cmdRemove(path string, args []string) error {
	fs := flag.NewFlagSet("remove", flag.ContinueOnError)
	dry := fs.Bool("dry-run", false, "show what would happen, change nothing")
	yes := fs.Bool("yes", false, "don't ask before removing")
	var id string
	var flags []string
	for _, a := range args { // the id may come before or after the flags
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
		} else if id == "" {
			id = a
		} else {
			return fmt.Errorf("usage: hemb remove <id> [--dry-run] [--yes]")
		}
	}
	if err := fs.Parse(flags); err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("usage: hemb remove <id> [--dry-run] [--yes]")
	}
	cfg, cat, before, r, err := load(path)
	if err != nil {
		return err
	}
	after := engine.Build(ops.Without(cfg, id), cat, sysinfo.Read())
	if !*dry && runtime.GOOS == "linux" && os.Geteuid() != 0 {
		return fmt.Errorf("removing needs root, to take its containers down: sudo hemb remove %s (or --dry-run to preview)", id)
	}
	breaks := ops.Breaks(before, after, id)
	if !*dry && !*yes {
		fmt.Printf("Remove %s from this home? Its containers stop and go; its data, secrets and compose folder stay, so hemb add %s brings it back with its settings.\n", id, id)
		for _, b := range breaks {
			fmt.Println("  •", b.String())
		}
		if a := strings.ToLower(prompt(bufio.NewReader(os.Stdin), "Remove it? [y/N] ")); a != "y" && a != "yes" {
			fmt.Println("Left as it is.")
			return nil
		}
	}
	r.DryRun = *dry
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var jr *journal.Journal
	if !*dry {
		jr = startJournal(path, journal.Remove, []string{id}, nil)
		defer func() { jr.Finish(ctx.Err() != nil) }()
	}
	lctx, quiet := showLive(ctx)
	defer quiet()
	_, err = ops.Remove(lctx, before, after, r, cat, id, func(s ops.StepResult) {
		journalStep(jr, s)
		fmt.Printf("%-10s %s: %s\n      %s\n", s.Outcome.Status, s.Component, s.Label, s.Outcome.Detail)
		if s.Outcome.Status == verbs.Manual {
			if s.Outcome.Text != "" {
				fmt.Printf("      → %s\n", s.Outcome.Text)
			}
			if s.Outcome.URL != "" {
				fmt.Printf("      → open %s\n", s.Outcome.URL)
			}
		}
	})
	if err == nil && !*dry {
		keepCopy(path)
	}
	return err
}
