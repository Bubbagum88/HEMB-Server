// hemb: sets up home entertainment, media and assistant software and keeps it connected.
//
//	hemb setup                asks what's already on the network (nothing / running / a reinstall), writes the config
//	hemb scan                 find the pieces already on the home network [--write] [192.168.1.0/24]
//	hemb voice adopt          take over a voice assistant Home Assistant already runs (docs/voice-adopt.md)
//	hemb devices              speakers, TVs and Cast devices; add them to Home Assistant [--listen] [add <n|all>]
//	hemb plan                 the components and the routes between them
//	hemb check                test every component and route; says which link is broken
//	sudo hemb apply           install what's marked for this machine and wire every route [--dry-run] [--prune]
//	sudo hemb remove <id>     take an app out: its containers go, its data stays [--dry-run] [--yes]
//	sudo hemb resume          finish the job a power cut, crash or Ctrl-C cut off [--dismiss]
//	sudo hemb migrate <a> <b> move libraries, users and watch history from one program to another (docs/migrate.md)
//	hemb serve                the web page: setup wizard and dashboard  [--listen :8780]
//	sudo hemb service install run the web page at boot, and again if it stops [remove] [status]
//	sudo hemb update          build HEMB's newest code, put it in place, restart the page [--file PATH] [--rollback]
//	hemb link                 the sign-in link for the web page
//	hemb history [words]      what was changed, by whom, and how it went [--job ID] [--csv] [--json]
//	hemb catalog              software HEMB knows
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/changelock"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/journal"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/paths"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
	"github.com/Bubbagum88/hemb-server/internal/setupcopy"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
	"github.com/Bubbagum88/hemb-server/internal/voice"
	"github.com/Bubbagum88/hemb-server/internal/web"
)

var version = "dev"

func main() {
	log.SetFlags(0)
	path := paths.Config()
	state := paths.State(path)
	events.KeepIn(filepath.Join(state, "events.jsonl"))
	web.LastApplyFile = filepath.Join(state, "last-apply.json")
	verbs.SentFile = filepath.Join(state, "secrets-sent.json") // fingerprints of passwords HEMB gave programs (verbs/sent.go)
	ops.Version = version
	ops.CopyData = ops.CopyByAgents // hemb move copies the data machine to machine
	if len(os.Args) < 2 {
		usage(os.Stdout)
		return
	}
	cmd, args := os.Args[1], os.Args[2:]
	recordChanges(cmd)
	lock, err := takeChangeLock(state, cmd, args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "hemb:", err)
		os.Exit(1)
	}
	switch cmd {
	case "setup", "init":
		err = cmdSetup(path)
	case "add":
		err = cmdAdd(path, args)
	case "options":
		err = cmdOptions(path, args)
	case "scan":
		err = cmdScan(path, args)
	case "plan":
		err = cmdPlan(path)
	case "check":
		err = cmdCheck(path, args)
	case "apply":
		err = cmdApply(path, args)
	case "remove":
		err = cmdRemove(path, args)
	case "move":
		err = cmdMove(path, args)
	case "resume":
		err = cmdResume(path, args)
	case "migrate":
		err = cmdMigrate(path, args)
	case "serve":
		err = cmdServe(path, args)
	case "service":
		err = cmdService(path, args)
	case "update":
		err = cmdUpdate(path, args)
	case "catalog":
		err = cmdCatalog()
	case "history":
		err = cmdHistory(args)
	case "howto":
		err = cmdHowto(path, args)
	case "stacks":
		err = cmdStacks(path, args)
	case "link":
		err = cmdLink(path, args)
	case "password":
		err = cmdPassword(path, args)
	case "logins":
		err = cmdLogins(path, args)
	case "voice":
		err = cmdVoice(path, args)
	case "devices":
		err = cmdDevices(path, args)
	case "login":
		err = cmdLogin(path, args)
	case "agent":
		err = cmdAgent(path, args)
	case "share":
		err = cmdShare(path, args)
	case "proxmox":
		err = cmdProxmox(path, args)
	case "machine":
		if len(args) == 0 {
			cmdMachine(path)
		} else {
			err = cmdMachines(path, args)
		}
	case "version", "--version":
		fmt.Println("hemb", version)
	case "help", "-h", "--help":
		usage(os.Stdout)
	default:
		usage(os.Stderr)
		os.Exit(2)
	}
	lock.Release()
	if why := events.Problem(); why != "" {
		fmt.Fprintln(os.Stderr, "hemb: what this did couldn't be written to HEMB's history:", why)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "hemb:", err)
		os.Exit(1)
	}
}

