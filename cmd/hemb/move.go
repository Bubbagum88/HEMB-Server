package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"

	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

const moveUsage = "usage: hemb move <id> --to <host|local> [--dry-run] [--yes]"

// cmdMove moves an app HEMB installed to another machine: hemb move <id> --to <host|local>.
func cmdMove(path string, args []string) error {
	fs := flag.NewFlagSet("move", flag.ContinueOnError)
	to := fs.String("to", "", "the paired machine to move it to, or local for this one")
	dry := fs.Bool("dry-run", false, "show what would happen, change nothing")
	yes := fs.Bool("yes", false, "don't ask first")
	var id string
	var flags []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--to" || a == "-to":
			if i+1 < len(args) {
				flags = append(flags, a, args[i+1])
				i++
			}
		case strings.HasPrefix(a, "-"):
			flags = append(flags, a)
		case id == "":
			id = a
		default:
			return errors.New(moveUsage)
		}
	}
	if err := fs.Parse(flags); err != nil {
		return err
	}
	if id == "" || *to == "" {
		return errors.New(moveUsage)
	}
	cfg, cat, _, r, err := load(path)
	if err != nil {
		return err
	}
	mp, err := ops.PlanMove(cfg, cat, id, *to)
	if err != nil {
		return err
	}
	if !*dry && mp.From == "" && runtime.GOOS == "linux" && os.Geteuid() != 0 {
		return fmt.Errorf("moving needs root, to take its containers down here: sudo hemb move %s --to %s", id, *to)
	}
	if !*dry && !*yes {
		fmt.Printf("Move %s from %s to %s? It stops now and starts again there after hemb apply.\n", id, mp.FromName, mp.ToName)
		for _, f := range mp.Folders {
			fmt.Printf("  data: %s -> %s\n", f.From, f.To)
		}
		if a := strings.ToLower(prompt(bufio.NewReader(os.Stdin), "Move it? [y/N] ")); a != "y" && a != "yes" {
			fmt.Println("Left as it is.")
			return nil
		}
	}
	r.DryRun = *dry
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	_, ready, err := ops.Move(ctx, cfg, cat, r, mp, func(s ops.StepResult) {
		fmt.Printf("%-10s %s: %s\n      %s\n", s.Outcome.Status, s.Component, s.Label, s.Outcome.Detail)
		if s.Outcome.Status == verbs.Manual && s.Outcome.Text != "" {
			for _, l := range strings.Split(s.Outcome.Text, "\n") {
				fmt.Printf("      → %s\n", l)
			}
		}
	})
	if err != nil || *dry {
		return err
	}
	if !ready {
		return nil
	}
	fmt.Println("\nInstalling it on", mp.ToName, "and pointing its links there:")
	return cmdApply(path, nil)
}
