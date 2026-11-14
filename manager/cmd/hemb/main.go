// hemb: Home Entertainment, Media and Backup server manager.
//
//	hemb setup          guided setup: choose what the server does, where backups go, link Home Assistant
//	hemb deploy         install and start everything in the config (safe to repeat)
//	hemb status         backups, drives, apps at a glance
//	hemb backup now     back up right away        hemb backup test   prove a backup restores
//	hemb agent          the background service (installed by deploy)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/Bubbagum88/hemb-server/manager/internal/agent"
	"github.com/Bubbagum88/hemb-server/manager/internal/catalog"
	"github.com/Bubbagum88/hemb-server/manager/internal/config"
	"github.com/Bubbagum88/hemb-server/manager/internal/deploy"
	"github.com/Bubbagum88/hemb-server/manager/internal/ha"
	"github.com/Bubbagum88/hemb-server/manager/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/manager/internal/wizard"
)

var version = "dev" // set at build time: -ldflags "-X main.version=v0.1.0"

func main() {
	log.SetFlags(0)
	cfgPath := config.DefaultPath
	if p := os.Getenv("HEMB_CONFIG"); p != "" {
		cfgPath = p
	}
	args := os.Args[1:]
	if len(args) == 0 {
		usage(os.Stdout)
		return
	}
	var err error
	switch args[0] {
	case "setup":
		err = cmdSetup(cfgPath, args[1:])
	case "deploy":
		err = cmdDeploy(cfgPath, args[1:])
	case "agent":
		err = cmdAgent(cfgPath)
	case "status":
		err = cmdStatus(cfgPath, args[1:])
	case "backup":
		err = cmdBackup(cfgPath, args[1:])
	case "presets", "apps":
		cmdCatalog()
	case "config":
		err = cmdConfig(cfgPath)
	case "machine":
		cmdMachine()
	case "version", "--version", "-v":
		fmt.Println("hemb", version)
	case "help", "-h", "--help":
		usage(os.Stdout)
	default:
		usage(os.Stderr)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "hemb:", err)
		os.Exit(1)
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `hemb: Home Entertainment, Media and Backup server

  sudo hemb setup        guided setup, then deploy (run again any time to change things)
  sudo hemb setup ha     link (or re-link) Home Assistant only
  sudo hemb deploy       install and start everything in the config  [--dry-run]
  hemb status            backups, drives, apps at a glance            [--json]
  hemb backup now|test   back up right away / prove a backup restores
  hemb presets           what HEMB can set up
  hemb machine           what this machine is and what fits on it
  hemb config            show the config file
  hemb version

Config: /etc/hemb/hemb.json (HEMB_CONFIG overrides). Status page: http://<server>:8780
`)
}

func cmdSetup(path string, args []string) error {
	cfg, err := config.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg = config.Default()
	} else if err != nil {
		return err
	}
	w := wizard.New(os.Stdin, os.Stdout)
	if len(args) > 0 && args[0] == "ha" {
		w.SetupHA(&cfg)
	} else {
		cfg = w.Run(cfg)
	}
	if err := cfg.Save(path); err != nil {
		return err
	}
	fmt.Printf("\nSaved %s\n", path)
	if !w.YesNo("Deploy now?", true) {
		fmt.Println("Later: sudo hemb deploy")
		return nil
	}
	return runDeploy(cfg, w, false)
}

func cmdDeploy(path string, args []string) error {
	fs := flag.NewFlagSet("deploy", flag.ContinueOnError)
	dry := fs.Bool("dry-run", false, "show what would change, change nothing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no config yet: run sudo hemb setup")
	} else if err != nil {
		return err
	}
	return runDeploy(cfg, wizard.New(os.Stdin, os.Stdout), *dry)
}

func runDeploy(cfg config.Config, w *wizard.Wizard, dry bool) error {
	self, _ := os.Executable()
	d := &deploy.Deployer{Cfg: cfg, Self: self, Out: os.Stdout, Ask: w, DryRun: dry, Version: version}
	return d.Deploy()
}

func cmdAgent(path string) error {
	log.SetFlags(log.LstdFlags)
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return agent.New(cfg, version).Run(ctx)
}

type apiState struct {
	State  ha.State          `json:"state"`
	Alerts map[string]string `json:"alerts"`
}

func agentURL(cfg config.Config, p string) string {
	port := "8780"
	if i := strings.LastIndexByte(cfg.Status.Listen, ':'); i >= 0 {
		port = cfg.Status.Listen[i+1:]
	}
	return "http://127.0.0.1:" + port + p
}

