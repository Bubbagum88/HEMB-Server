package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

// The update's surroundings, replaced in tests: the agent client, this program, and how long to wait between
// asking a restarting agent whether it is back.
var (
	agentFor       = agent.For
	selfExecutable = os.Executable
	restartPoll    = time.Second
)

// machineUpdate is hemb machine update [host...] [--force]: send this HEMB's own build to the paired machines'
// agents, so they run the same version again (an agent refuses installs from another version).
func machineUpdate(path string, args []string, out io.Writer) error {
	force := false
	var hosts []string
	for _, a := range args {
		switch a {
		case "--force":
			force = true
		default:
			if strings.HasPrefix(a, "-") {
				return errors.New("usage:\n" + machineUsage)
			}
			hosts = append(hosts, a)
		}
	}
	cfg, err := config.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no config at %s yet: run hemb setup", path)
	} else if err != nil {
		return err
	}
	if len(hosts) == 0 {
		for _, k := range sortedMachineKeys(cfg) {
			if cfg.Machines[k].Paired() {
				hosts = append(hosts, k)
			}
		}
		if len(hosts) == 0 {
			fmt.Fprintln(out, "No paired machines: nothing to update.")
			return nil
		}
	}
	exe, err := selfExecutable()
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	failed := 0
	for _, h := range hosts {
		m, _ := cfg.MachineFor(h)
		label := m.Label(h)
		msg, err := updateOne(cfg, h, exe, force)
		if err != nil {
			failed++
			fmt.Fprintf(out, "%s: %v\n", label, err)
			continue
		}
		fmt.Fprintf(out, "%s: %s\n", label, msg)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d machines not updated", failed, len(hosts))
	}
	return nil
}

func updateOne(cfg config.Config, host, exe string, force bool) (string, error) {
	c, err := agentFor(cfg, host)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	f, err := c.Facts(ctx)
	if err != nil {
		return "", err
	}
	if f.Version == version && version != "dev" && !force {
		return "already runs HEMB " + version, nil
	}
	if a := f.Sys.Arch; a != "" && a != runtime.GOARCH {
		return "", fmt.Errorf("it is %s and this HEMB is a %s build: copy a %s build there by hand", a, runtime.GOARCH, a)
	}
	a, err := c.Update(ctx, exe, version, runtime.GOARCH, force)
	if err != nil {
		return "", err
	}
	if a.Already {
		return "already runs HEMB " + a.To, nil
	}
	// the agent starts again as the new build: wait until it answers with the new version
	for range 30 {
		time.Sleep(restartPoll)
		if f, err := c.Facts(ctx); err == nil && f.Version == a.To {
			return fmt.Sprintf("updated from %s to %s", a.From, a.To), nil
		}
	}
	return fmt.Sprintf("the new build (%s) is in place, but the agent hasn't answered since: check hemb agent is running there", a.To), nil
}