// cmdMachine prints what this machine is and what HEMB read from it: Docker, graphics, free space where the
// config puts things.
func cmdMachine(path string) {
	i := sysinfo.Read()
	fmt.Printf("%s: %s, %d cores, %d MB RAM, %s, %s (x86-64-v2: %v)\n", i.Hostname, i.CPUModel, i.Cores, i.RAMMB, i.Arch, i.OS, i.X86V2())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	d := sysinfo.ReadDocker(ctx)
	switch {
	case !d.Installed:
		fmt.Println("Docker: not installed")
	case !d.Reachable:
		fmt.Printf("Docker: installed, not reachable (%s); Compose: %s\n", d.Problem, orNone(d.Compose))
	default:
		mode := "rootful"
		if d.Rootless {
			mode = "rootless"
		}
		fmt.Printf("Docker: %s (%s); Compose: %s\n", d.Version, mode, orNone(d.Compose))
	}
	g := i.Graphics
	switch {
	case len(g.RenderNodes) > 0:
		fmt.Printf("Graphics: %s, group %d", strings.Join(g.RenderNodes, ", "), g.RenderGID)
	case g.DRI:
		fmt.Print("Graphics: /dev/dri without a render node")
	default:
		fmt.Print("Graphics: no /dev/dri")
	}
	if g.NVIDIA {
		fmt.Printf("; NVIDIA driver loaded, Container Toolkit: %v", g.NVIDIAToolkit)
	}
	fmt.Println()
	cfg, err := config.Load(path)
	if err != nil {
		cfg = config.Default()
	}
	for _, f := range []struct{ name, dir string }{{"app data", cfg.DataDir}, {"media", cfg.MediaDir}, {"downloads", cfg.DownloadsDir}} {
		if f.dir == "" {
			continue
		}
		if gb := sysinfo.FreeGB(f.dir); gb >= 0 {
			fmt.Printf("Free for %s: %d GB (%s)\n", f.name, gb, f.dir)
		}
	}
	if cat, err := catalog.Load(); err == nil {
		r := voice.Recommend(cat, i, cfg.Voice)
		fmt.Printf("Voice: %s profile. %s\n", r.Profile.Name, strings.Join(r.Why, " "))
		if r.STT != nil && r.TTS != nil {
			fmt.Printf("  speech-to-text %s, voice %s, agent: %s\n", r.STT.Engine, r.TTS.Engine, r.Profile.Agent)
		}
		for _, n := range append(r.Notes, r.Problem) {
			if n != "" {
				fmt.Println("  " + n)
			}
		}
	}
}

func orNone(s string) string {
	if s == "" {
		return "missing"
	}
	return s
}

