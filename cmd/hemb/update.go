package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/paths"
	"github.com/Bubbagum88/hemb-server/internal/selfupdate"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

const updateUsage = `  sudo hemb update                 fetch HEMB's newest code, build it, put it in place and restart the page
  sudo hemb update --src DIR       the source folder (default: the last one used, $HEMB_SRC, or /opt/hemb)
  sudo hemb update --file PATH     put a build made on another computer in place instead (copied here first)
  sudo hemb update --force         build again even when the code didn't change
  sudo hemb update --rollback      go back to the build before the last update`

func cmdUpdate(path string, args []string) error {
	return update(path, args, os.Stdout)
}

func update(path string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.Usage = func() { fmt.Fprintln(out, "usage:\n"+updateUsage) }
	src := fs.String("src", "", "HEMB's source folder (a git checkout)")
	file := fs.String("file", "", "a build of HEMB copied to this machine")
	force := fs.Bool("force", false, "build even when the code didn't change")
	rollback := fs.Bool("rollback", false, "go back to the build before the last update")
	noRestart := fs.Bool("no-restart", false, "don't restart HEMB's page")
	if err := fs.Parse(args); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return fmt.Errorf("can't tell where this program is: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute) // a Core 2 builds slowly
	defer cancel()
	say := func(s string) { fmt.Fprintln(out, "  "+s) }
	if *rollback {
		return selfupdate.Rollback(ctx, exe, !*noRestart, say)
	}
	state := paths.State(path)
	o := selfupdate.Options{Exe: exe, File: *file, Current: version, Force: *force, Cache: selfupdate.CacheDir(state),
		LowRAM: lowRAM(), Restart: !*noRestart}
	if o.File == "" {
		o.Src = selfupdate.Source(state, *src)
		if o.Src == "" {
			return fmt.Errorf("no HEMB source code found (looked at $HEMB_SRC and %s). Point at it with --src DIR, or build on another computer and use --file PATH", selfupdate.DefaultSource)
		}
	}
	fmt.Fprintln(out, "Updating HEMB "+version)
	res, err := selfupdate.Update(ctx, o, say)
	if err != nil {
		events.Record(events.Me, events.Event{Kind: events.Job, Level: "failed", Text: "updating HEMB failed: " + err.Error()})
		return err
	}
	if o.Src != "" {
		_ = selfupdate.Remember(state, o.Src)
	}
	if res.Changed {
		events.Record(events.Me, events.Event{Kind: events.Job, Level: "done", Text: "HEMB updated from " + res.Old + " to " + res.New})
		fmt.Fprintln(out, "HEMB is now "+res.New+". Your settings and apps were not touched.")
	}
	if res.Note != "" {
		fmt.Fprintln(out, res.Note)
	}
	return nil
}

// lowRAM: under about 1.5 GB, go builds one package at a time so the build isn't ended for memory.
func lowRAM() bool {
	m := sysinfo.Read().RAMMB
	return m > 0 && m < 1536
}
