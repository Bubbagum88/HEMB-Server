package ops

import (
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/stacks"
)

func TestJudgeContainer(t *testing.T) {
	t0 := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	now = func() time.Time { return t0 }
	defer func() { now = time.Now }()
	always := func(d stacks.DockerState) stacks.DockerState {
		d.RestartPolicy, d.Container = "unless-stopped", "hemb-x-app-1"
		return d
	}
	for _, tc := range []struct {
		name, state string
		d           stacks.DockerState
		ok          bool
		want, fix   string
	}{
		{"healthy", "running", always(stacks.DockerState{StartedAt: t0.Add(-time.Hour)}), true, "running", ""},
		{"health starting", "running", always(stacks.DockerState{Health: "starting"}), true, "health check hasn't passed", ""},
		{"restarted long ago", "running", always(stacks.DockerState{Restarts: 3, StartedAt: t0.Add(-5 * time.Hour)}), true, "running steadily for 5 hours; Docker restarted it 3 times", ""},
		{"restarting now", "restarting", always(stacks.DockerState{Restarting: true, Restarts: 14, ExitCode: 1}), false, "keeps crashing: Docker is restarting it (14 restarts so far); it stopped with an error (exit code 1)", "docker logs --tail 50 hemb-x-app-1"},
		{"up between crashes", "running", always(stacks.DockerState{Restarts: 9, StartedAt: t0.Add(-40 * time.Second)}), false, "restarted 9 times, the last 40 seconds ago", "docker logs"},
		{"one restart just now", "running", always(stacks.DockerState{Restarts: 1, StartedAt: t0.Add(-time.Minute)}), true, "running steadily", ""},
		{"oom", "exited", always(stacks.DockerState{OOMKilled: true, ExitCode: 137}), false, "ran out of memory", "add RAM or swap"},
		{"oom restarting", "restarting", always(stacks.DockerState{OOMKilled: true, Restarting: true}), false, "killed because the machine ran out of memory, and Docker is restarting it", "add RAM"},
		{"killed at its limit, not noted by Docker", "exited", always(stacks.DockerState{ExitCode: 137, MemoryLimitMB: 600}), false, "its own memory limit (600 MB), or was forced to stop", "docker logs"},
		{"oom own limit", "exited", always(stacks.DockerState{OOMKilled: true, MemoryLimitMB: 600}), false, "used all of its own memory limit (600 MB)", "higher memory limit"},
		{"unhealthy", "running", always(stacks.DockerState{Health: "unhealthy", HealthLog: "curl: (7) Failed to connect\nmore"}), false, "its own health check fails: curl: (7) Failed to connect", "docker logs"},
		{"stopped by hand", "exited", always(stacks.DockerState{ExitCode: 143}), false, "stopped, but it should be running; it was asked to stop", "sudo hemb apply starts it again"},
		{"crashed and gave up", "exited", stacks.DockerState{RestartPolicy: "on-failure", ExitCode: 139}, false, "crashed (exit code 139", "docker logs"},
		{"helper done", "exited", stacks.DockerState{RestartPolicy: "no"}, true, "finished its one-off job", ""},
		{"helper failed", "exited", stacks.DockerState{RestartPolicy: "no", ExitCode: 2}, false, "a one-off setup step failed; it stopped with an error (exit code 2)", "then sudo hemb apply"},
		{"never started", "created", always(stacks.DockerState{Error: "driver failed programming external connectivity: Bind for 0.0.0.0:8096 failed: port is already allocated"}), false, "never started: driver failed", "sudo hemb apply tries again"},
		{"bad image command", "exited", always(stacks.DockerState{ExitCode: 127}), false, "couldn't be run (exit code 127", ""},
	} {
		c := judgeContainer("hemb-x", stacks.Service{Name: "app", State: tc.state, Docker: tc.d})
		if c.OK != tc.ok || !strings.Contains(c.Detail, tc.want) || !strings.Contains(c.Fix, tc.fix) {
			t.Errorf("%s: got ok=%v %q (fix %q), want ok=%v %q (fix %q)", tc.name, c.OK, c.Detail, c.Fix, tc.ok, tc.want, tc.fix)
		}
	}
}

func TestDockerHealth(t *testing.T) {
	cfg, _, _ := removeHome(t, "radicale", "sonarr", "navidrome", "jellyfin")
	if err := recordInstalled(cfg, "navidrome", cfg.StackDir, nil); err != nil {
		t.Fatal(err)
	}
	run := stacks.DockerState{RestartPolicy: "unless-stopped"}
	projects := []stacks.Project{
		{Name: "hemb-radicale", HEMB: true, Services: []stacks.Service{
			{Name: "radicale", State: "running", Docker: run},
			{Name: "radicale-login", State: "exited", Docker: stacks.DockerState{RestartPolicy: "no"}},
		}},
		{Name: "hemb-sonarr", HEMB: true, Services: []stacks.Service{
			{Name: "sonarr", State: "restarting", Docker: stacks.DockerState{RestartPolicy: "unless-stopped", Restarting: true, Restarts: 5, ExitCode: 1}},
		}},
		{Name: "media", Services: []stacks.Service{{Name: "jellyfin", State: "exited", Docker: run}}}, // someone else's
	}
	nodes := []NodeStatus{{ID: "radicale", Install: true, Local: true}, {ID: "sonarr", Install: true, Local: true},
		{ID: "navidrome", Install: true, Local: true}, {ID: "jellyfin", Install: true, Local: true}, {ID: "home-assistant"},
		{ID: "immich", Install: true, Host: "nas.lan"}} // on another machine: its agent is asked, not this Docker
	h := dockerHealth(cfg, nodes, projects)
	if r := h["radicale"]; r == nil || !r.OK || r.Detail != "running" || len(r.Containers) != 2 {
		t.Errorf("radicale with its finished login helper should be well: %+v", r)
	}
	if s := h["sonarr"]; s == nil || s.OK || !strings.Contains(s.Detail, "keeps crashing") || !strings.Contains(s.Fix, "hemb-sonarr-sonarr-1") {
		t.Errorf("sonarr: %+v", s)
	}
	if n := h["navidrome"]; n == nil || n.OK || !strings.Contains(n.Detail, "aren't on this machine") {
		t.Errorf("navidrome was installed and its containers are gone: %+v", n)
	}
	if _, ok := h["jellyfin"]; ok {
		t.Error("jellyfin was never applied (no ledger) and its only stack isn't HEMB's: nothing to say")
	}
	if _, ok := h["immich"]; ok {
		t.Error("immich is on another machine: this machine's Docker says nothing about it")
	}
	if _, ok := h["home-assistant"]; ok {
		t.Error("home-assistant isn't installed by HEMB here")
	}
}