func usage(w io.Writer) {
	fmt.Fprintf(w, `hemb: set up home entertainment, media and assistant software, and keep it connected

  hemb setup           start here: fresh home, things already running, or a reinstall of a mesh
  hemb scan            find what's already running on the home network  [--write] [192.168.1.0/24]
  hemb add <id>        add a program: installed here if HEMB can, else  hemb add <id> <address or url>;
                       hemb add <id> --on <host> installs it on a paired machine
  hemb share           NAS folders mounted for the apps: hemb share add nas.lan:/volume1/media /mnt/media
  hemb agent           run on another machine so this HEMB can install there (hemb agent code: a new pairing code)
  hemb login <id>      save the API key HEMB uses for a program, and test it  [--forget]
  hemb options <id>    show a program's install options; change one: hemb options <id> name=value
  hemb stacks          Docker Compose projects already on this machine, and the programs HEMB knows in them;
                       --adopt asks, one by one, whether HEMB should connect to them (it never changes them)
  hemb voice adopt     take over the voice assistant Home Assistant already runs: keeps your pipeline and
                       its agent, connects the speech programs where they run (it changes nothing in HA)
  hemb voice phrases   sentences for Home Assistant, like "play the movie Up on the TV": on [name], off <name>
  hemb devices         speakers, TVs and Cast devices Home Assistant found; add makes them players
                       [--listen [192.168.1.0/24]] asks your listed networks too; add <n|all>; ignore <n>
  hemb plan            the components and the routes between them
  hemb check           test every component and route; names the broken link  [--json]
  sudo hemb apply      install what's marked for this machine, wire every route  [--dry-run] [--prune]
  sudo hemb remove <id>  take an app out: its containers go, its data and settings stay  [--dry-run] [--yes]
  sudo hemb move <id> --to <host|local>  move an app HEMB installed to another paired machine, with its data
  sudo hemb resume     finish the apply, removal or guest making that a power cut, crash or Ctrl-C cut off  [--dismiss]
  sudo hemb migrate <from> <to>  move libraries, users and watch history: hemb migrate plex jellyfin
                       [--dry-run] [--yes] [--only libraries,users,watched] [--map /old=/new] [--user old=new]
  hemb serve           the web page: setup wizard and dashboard  [--listen :8780]
  sudo hemb service install  run the page at boot after Docker, and again if it stops  [--listen :8780]; remove; status
  sudo hemb update     fetch HEMB's newest code, build it, put it in place and restart the page; apps untouched
                       [--src DIR] [--file PATH (a build from another computer)] [--force] [--rollback]
  hemb link            the sign-in link for the web page (it carries the access key)
  hemb password        the user name and password for the web page, so you sign in without a link  [--user NAME] [--off]
  hemb logins          your logins in the apps, each one checked; show <id> prints one;
                       sudo hemb logins set <id...|all> changes them in the apps [--user NAME] [--generate] [--reset];
                       sudo hemb logins tell <id> after you changed one in the app yourself
  hemb catalog         software HEMB knows how to install and connect
  hemb history [words] what was changed, by whom, and how it went  [--job ID] [--kind problems] [--csv] [--json]
  hemb howto [words]   where to change things in your apps: hemb howto change the voice
  hemb machine         what this machine is; hemb machine list / set <host> key=value: the other machines
  hemb proxmox         a Proxmox VE host or cluster: connect, facts (docs/proxmox.md)
  hemb version

Config file: %s
(HEMB_CONFIG=<path> uses another one; a hemb.json in the current folder wins over the default.)
`, paths.Config())
}

func load(path string) (config.Config, *catalog.Catalog, *engine.Plan, *verbs.Runner, error) {
	cfg, err := config.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil, nil, nil, fmt.Errorf("no config at %s yet: run hemb setup", path)
	} else if err != nil {
		return cfg, nil, nil, nil, err
	}
	cat, err := catalog.Load()
	if err != nil {
		return cfg, nil, nil, nil, err
	}
	p := engine.Build(cfg, cat, sysinfo.Read())
	r := verbs.New(ha.New(cfg.HA.URL, cfg.Token()), cfg.StackDir, false)
	return cfg, cat, p, r, nil
}

func cmdPlan(path string) error {
	_, _, p, _, err := load(path)
	if err != nil {
		return err
	}
	places := p.Places()
	for i, pl := range places {
		if pl.Local && len(pl.Nodes) == 0 && len(places) > 1 {
			continue
		}
		if i > 0 {
			fmt.Println()
		}
		head := pl.Label()
		if pl.Local && p.Cfg.ServerIP != "" {
			head += " (" + p.Cfg.ServerIP + ")"
		}
		if facts := placeFacts(p, pl); facts != "" {
			head += ": " + facts
		}
		fmt.Println(head)
		for _, n := range pl.Nodes {
			where := ""
			if n.Instance.InstallsHere() {
				where = "HEMB installs it here"
			} else if n.Instance.Install {
				where = "HEMB installs it there, through its agent"
			}
			if n.Instance.Stack != "" {
				where = "in the Compose project " + n.Instance.Stack + ", left as it is"
			}
			if u := n.Instance.ParsedURL(); u != nil {
				where = n.Instance.URL
			}
			fmt.Printf("  %-22s %s\n", n.Component.Name, where)
		}
	}
	fmt.Println("\nRoutes:")
	for _, r := range p.Routes {
		mark := "  "
		if r.Provider == nil {
			mark = "! "
		}
		across := ""
		if r.CrossMachine() {
			across = "  [between machines: " + r.Provider.Host + ":" + strconv.Itoa(r.Endpoint.Port) + "]"
		}
		fmt.Printf("  %s%s%s\n", mark, r.Name(), across)
		if len(r.Choices) > 1 {
			fmt.Printf("      choices: %s (pick with \"use\": {\"%s\": \"<id>\"})\n", strings.Join(r.Choices, ", "), r.Need.Kind)
		}
	}
	for _, w := range p.Warnings {
		fmt.Println("\nwarning:", w)
	}
	for _, u := range p.Unknown {
		fmt.Println("\nnot in the catalog:", u)
	}
	return nil
}

