package main

import (
	"flag"
	"fmt"
	"os"
	"os/user"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/events"
)

// recordChanges names who runs this command and has every saved change to the setup written to HEMB's history.
func recordChanges(cmd string) {
	if cmd != "serve" && cmd != "agent" { // those two work for whoever asks them; by themselves they are "HEMB"
		events.Me = events.Who{By: terminalUser() + " (terminal: hemb " + cmd + ")"}
	}
	config.Changed = func(c config.Config, diff []config.Difference, secret string) {
		who, ok := c.Who().(events.Who)
		if !ok {
			who = events.Me
		}
		var changes []events.Change
		for _, d := range diff {
			changes = append(changes, events.Change{What: d.What, Old: d.Old, New: d.New})
		}
		events.Settings(who, changes, secret)
	}
}

// terminalUser is the person at the terminal: who they were before sudo.
func terminalUser() string {
	if u := os.Getenv("SUDO_USER"); u != "" && u != "root" {
		return u
	}
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return "someone"
}

// cmdHistory: hemb history [words] lists what was changed, by whom and how it went, newest last.
func cmdHistory(args []string) error {
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	n := fs.Int("n", 40, "how many entries (0: all)")
	job := fs.String("job", "", "only this job's entries")
	kind := fs.String("kind", "changes", "changes, checks (what the timed checks saw), problems, setting, job, step, access, or all")
	asCSV := fs.Bool("csv", false, "every matching entry, for a spreadsheet")
	asJSON := fs.Bool("json", false, "every matching entry, one JSON object per line")
	var words []string
	for { // flags may come before or after the words
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		words, args = append(words, fs.Arg(0)), fs.Args()[1:]
	}
	q := events.Query{Words: strings.Join(words, " "), Job: *job, Kind: *kind}
	if *kind == "all" {
		q.Kind = ""
	}
	switch {
	case *asCSV:
		return readable(events.WriteCSV(os.Stdout, q))
	case *asJSON:
		return readable(events.WriteJSON(os.Stdout, q))
	}
	q.Limit = max(*n, 0)
	list, more, err := events.Find(q)
	if err != nil {
		return readable(err)
	}
	if len(list) == 0 {
		fmt.Println("Nothing recorded that matches.")
		return nil
	}
	if more {
		fmt.Printf("(older entries match too: -n %d shows more)\n", *n*5)
	}
	for i := len(list) - 1; i >= 0; i-- {
		e := list[i]
		who := e.By
		if e.From != "" {
			who += " from " + e.From
		}
		if who == "" {
			who = "check"
		}
		fmt.Printf("%s  %-9s %s\n", e.Time.Local().Format("2006-01-02 15:04:05"), e.Level, e.Text)
		for _, c := range e.Changes {
			fmt.Printf("%31s- %s\n", "", c)
		}
		line := "by " + who
		if e.Job != "" {
			line += ", job " + e.Job
		}
		fmt.Printf("%31s%s\n", "", line)
	}
	return nil
}

func readable(err error) error {
	if os.IsPermission(err) {
		return fmt.Errorf("%w: run sudo hemb history", err)
	}
	return err
}
