package ops

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

const daemonDown = "failed to connect to the docker API at unix:///var/run/docker.sock; check if the path is correct and if the daemon is running: dial unix /var/run/docker.sock: connect: no such file or directory"

// Docker installed but its daemon down: every app waits with one clear fix, and docker compose is never run.
func TestApplyWaitsForDocker(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	readDocker = func(context.Context) sysinfo.Docker {
		reads++
		return sysinfo.Docker{Installed: true, Compose: "2.29.7", Problem: daemonDown}
	}
	defer func() { readDocker = sysinfo.ReadDocker }()
	settle := DockerSettle
	DockerSettle = 0
	defer func() { DockerSettle = settle }()

	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg = cfg.WithPath(t.TempDir() + "/hemb.json")
	cfg.Components = []config.Instance{{ID: "jellyfin", Install: true}, {ID: "glances", Install: true}}
	ran := 0
	r := &verbs.Runner{StackDir: t.TempDir(), Exec: func(context.Context, string, ...string) ([]byte, error) { ran++; return nil, nil }}
	res := Apply(context.Background(), engine.Build(cfg, cat, sysinfo.Info{Probed: true, Graphics: sysinfo.Graphics{RenderGID: -1}}), r, nil)

	if reads != 1 {
		t.Errorf("Docker read %d times, want once per apply", reads)
	}
	if ran != 0 {
		t.Errorf("%d commands ran while Docker was down", ran)
	}
	waits := 0
	for _, s := range res {
		if s.Label == "install" {
			waits++
			if s.Outcome.Status != verbs.Manual || !s.Outcome.Waits || !strings.Contains(s.Outcome.Text, "systemctl enable --now docker") {
				t.Errorf("%s: %+v", s.Component, s.Outcome)
			}
		}
	}
	if waits != 2 {
		t.Errorf("got %d waiting installs, want 2: %+v", waits, res)
	}
}

func TestWaitForDockerWaitsOnlyForAStartingDaemon(t *testing.T) {
	up := sysinfo.Docker{Installed: true, Reachable: true, Compose: "2.29.7", Version: "27.3"}
	for _, c := range []struct {
		name    string
		first   sysinfo.Docker
		wantN   int
		wantOK  bool
		settled time.Duration
	}{
		{"starting, then up", sysinfo.Docker{Installed: true, Compose: "2.29.7", Problem: daemonDown}, 2, true, time.Minute},
		{"permission denied is not waited for", sysinfo.Docker{Installed: true, Compose: "2.29.7", Problem: "permission denied while trying to connect"}, 1, false, time.Minute},
		{"not installed", sysinfo.Docker{}, 1, false, time.Minute},
		{"no time left", sysinfo.Docker{Installed: true, Compose: "2.29.7", Problem: daemonDown}, 1, false, 0},
	} {
		n := 0
		d := waitForDocker(context.Background(), func(context.Context) sysinfo.Docker {
			n++
			if n == 1 {
				return c.first
			}
			return up
		}, c.settled, time.Millisecond)
		if n != c.wantN || dockerCheck(d).OK != c.wantOK {
			t.Errorf("%s: %d reads, ok %v", c.name, n, dockerCheck(d).OK)
		}
	}
}
