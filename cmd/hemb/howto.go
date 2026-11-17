package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/help"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// hemb howto [words]: where to change things, for the programs in this home (the web page's Help tab).
func cmdHowto(path string, args []string) error {
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	var p *engine.Plan
	cfg, err := config.Load(path)
	switch {
	case err == nil:
		p = engine.Build(cfg, cat, sysinfo.Read())
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	q := strings.Join(args, " ")
	g := help.Search(help.Build(p, cat), q)
	printHowto(os.Stdout, g, q != "")
	return nil
}

func printHowto(w io.Writer, g help.Guide, searched bool) {
	if len(g.Topics) == 0 {
		fmt.Fprintln(w, "No help matches that yet. Try other words (voice, wake word, library), or hemb howto for the list.")
		return
	}
	if !searched {
		fmt.Fprintln(w, "Help topics (hemb howto <words> shows the answers):")
		for _, t := range g.Topics {
			who := "not in your home yet"
			if len(t.Answers) > 0 {
				var names []string
				for _, a := range t.Answers {
					if !containsStr(names, a.AppName) {
						names = append(names, a.AppName)
					}
				}
				who = strings.Join(names, ", ")
			}
			fmt.Fprintf(w, "  %-48s %s\n", t.Title, who)
		}
		return
	}
	for i, t := range g.Topics {
		if i == 3 {
			fmt.Fprintf(w, "\n(%d more; use more words to narrow it)\n", len(g.Topics)-3)
			return
		}
		fmt.Fprintf(w, "\n%s\n", strings.ToUpper(t.Title))
		if t.Intro != "" {
			fmt.Fprintf(w, "  %s\n", t.Intro)
		}
		for _, a := range t.Answers {
			fmt.Fprintf(w, "\n  %s (on %s)\n", a.AppName, a.Host)
			if a.Where != "" {
				fmt.Fprintf(w, "    %s\n", a.Where)
			}
			if a.URL != "" {
				fmt.Fprintf(w, "    open: %s\n", a.URL)
			}
			for n, s := range a.Steps {
				fmt.Fprintf(w, "    %d. %s\n", n+1, s)
			}
			if o := a.Option; o != nil {
				fmt.Fprintf(w, "    %s: %s now. Change it: %s\n", o.Label, o.Value, o.Command)
			}
		}
		if len(t.Answers) == 0 {
			fmt.Fprintln(w, "  Nothing in your home does this yet.")
			if len(t.CouldAdd) > 0 {
				fmt.Fprintf(w, "  HEMB can add: %s (hemb catalog, hemb add <id>)\n", strings.Join(t.CouldAdd, ", "))
			}
		}
	}
}