func cmdStatus(path string, args []string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	cl := http.Client{Timeout: 5 * time.Second}
	resp, err := cl.Get(agentURL(cfg, "/api/state"))
	if err != nil {
		return fmt.Errorf("the HEMB agent isn't answering (sudo systemctl status hemb-agent): %v", err)
	}
	defer resp.Body.Close()
	if len(args) > 0 && args[0] == "--json" {
		_, err := io.Copy(os.Stdout, resp.Body)
		return err
	}
	var s apiState
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		return err
	}
	st := s.State
	fmt.Printf("%s: %s (%s)\n\n", cfg.ServerName, strings.ToUpper(st.Status), st.Summary)
	fmt.Printf("  Backup     %s, last good %s\n", st.BackupState, ago(st.BackupLastOK))
	fmt.Printf("             %s\n", st.BackupMessage)
	if st.RestoreTest != "" {
		fmt.Printf("  Restore    %s: %s\n", ago(st.RestoreTest), st.RestoreMessage)
	}
	fmt.Printf("  Drives     %s (hottest %d°C)\n", st.DrivesSummary, st.DriveTempMax)
	fmt.Printf("  Space      data %.0f GB free (%.0f%% used), media %.0f GB free (%.0f%% used)\n", st.DataFreeGB, st.DataUsedPct, st.MediaFreeGB, st.MediaUsedPct)
	fmt.Printf("  Apps       %d/%d running", st.AppsRunning, st.AppsTotal)
	if st.AppsDown != "none" {
		fmt.Printf(", down: %s", st.AppsDown)
	}
	fmt.Printf("\n  System     CPU %.0f%%, memory %.0f%% used, up %.0f h\n", st.CPUPct, st.MemUsedPct, st.UptimeHours)
	return nil
}

func cmdBackup(path string, args []string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	cmd := map[string]string{"now": "backup_now", "test": "restore_test_now", "pause": "backup_paused?v=ON", "resume": "backup_paused?v=OFF"}
	if len(args) == 0 || cmd[args[0]] == "" {
		return fmt.Errorf("usage: hemb backup now|test|pause|resume")
	}
	cl := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cl.Post(agentURL(cfg, "/api/cmd/"+cmd[args[0]]), "text/plain", nil)
	if err != nil {
		return fmt.Errorf("the HEMB agent isn't answering: %v", err)
	}
	resp.Body.Close()
	fmt.Println("Asked the agent:", args[0], "(follow with: hemb status, or journalctl -u hemb-agent -f)")
	return nil
}

func cmdCatalog() {
	fmt.Println("Presets:")
	for _, p := range catalog.Presets {
		ram := ""
		if p.MinRAMMB > 0 {
			ram = fmt.Sprintf(" (~%d MB RAM)", p.MinRAMMB)
		}
		fmt.Printf("  %-11s %s%s\n", p.ID, p.What, ram)
	}
	fmt.Println("\nApps:")
	for _, a := range catalog.Apps {
		fmt.Printf("  %-10s %-10s %s (~%d MB)\n", a.ID, a.Name, a.What, a.MemMB)
	}
}

func cmdConfig(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%v (run sudo hemb setup)", err)
	}
	fmt.Printf("# %s\n%s", path, b)
	return nil
}

func cmdMachine() {
	i := sysinfo.Read()
	fmt.Printf("%s: %s, %d cores, %d MB RAM, %s, %s\n", i.Hostname, i.CPUModel, i.Cores, i.RAMMB, i.Arch, i.OS)
	if i.Arch == "amd64" {
		fmt.Printf("x86-64-v2 CPU: %v (needed for on-the-fly video conversion and Immich's AI features)\n", i.X86V2())
	}
	fmt.Println("Presets that fit:")
	var ids []string
	for _, p := range catalog.Presets {
		if p.MinRAMMB == 0 || i.RAMMB == 0 || i.RAMMB >= p.MinRAMMB {
			ids = append(ids, p.ID)
		}
	}
	sort.Strings(ids)
	fmt.Println(" ", strings.Join(ids, ", "))
}

func ago(rfc string) string {
	t, err := time.Parse(time.RFC3339, rfc)
	if err != nil {
		return "never"
	}
	d := time.Since(t)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%.0f h ago", d.Hours())
	}
	return fmt.Sprintf("%.0f days ago", d.Hours()/24)
}
