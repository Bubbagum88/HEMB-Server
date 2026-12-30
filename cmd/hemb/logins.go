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

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// hemb logins: the logins people use in the apps of this home (internal/ops/logins.go, docs/logins.md).
//
//	hemb logins                       every app's login, each one checked
//	hemb logins show <id>             the user name and password HEMB keeps for it
//	sudo hemb logins set <id...|all>  a new login, changed in the app and kept by HEMB  [--user NAME] [--generate] [--reset]
//	sudo hemb logins tell <id>        you changed it in the app yourself: give HEMB the new one  [--user NAME]
func cmdLogins(path string, args []string) error {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "", "list", "check":
		return loginsList(path)
	case "show":
		return loginsShow(path, args)
	case "set":
		return loginsSet(path, args, false)
	case "tell":
		return loginsSet(path, args, true)
	}
	return fmt.Errorf("hemb logins [show <id> | set <id...|all> | tell <id>]")
}

func loginsList(path string) error {
	_, _, p, r, err := load(path)
	if err != nil {
		return err
	}
	list := ops.Logins(context.Background(), p, r, true)
	if len(list) == 0 {
		fmt.Println("No app in this home has a login HEMB keeps.")
		return nil
	}
	mark := map[string]string{"ok": "ok", "refused": "WRONG", "unknown": "?", "none": "-", "unchecked": "?"}
	bad := 0
	for _, l := range list {
		user := l.User
		if l.NoUser {
			user = "(password only)"
		}
		fmt.Printf("%-6s %-18s %-20s %s\n", mark[l.State], l.Name, user, l.Detail)
		if l.State == "refused" {
			bad++
		}
	}
	fmt.Println("\nhemb logins show <id> prints a password; sudo hemb logins set <id|all> changes logins.")
	if bad > 0 {
		fmt.Printf("%d login(s) HEMB keeps don't sign in any more: someone changed them in the app, or the app was set up again.\n", bad)
		fmt.Println("If you know the login that works: hemb logins tell <id>. Otherwise: sudo hemb logins set <id> makes a new one (for apps HEMB can change),")
		fmt.Println("and sudo hemb logins set <id> --reset writes it into an app whose password is lost or whose account is locked.")
		for _, l := range list {
			if l.State == "refused" && !l.CanReset && l.Method != "reinstall" && l.Recover != "" {
				fmt.Printf("\n%s, getting back in: %s\n", l.Name, l.Recover)
			}
		}
		fmt.Println("Every app's own way back in: docs/login-recovery.md")
	}
	return nil
}

func loginsShow(path string, args []string) error {
	if len(args) != 1 {
		return errors.New("which app? hemb logins show <id>")
	}
	_, _, p, _, err := load(path)
	if err != nil {
		return err
	}
	user, pw, err := ops.Reveal(p, args[0])
	if err != nil {
		return err
	}
	if user != "" {
		fmt.Println("user:    ", user)
	}
	fmt.Println("password:", pw)
	return nil
}

func loginsSet(path string, args []string, tell bool) error {
	name := "set"
	if tell {
		name = "tell"
	}
	fs := flag.NewFlagSet("logins "+name, flag.ContinueOnError)
	user := fs.String("user", "", "the new user name (default: keep each app's own)")
	generate := fs.Bool("generate", false, "make a new strong password for each app instead of asking for one")
	reset := false
	if !tell {
		fs.BoolVar(&reset, "reset", false, "for a lost password or a locked account: stop the app and write the login into it (apps that can; others change as usual)")
	}
	// flags may come before or after the app names: hemb logins set all --user root
	var ids []string
	for {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		ids, args = append(ids, fs.Arg(0)), fs.Args()[1:]
	}
	if len(ids) == 0 {
		return fmt.Errorf("which apps? hemb logins %s <id...|all>", name)
	}
	_, cat, p, r, err := load(path)
	if err != nil {
		return err
	}
	if len(ids) == 1 && ids[0] == "all" {
		if tell {
			return errors.New("tell HEMB one app's login at a time: hemb logins tell <id>")
		}
		ids = nil
		for _, l := range ops.Logins(context.Background(), p, r, false) {
			ids = append(ids, l.ID)
		}
	}
	if runtime.GOOS == "linux" && os.Geteuid() != 0 {
		for _, n := range p.Nodes {
			if n.Instance.InstallsHere() {
				return fmt.Errorf("a new login is put into effect with an apply, which needs root: sudo hemb logins %s ...", name)
			}
		}
	}
	ch := ops.LoginChange{IDs: ids, User: *user, Generate: *generate && !tell, Tell: tell, Reset: reset}
	if !ch.Generate {
		in := bufio.NewReader(os.Stdin)
		what := "New password"
		if tell {
			what = "The password that works in the app now"
		}
		fmt.Printf("%s for %s (what you type is visible; HEMB keeps it in secrets/ beside hemb.json):\n", what, strings.Join(ids, ", "))
		ch.Password = prompt(in, "Password: ")
		if ch.Password == "" {
			return errors.New("nothing typed; nothing changed")
		}
		if !tell {
			if again := prompt(in, "Again:    "); again != ch.Password {
				return errors.New("the two didn't match; nothing changed")
			}
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	show := func(s ops.StepResult) {
		events.Log(ctx, events.Step, string(s.Outcome.Status), s.Component+": "+s.Label+": "+s.Outcome.Detail)
		fmt.Printf("%-10s %s: %s\n      %s\n", s.Outcome.Status, s.Component, s.Label, s.Outcome.Detail)
		if s.Outcome.Text != "" {
			fmt.Printf("      → %s\n", s.Outcome.Text)
		}
		if s.Outcome.URL != "" {
			fmt.Printf("      → open %s\n", s.Outcome.URL)
		}
	}
	changed, _ := ops.ChangeLogins(ctx, p, r, ch, show)
	if len(changed) == 0 {
		return errors.New("no login changed")
	}
	fmt.Println("\nApplying, so the apps start with their new logins and the links that carry them get them too:")
	if err := cmdApply(path, nil); err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	fmt.Println()
	for _, s := range ops.CheckChanged(ctx, engine.Build(cfg, cat, sysinfo.Read()), r, changed, nil) {
		show(s)
	}
	return nil
}