func cmdCheck(path string, args []string) error {
	_, _, p, r, err := load(path)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rep := ops.Check(ctx, p, r)
	if len(args) > 0 && args[0] == "--json" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	bad := 0
	if len(rep.Host) > 0 {
		fmt.Println("This machine:")
		for _, h := range rep.Host {
			fmt.Printf("  %s %s: %s\n", mark(h.OK), h.Name, h.Detail)
			if !h.OK {
				bad++
				if h.Fix != "" {
					fmt.Printf("      fix: %s\n", h.Fix)
				}
			}
		}
		fmt.Println()
	}
	if b := rep.GuestBackups; b != nil {
		bad += printGuestBackups(os.Stdout, *b)
		fmt.Println()
	}
	bad += printRecovery(rep.Recovery)
	fmt.Println("Components:")
	for _, n := range rep.Nodes {
		if !n.Checked && n.Docker == nil {
			continue
		}
		if n.Checked {
			fmt.Printf("  %s %-22s %s\n", mark(n.Result.OK), n.Name, n.Result.Detail)
			if !n.Result.OK {
				bad++
			}
		} else {
			fmt.Printf("  %s %-22s %s\n", mark(n.Docker.OK), n.Name, "(no check of its own)")
		}
		if d := n.Docker; d != nil && (!d.OK || d.Detail != "running" && !strings.HasPrefix(d.Detail, "all ")) {
			fmt.Printf("      %s Docker: %s\n", mark(d.OK), d.Detail)
			if !d.OK {
				if !n.Checked || n.Result.OK { // one problem per app: a down app that's also stopped is one thing to fix
					bad++
				}
				if d.Fix != "" {
					fmt.Printf("      fix: %s\n", d.Fix)
				}
			}
		}
		if n.Login != nil {
			fmt.Printf("      %s API login: %s\n", mark(n.Login.OK), n.Login.Detail)
			if !n.Login.OK && n.Result.OK {
				bad++
			}
		} else if n.LoginHint != "" {
			fmt.Printf("      tip: %s\n", n.LoginHint)
		}
	}
	fmt.Println("\nRoutes:")
	for _, rt := range rep.Routes {
		fmt.Printf("  %s %s\n", mark(rt.OK), rt.Name)
		if !rt.OK {
			if !rt.Optional {
				bad++
			}
			fmt.Printf("      broken at: %s\n", rt.BrokenAt)
			for _, l := range rt.Links {
				if !l.Result.OK {
					fmt.Printf("      %s\n", l.Result.Detail)
				}
			}
			if rt.FixURL != "" {
				fmt.Printf("      fix it here: %s\n", rt.FixURL)
			}
		}
	}
	if len(rep.Leftover) > 0 {
		fmt.Println("\nLeft over (links HEMB made that nothing wants any more; hemb apply --prune takes them down):")
		for _, l := range rep.Leftover {
			fmt.Printf("  • %s → %s %s: %s\n", l.Provider, l.Consumer, l.Kind, l.Why)
		}
	}
	if len(rep.LeftoverStacks) > 0 {
		fmt.Println("\nLeft over on this machine (HEMB's own, not in the config):")
		for _, l := range rep.LeftoverStacks {
			fmt.Printf("  • %s: %s\n      %s\n", l.ID, l.Why, l.Fix)
		}
	}
	if len(rep.HABroken) > 0 {
		fmt.Println("\nHome Assistant integrations that don't work (hemb apply points the ones HEMB links at the program again):")
		for _, e := range rep.HABroken {
			why := e.Reason
			if why == "" {
				why = e.State
			}
			fmt.Printf("  ✗ %s (%s): %s\n", e.Title, e.Domain, why)
			bad++
		}
	}
	for _, w := range rep.Warnings {
		fmt.Println("\nwarning:", w)
	}
	if bad > 0 {
		return fmt.Errorf("%d problem(s)", bad)
	}
	optional := 0
	for _, rt := range rep.Routes {
		if !rt.OK {
			optional++
		}
	}
	if optional > 0 {
		fmt.Printf("\nEverything needed is connected; %d optional connection(s) above still need you.\n", optional)
		return nil
	}
	fmt.Println("\nEverything is connected.")
	return nil
}

