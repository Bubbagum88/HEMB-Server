package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/migrate"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

const migrateUsage = "usage: hemb migrate <from> <to> [--dry-run] [--yes] [--only libraries,users,watched] [--map /old=/new] [--user old=new] [--json]"

// listFlag collects a flag given more than once (--map, --user).
type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// cmdMigrate moves libraries, users and watch history from one program to another: hemb migrate plex jellyfin.
func cmdMigrate(path string, args []string) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	dry := fs.Bool("dry-run", false, "show the move, change nothing")
	yes := fs.Bool("yes", false, "don't ask before moving")
	only := fs.String("only", "", "the parts to move: libraries, users, watched (comma-separated)")
	asJSON := fs.Bool("json", false, "print the plan as JSON and stop")
	var maps, users listFlag
	fs.Var(&maps, "map", "a folder whose name differs on the new program: /old=/new (again for more)")
	fs.Var(&users, "user", "a user who already has an account on the new program under another name: old=new (again for more)")
	var ids, flags []string
	for i := 0; i < len(args); i++ { // the ids may come before or after the flags
		a := args[i]
		switch {
		case !strings.HasPrefix(a, "-"):
			ids = append(ids, a)
		case !strings.Contains(a, "=") && (a == "--only" || a == "--map" || a == "--user" || a == "-only" || a == "-map" || a == "-user") && i+1 < len(args):
			flags = append(flags, a, args[i+1])
			i++
		default:
			flags = append(flags, a)
		}
	}
	if err := fs.Parse(flags); err != nil {
		return err
	}
	if len(ids) != 2 {
		return errors.New(migrateUsage)
	}
	o := migrate.Options{Users: map[string]string{}}
	if *only != "" {
		o.Only = map[string]bool{}
		for _, k := range strings.Split(*only, ",") {
			k = strings.TrimSpace(k)
			known := false
			for _, want := range migrate.Kinds {
				known = known || k == want
			}
			if !known {
				return fmt.Errorf("--only takes %s, not %q", strings.Join(migrate.Kinds, ", "), k)
			}
			o.Only[k] = true
		}
	}
	for _, m := range maps {
		pm, err := migrate.ParsePathMap(m)
		if err != nil {
			return err
		}
		o.Paths = append(o.Paths, pm)
	}
	for _, u := range users {
		from, to, ok := strings.Cut(u, "=")
		if !ok || from == "" || to == "" {
			return fmt.Errorf("--user wants old=new, like isaac=admin (got %q)", u)
		}
		o.Users[from] = to
	}

	cfg, cat, p, r, err := load(path)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	readCtx, cancel := context.WithTimeout(ctx, time.Minute)
	m, err := migrate.Plan(readCtx, p, cat, r, ids[0], ids[1], o)
	cancel()
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(m)
	}
	printMove(m)
	if !*dry && runtime.GOOS == "linux" && os.Geteuid() != 0 {
		return fmt.Errorf("moving needs root, to keep new passwords beside the config and run the watch-history container: sudo hemb migrate %s %s (or --dry-run to preview)", ids[0], ids[1])
	}
	if !*dry && !*yes {
		fmt.Printf("\nYour media files aren't touched: %s gets the same folders, read-only. %s keeps running until you remove it.\n",
			m.To.Component.Name, m.From.Component.Name)
		if a := strings.ToLower(prompt(bufio.NewReader(os.Stdin), "Move now? [y/N] ")); a != "y" && a != "yes" {
			fmt.Println("Nothing changed.")
			return nil
		}
	}
	fmt.Println()
	r.DryRun = *dry
	results := m.Run(ctx, p, r, cfg.SetSecret, o, func(s migrate.Result) {
		fmt.Printf("%-10s %s\n      %s\n", s.Outcome.Status, s.Label, s.Outcome.Detail)
		if s.Outcome.Status == verbs.Manual {
			if s.Outcome.Text != "" {
				fmt.Printf("      → %s\n", s.Outcome.Text)
			}
			if s.Outcome.URL != "" {
				fmt.Printf("      → open %s\n", s.Outcome.URL)
			}
		}
	})
	fmt.Printf("\n%s\n", migrate.Summary(results))
	if !*dry {
		fmt.Printf("When you're happy with %s: sudo hemb remove %s (its settings and data stay, in case).\n", m.To.Component.Name, m.From.Component.ID)
	}
	return nil
}

func printMove(m *migrate.Move) {
	fmt.Printf("Move from %s to %s\n", m.From.Component.Name, m.To.Component.Name)
	if len(m.Libraries) > 0 {
		fmt.Println("\nLibraries:")
		for _, l := range m.Libraries {
			switch {
			case l.Skip != "":
				fmt.Printf("  ! %s: not moved: %s\n", l.Name, l.Skip)
			case l.Into == l.Name:
				fmt.Printf("  = %s: already there\n", l.Name)
			case l.Into != "":
				fmt.Printf("  = %s: already there as %s\n", l.Name, l.Into)
			default:
				fmt.Printf("  + %s (%s): %s\n", l.Name, l.Type, strings.Join(l.Paths, ", "))
			}
		}
	}
	if len(m.Users) > 0 {
		fmt.Println("\nUsers:")
		for _, u := range m.Users {
			switch {
			case u.Skip != "":
				fmt.Printf("  ! %s: not moved: %s\n", u.Name, u.Skip)
			case u.Into == u.Name:
				fmt.Printf("  = %s: already there\n", u.Name)
			case u.Into != "":
				fmt.Printf("  = %s: already there as %s\n", u.Name, u.Into)
			default:
				fmt.Printf("  + %s\n", u.Name)
			}
		}
	}
	if m.Tool != nil {
		fmt.Printf("\nWatch history: copied once by %s (%s), every user\n", m.Tool.Name, m.Tool.Homepage)
	}
	if len(m.Notes) > 0 {
		fmt.Println("\nGood to know:")
		for _, n := range m.Notes {
			fmt.Println("  •", n)
		}
	}
}
