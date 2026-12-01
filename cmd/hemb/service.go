package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/ops"
)

const serviceUsage = `  sudo hemb service install [--listen :8780]   start HEMB's page at boot, and again if it stops
  sudo hemb service remove                     stop it and don't start it at boot any more
  hemb service status`

// The service's surroundings, replaced in tests.
var (
	unitDir     = "/etc/systemd/system"
	systemdRun  = "/run/systemd/system" // exists when systemd is the running init
	systemctl   = func(ctx context.Context, args ...string) (string, error) { return runOut(ctx, "systemctl", args...) }
	serviceRoot = func() bool { return runtime.GOOS == "linux" && os.Geteuid() == 0 }
	portFree    = func(listen string) bool {
		l, err := net.Listen("tcp", listen)
		if err != nil {
			return false
		}
		l.Close()
		return true
	}
)

func runOut(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// serviceUnit is hemb.service: the page after the network and Docker, restarted whenever it stops by itself (a
// crash, the kernel ending it for memory), never when a person stops it with systemctl.
func serviceUnit(exe, config, listen string) string {
	var env string
	if config != "/etc/hemb/hemb.json" {
		env = "Environment=HEMB_CONFIG=" + config + "\n"
	}
	args := "serve"
	if listen != "" && listen != ":8780" {
		args += " --listen " + listen
	}
	return `[Unit]
Description=HEMB dashboard and timed checks
Wants=network-online.target
After=network-online.target docker.service

[Service]
` + env + `ExecStart=` + exe + ` ` + args + `
Restart=always
RestartSec=10

[Install]
WantedBy=multi-user.target
`
}

func cmdService(path string, args []string) error {
	return service(path, args, os.Stdout)
}

func service(path string, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage:\n" + serviceUsage)
	}
	unit := filepath.Join(unitDir, ops.HEMBUnit)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	switch args[0] {
	case "status":
		enabled, _ := systemctl(ctx, "is-enabled", ops.HEMBUnit)
		active, _ := systemctl(ctx, "is-active", ops.HEMBUnit)
		fmt.Fprintf(out, "%s: starts at boot: %s; running: %s\n", ops.HEMBUnit, orNone(enabled), orNone(active))
		return nil
	case "install", "remove":
	default:
		return errors.New("usage:\n" + serviceUsage)
	}
	if _, err := os.Stat(systemdRun); err != nil {
		return errors.New("this machine doesn't run systemd: start hemb serve with what it uses at boot (docs/power-cut-recovery.md)")
	}
	if !serviceRoot() {
		return fmt.Errorf("a system service needs root: sudo hemb service %s", args[0])
	}
	if args[0] == "remove" {
		if o, err := systemctl(ctx, "disable", "--now", ops.HEMBUnit); err != nil && !strings.Contains(o, "not loaded") && !strings.Contains(o, "does not exist") {
			return fmt.Errorf("systemctl disable: %s", o)
		}
		if err := os.Remove(unit); err != nil && !os.IsNotExist(err) {
			return err
		}
		_, _ = systemctl(ctx, "daemon-reload")
		fmt.Fprintln(out, "HEMB's page no longer starts at boot. Your apps keep running; start the page by hand with hemb serve.")
		return nil
	}

	fs := flag.NewFlagSet("service install", flag.ContinueOnError)
	fs.SetOutput(out)
	lf := fs.String("listen", ":8780", "address for the web page")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	listen := *lf
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	want := serviceUnit(exe, abs, listen)
	old, _ := os.ReadFile(unit)
	active, _ := systemctl(ctx, "is-active", ops.HEMBUnit)
	if string(old) == want && active == "active" {
		if e, _ := systemctl(ctx, "is-enabled", ops.HEMBUnit); e == "enabled" {
			fmt.Fprintf(out, "Already set up: %s starts at boot and is running.\n", ops.HEMBUnit)
			return nil
		}
	}
	// a page started by hand holds the port: the service would fail and restart every 10 seconds
	if active != "active" && !portFree(listen) {
		return fmt.Errorf("something already answers on %s, most likely hemb serve started by hand: stop it (Ctrl-C, or kill it), then run this again", listen)
	}
	if err := atomicfile.Write(unit, []byte(want), 0o644); err != nil {
		return err
	}
	if o, err := systemctl(ctx, "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %s", o)
	}
	if o, err := systemctl(ctx, "enable", ops.HEMBUnit); err != nil {
		return fmt.Errorf("systemctl enable: %s", o)
	}
	verb := "start"
	if active == "active" {
		verb = "restart" // the unit changed (a new path, another port)
	}
	if o, err := systemctl(ctx, verb, ops.HEMBUnit); err != nil {
		return fmt.Errorf("systemctl %s: %s (see: journalctl -u hemb)", verb, o)
	}
	fmt.Fprintf(out, "HEMB's page runs as %s: it starts at boot after Docker and the network, and again by itself if it stops.\n", ops.HEMBUnit)
	fmt.Fprintln(out, "Its sign-in link: hemb link. Its log: journalctl -u hemb.")
	return nil
}
