package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/changelock"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/paths"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// agentDir is the agent's own folder, beside the config (/etc/hemb/agent).
func agentDir(path string) string { return filepath.Join(filepath.Dir(path), "agent") }

// cmdAgent: sudo hemb agent [--listen :8781] runs the agent; sudo hemb agent code makes a new pairing code.
func cmdAgent(path string, args []string) error {
	dir := agentDir(path)
	if len(args) > 0 && args[0] == "code" {
		code, err := agent.NewCode(dir)
		if err != nil {
			return err
		}
		fmt.Printf("Pairing code: %s (works once, for %d minutes)\nOn the machine that runs HEMB: hemb machine pair <this machine's address> %s\n", code, int(agent.CodeTTL.Minutes()), code)
		return nil
	}
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	listen := fs.String("listen", ":"+strconv.Itoa(config.DefaultAgentPort), "address to listen on")
	remote := fs.Bool("allow-remote", false, "also answer clients outside the home network (not recommended)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if runtime.GOOS != "linux" {
		return errors.New("hemb agent runs on the Linux machine apps are installed on")
	}
	if os.Geteuid() != 0 {
		return errors.New("the agent installs apps, which needs root: sudo hemb agent")
	}
	cert, fp, err := agent.LoadOrCreateCert(dir)
	if err != nil {
		return err
	}
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	s := &agent.Server{Dir: dir, Version: version, Cert: cert, Fingerprint: fp, AllowRemote: *remote,
		LockPath: changelock.For(paths.State(path)),
		ReadFacts: func(ctx context.Context) agent.Facts {
			c, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			return agent.Facts{Version: version, Sys: sysinfo.Read(), Docker: sysinfo.ReadDocker(c)}
		},
		Install: func(ctx context.Context, cfg config.Config, id string, dry bool, progress func(agent.Step)) (map[string]string, error) {
			p := engine.Build(cfg, cat, sysinfo.Read())
			r := verbs.New(ha.New(cfg.HA.URL, ""), cfg.StackDir, dry)
			return ops.InstallOne(ctx, p, r, id, func(sr ops.StepResult) {
				progress(agent.Step{Component: sr.Component, Label: sr.Label, Outcome: sr.Outcome})
			})
		},
		ListStacks: func(ctx context.Context) ([]stacks.Project, error) { return stacks.List(ctx, nil) },
		Remove: func(ctx context.Context, cfg config.Config, id string, dry bool, progress func(agent.Step)) error {
			sys := sysinfo.Read()
			before := engine.Build(cfg, cat, sys)
			after := engine.Build(ops.Without(cfg, id), cat, sys)
			r := verbs.New(ha.New(cfg.HA.URL, ""), cfg.StackDir, dry)
			_, err := ops.Remove(ctx, before, after, r, cat, id, func(sr ops.StepResult) {
				if sr.Label == "route" {
					return // the links between apps are the controller's to report: it sees the whole home
				}
				progress(agent.Step{Component: sr.Component, Label: sr.Label, Outcome: sr.Outcome})
			})
			return err
		},
	}
	fmt.Printf("HEMB agent %s on %s\ncertificate %s\n", version, *listen, fp)
	if paired := s.Paired(); len(paired) > 0 {
		for _, c := range paired {
			fmt.Println("paired with", c)
		}
		fmt.Println("To pair another: sudo hemb agent code")
	} else {
		code, err := agent.NewCode(dir)
		if err != nil {
			return err
		}
		fmt.Printf("Pairing code: %s (works once, for %d minutes; sudo hemb agent code makes a new one)\n", code, int(agent.CodeTTL.Minutes()))
		fmt.Printf("On the machine that runs HEMB: hemb machine pair %s %s\n", hostHint(), code)
	}
	exe, err := os.Executable() // read now: after an update swaps the file, the running one has no name of its own
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	s.Executable = exe
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var updated atomic.Bool
	s.Restart = func() { updated.Store(true); cancel() }
	if err := s.ListenAndServe(ctx, *listen); err != nil {
		return err
	}
	if updated.Load() {
		fmt.Println("updated: starting again as the new build")
		return reexec(exe)
	}
	return nil
}

// hostHint is an address of this machine to type on the other one: a private IPv4 address on a real network
// card (not Docker's bridges or virtual links).
func hostHint() string {
	ifs, _ := net.Interfaces()
	for _, in := range ifs {
		if in.Flags&net.FlagUp == 0 || in.Flags&net.FlagLoopback != 0 || virtualIface(in.Name) {
			continue
		}
		addrs, _ := in.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
				return n.IP.String()
			}
		}
	}
	h, _ := os.Hostname()
	return h
}

func virtualIface(name string) bool {
	for _, p := range []string{"docker", "br-", "veth", "virbr", "lxc", "cni", "flannel", "tailscale", "zt", "wg"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}