// printRecovery prints the power-cut section and returns how many things won't come back by themselves.
func printRecovery(r *ops.Recovery) int {
	if r == nil || len(r.Checks) == 0 && len(r.Down) == 0 {
		return 0
	}
	fmt.Println("After a power cut:")
	if r.Settling {
		fmt.Printf("  This machine started %d minutes ago: apps that don't answer yet may still be starting.\n", r.UpSec/60)
	}
	for _, c := range r.Checks {
		sym := map[string]string{"ok": "✓", "warn": "!", "bad": "✗"}[c.Status]
		fmt.Printf("  %s %s: %s\n", sym, c.Name, c.Detail)
		if c.Status != "ok" && c.Fix != "" {
			fmt.Printf("      fix: %s\n", c.Fix)
		}
	}
	for _, m := range r.Down {
		label := m.Host
		if m.Name != "" {
			label = m.Name + " (" + m.Host + ")"
		}
		fmt.Printf("  ✗ %s answers nothing (%s): it may be off\n      fix: %s\n", label, strings.Join(m.Apps, ", "), m.Fix)
	}
	fmt.Println()
	return r.Bad()
}

func mark(ok bool) string {
	if ok {
		return "✓"
	}
	return "✗"
}

func cmdApply(path string, args []string) error {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	dry := fs.Bool("dry-run", false, "show what would happen, change nothing")
	prune := fs.Bool("prune", false, "also take down links HEMB made that nothing wants any more (hemb check lists them)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, cat, p, r, err := load(path)
	if err != nil {
		return err
	}
	// apps planned into guests on a Proxmox cluster never install here while their guest isn't made yet
	if run, waiting := proxmox.Waiting(cfg); len(waiting) > 0 {
		fmt.Printf("%s wait for their guests on the Proxmox cluster: run hemb proxmox apply first, it makes them.\n\n", strings.Join(waiting, ", "))
		p = engine.Build(run, cat, sysinfo.Read())
	}
	if !*dry && runtime.GOOS != "linux" {
		for _, n := range p.Nodes {
			if n.Instance.InstallsHere() {
				return fmt.Errorf("%s is marked install, and HEMB installs only on Linux servers; run apply there (scan, plan, check and serve work here)", n.Instance.ID)
			}
		}
	} else if !*dry && os.Geteuid() != 0 {
		needsRoot := false
		for _, n := range p.Nodes {
			needsRoot = needsRoot || n.Instance.InstallsHere()
		}
		if needsRoot {
			return fmt.Errorf("installing needs root: sudo hemb apply (or --dry-run to preview)")
		}
	}
	r.DryRun = *dry
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var jr *journal.Journal // on the disk as it goes, so hemb resume and the dashboard can finish a cut-off apply
	if !*dry {
		jr = startJournal(path, journal.Apply, nil, args)
	}
	var manual, failed int
	show := func(s ops.StepResult) {
		journalStep(jr, s)
		fmt.Printf("%-10s %s: %s\n      %s\n", s.Outcome.Status, s.Component, s.Label, s.Outcome.Detail)
		if s.Outcome.Status == verbs.Failed {
			failed++
			if s.Outcome.Text != "" {
				fmt.Printf("      → %s\n", s.Outcome.Text)
			}
			if s.Outcome.Log != "" {
				fmt.Printf("      its log ends with:\n        %s\n", strings.ReplaceAll(s.Outcome.Log, "\n", "\n        "))
			}
		}
		if s.Outcome.Status == verbs.Manual {
			manual++
			if s.Outcome.Text != "" {
				fmt.Printf("      → %s\n", s.Outcome.Text)
			}
			if s.Outcome.URL != "" {
				fmt.Printf("      → open %s\n", s.Outcome.URL)
			}
		}
	}
	ctx, quiet := showLive(events.With(ctx, jr.Who()))
	p.Cfg = p.Cfg.For(jr.Who())
	results := ops.Apply(ctx, p, r, show)
	if *prune {
		results = append(results, ops.Prune(ctx, p, r, cat, show)...)
	} else if left := ops.Leftovers(p); len(left) > 0 {
		fmt.Printf("\n%d link(s) HEMB made aren't wanted any more (hemb check lists them); hemb apply --prune takes them down.\n", len(left))
	}
	quiet()
	jr.Finish(ctx.Err() != nil)
	if !*dry {
		if b, err := json.MarshalIndent(ops.WithoutLogs(results), "", "  "); err == nil {
			_ = os.MkdirAll(filepath.Dir(web.LastApplyFile), 0o755)
			_ = atomicfile.Write(web.LastApplyFile, b, 0o644)
		}
		keepCopy(path)
	}
	if ctx.Err() != nil {
		fmt.Println("\nStopped. What's done stays; sudo hemb resume finishes the rest.")
		return nil
	}
	if failed > 0 {
		fmt.Printf("\n%d step(s) failed (listed above, with why). Once that's sorted, run hemb apply again: what's done is left alone.\n", failed)
	}
	if manual > 0 {
		fmt.Printf("\n%d step(s) need you (listed above, and on the web page under 'Needs you'). Then: hemb check\n", manual)
	} else if !*dry && failed == 0 {
		fmt.Println("\nDone. Next: hemb check")
	}
	return nil
}

// keepCopy puts a copy of the setup beside the apps' data after a change, so a rebuild can bring it back.
func keepCopy(path string) {
	if err := setupcopy.Save(path); err != nil {
		fmt.Fprintf(os.Stderr, "note: couldn't keep a copy of HEMB's setup with the apps' data (a rebuild needs it): %v\n", err)
	}
}

// keyPath is the web page's access key, beside the config like the other secrets.
func keyPath(path string) string { return filepath.Join(filepath.Dir(path), "web-key") }

func cmdServe(path string, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	listen := fs.String("listen", ":8780", "address for the web page (127.0.0.1:8780: this machine only)")
	every := fs.Duration("every", 5*time.Minute, "how often to re-check every route")
	remote := fs.Bool("allow-remote", false, "also answer clients outside the home network (still needs the key)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// no config yet is fine: the page opens on the setup wizard
	if _, _, _, _, err := load(path); err != nil && !strings.Contains(err.Error(), "no config at") {
		return err
	}
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	key, err := web.LoadOrCreateKey(keyPath(path))
	if err != nil {
		return fmt.Errorf("access key: %w", err)
	}
	cfg, _ := config.Load(path)
	srv := &web.Server{Key: key, AllowRemote: *remote,
		Plan: func() (*engine.Plan, error) {
			c, err := config.Load(path)
			if err != nil {
				return nil, err
			}
			return engine.Build(c, cat, sysinfo.Read()), nil
		},
		Runner: verbs.New(ha.New(cfg.HA.URL, cfg.Token()), cfg.StackDir, false), Catalog: cat, Sys: sysinfo.Read(), Version: version, ConfigPath: path,
		LockPath: changelock.For(paths.State(path)),
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return srv.Run(ctx, *listen, *every)
}

// hemb link: the sign-in links for the web page (the key is made the first time).
func cmdLink(path string, args []string) error {
	fs := flag.NewFlagSet("link", flag.ContinueOnError)
	listen := fs.String("listen", ":8780", "the address hemb serve listens on")
	if err := fs.Parse(args); err != nil {
		return err
	}
	key, err := web.LoadOrCreateKey(keyPath(path))
	if err != nil {
		return fmt.Errorf("access key (%s): %w", keyPath(path), err)
	}
	fmt.Println("Open one of these in a browser on the home network (the link signs you in; keep it private):")
	for _, l := range web.Links(*listen, key) {
		fmt.Println(" ", l)
	}
	fmt.Printf("\nThe key is in %s. Delete that file and restart hemb serve to sign everyone out.\n", keyPath(path))
	if _, ok := web.ReadAccount(filepath.Dir(path)); !ok {
		fmt.Println("Tired of links? Set a HEMB login (hemb password, or the page's Logins tab) and sign in with it from any device.")
	}
	return nil
}

func cmdCatalog() error {
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	cur := ""
	for _, c := range sortedByCategory(cat.List) {
		if c.Category != cur {
			cur = c.Category
			fmt.Printf("\n%s\n", strings.ToUpper(cur))
		}
		var prov []string
		for _, e := range c.Provides {
			prov = append(prov, e.Kind+"/"+e.Protocol)
		}
		how := "connects to it"
		if canInstall(c) {
			how = "can install"
		}
		fmt.Printf("  %-22s %-40s [%s] %s\n", c.ID, short(c.What, 40), how, strings.Join(prov, " "))
	}
	return nil
}

func sortedByCategory(list []catalog.Component) []catalog.Component {
	order := map[string]int{"hub": 0, "device": 1, "voice": 2, "media": 3, "music": 4, "photos": 5, "books": 6, "tv": 7, "automation": 8, "downloads": 9, "home": 10, "files": 11, "backup": 12, "system": 13}
	out := append([]catalog.Component(nil), list...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && order[out[j].Category] < order[out[j-1].Category]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func short(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
