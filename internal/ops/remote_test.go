package ops

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

type fakeAgent struct {
	req  agent.InstallRequest
	fail error
}

func (f *fakeAgent) Install(_ context.Context, req agent.InstallRequest, progress func(agent.Step)) (map[string]string, error) {
	f.req = req
	if f.fail != nil {
		return nil, f.fail
	}
	progress(agent.Step{Component: req.ID, Label: "install step 1 (install)", Outcome: verbs.Outcome{Status: verbs.Done, Detail: "started"}})
	out := map[string]string{}
	for k, v := range req.Secrets {
		out[k] = v
	}
	out["made_by_app"] = "k3y"
	return out, nil
}

func pairedHome(t *testing.T) config.Config {
	cfg := config.Default().WithPath(filepath.Join(t.TempDir(), "hemb.json"))
	cfg.ServerIP = "192.168.1.10"
	cfg.Components = []config.Instance{
		{ID: "immich", Host: "nas.lan", Install: true},
		{ID: "jellyfin", Install: true},
		{ID: "home-assistant", Host: "192.168.1.60"},
	}
	cfg.Machines = map[string]config.Machine{"nas.lan": {Name: "NAS", MediaDir: "/volume1/media", PUID: 1026, PGID: 100,
		Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:ab"}}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestSubConfig(t *testing.T) {
	sub := SubConfig(pairedHome(t), "NAS.lan", "immich")
	if sub.ServerIP != "NAS.lan" || sub.ServerName != "NAS" || sub.MediaDir != "/volume1/media" || sub.DownloadsDir != "/volume1/downloads" || sub.PUID != 1026 || sub.PGID != 100 {
		t.Errorf("folders and user: %+v", sub)
	}
	by := map[string]config.Instance{}
	for _, in := range sub.Components {
		by[in.ID] = in
	}
	if in := by["immich"]; !in.InstallsHere() {
		t.Errorf("immich installs there: %+v", in)
	}
	if in := by["jellyfin"]; in.Install || in.Host != "192.168.1.10" {
		t.Errorf("jellyfin is on the controller, reached by its address: %+v", in)
	}
	if in := by["home-assistant"]; in.Host != "192.168.1.60" {
		t.Errorf("home-assistant: %+v", in)
	}
	if sub.Machines != nil || sub.HA.TokenFile != "" {
		t.Error("the other machine gets no notes about machines and no Home Assistant token")
	}
	if err := sub.Validate(); err != nil {
		t.Errorf("the agent must accept it: %v", err)
	}
}

func TestApplyInstallsThroughTheAgent(t *testing.T) {
	cfg := pairedHome(t)
	cfg.Components = cfg.Components[:1] // only immich, on the NAS
	fa := &fakeAgent{}
	old := agentInstaller
	defer func() { agentInstaller = old }()
	agentInstaller = func(config.Config, string) (interface {
		Install(context.Context, agent.InstallRequest, func(agent.Step)) (map[string]string, error)
	}, error) {
		return fa, nil
	}
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	p := engine.Build(cfg, cat, sysinfo.Info{})
	r := verbs.New(nil, t.TempDir(), false)
	r.Exec = func(context.Context, string, ...string) ([]byte, error) {
		t.Error("nothing runs on this machine for an app on another one")
		return nil, nil
	}
	res := Apply(context.Background(), p, r, nil)
	var remote bool
	for _, s := range res {
		if strings.HasPrefix(s.Label, "on NAS (nas.lan): install step 1") && s.Outcome.Status == verbs.Done {
			remote = true
		}
	}
	if !remote {
		t.Fatalf("no step from the agent: %+v", res)
	}
	if fa.req.ID != "immich" || fa.req.Version != Version {
		t.Errorf("request %+v", fa.req)
	}
	if len(fa.req.Secrets) == 0 {
		t.Error("the app's generated secrets are made here and sent")
	}
	for k, v := range fa.req.Secrets {
		if got, _ := cfg.Secret("immich", k); got != v {
			t.Errorf("secret %s isn't kept here", k)
		}
	}
	if got, _ := cfg.Secret("immich", "made_by_app"); got != "k3y" {
		t.Error("a key the app made there is kept here too")
	}

	fa.fail = errors.New("this machine runs HEMB v1 and the one asking runs v2")
	failed := false
	for _, s := range Apply(context.Background(), p, r, nil) {
		failed = failed || (s.Outcome.Status == verbs.Failed && s.Label == "on NAS (nas.lan)" && strings.Contains(s.Outcome.Detail, "runs HEMB v1"))
	}
	if !failed {
		t.Error("an agent error is a failed step")
	}
}

type fakeRemover struct {
	req  agent.RemoveRequest
	fail error
	n    int
}

func (f *fakeRemover) Remove(_ context.Context, req agent.RemoveRequest, progress func(agent.Step)) error {
	f.req, f.n = req, f.n+1
	if f.fail != nil {
		return f.fail
	}
	st := verbs.Done
	if req.DryRun {
		st = verbs.Planned
	}
	progress(agent.Step{Component: req.ID, Label: "stop", Outcome: verbs.Outcome{Status: st, Detail: "containers and network removed (docker compose -p hemb-" + req.ID + " down)"}})
	return nil
}

func useRemover(t *testing.T, f *fakeRemover) {
	old := agentRemover
	t.Cleanup(func() { agentRemover = old })
	agentRemover = func(config.Config, string) (interface {
		Remove(context.Context, agent.RemoveRequest, func(agent.Step)) error
	}, error) {
		return f, nil
	}
}

func removeOnNAS(t *testing.T, f *fakeRemover, dry bool) (config.Config, []StepResult, error) {
	t.Helper()
	cfg := pairedHome(t)
	if err := cfg.Save(cfg.Path()); err != nil {
		t.Fatal(err)
	}
	useRemover(t, f)
	cat, _ := catalog.Load()
	before := engine.Build(cfg, cat, sysinfo.Info{})
	after := engine.Build(Without(cfg, "immich"), cat, sysinfo.Info{})
	r := verbs.New(nil, t.TempDir(), dry)
	r.Exec = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "docker" {
			t.Errorf("docker ran on this machine for an app on another one: %v", args)
		}
		return nil, nil
	}
	res, err := Remove(context.Background(), before, after, r, cat, "immich", nil)
	return cfg, res, err
}

func inConfig(t *testing.T, path, id string) bool {
	t.Helper()
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range cfg.Components {
		if in.ID == id {
			return true
		}
	}
	return false
}

func TestRemoveThroughTheAgent(t *testing.T) {
	f := &fakeRemover{}
	cfg, res, err := removeOnNAS(t, f, false)
	if err != nil {
		t.Fatal(err)
	}
	if f.req.ID != "immich" || f.req.Version != Version || f.req.DryRun {
		t.Errorf("request %+v", f.req)
	}
	var stopped, kept bool
	for _, s := range res {
		stopped = stopped || (s.Label == "on NAS (nas.lan): stop" && s.Outcome.Status == verbs.Done)
		kept = kept || (s.Label == "config" && strings.Contains(s.Outcome.Detail, "its data and compose folder on NAS (nas.lan)"))
	}
	if !stopped || !kept {
		t.Errorf("steps: %+v", res)
	}
	if inConfig(t, cfg.Path(), "immich") {
		t.Error("immich should be out of the config")
	}
	if !inConfig(t, cfg.Path(), "jellyfin") {
		t.Error("the other apps stay")
	}
}

func TestRemoveThroughTheAgentDryRun(t *testing.T) {
	f := &fakeRemover{}
	cfg, res, err := removeOnNAS(t, f, true)
	if err != nil {
		t.Fatal(err)
	}
	if !f.req.DryRun {
		t.Error("a dry run asks the agent for a dry run")
	}
	for _, s := range res {
		if s.Outcome.Status == verbs.Done && s.Label != "route" {
			t.Errorf("a dry run did something: %+v", s)
		}
	}
	if !inConfig(t, cfg.Path(), "immich") {
		t.Error("a dry run changes nothing")
	}
}

func TestRemoveThroughTheAgentWhenItFails(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"machine off", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: no route to host")}, "doesn't answer"},
		{"agent refuses", errors.New("this machine runs HEMB v1 and the one asking runs v2"), "runs HEMB v1"},
		{"old agent", agent.ErrOldAgent, "hemb machine update"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _, err := removeOnNAS(t, &fakeRemover{fail: tc.err}, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err %v, want %q", err, tc.want)
			}
			if !inConfig(t, cfg.Path(), "immich") {
				t.Error("a failed removal there leaves it in this home")
			}
		})
	}
}

type fakeStacks struct {
	projects []stacks.Project
	err      error
}

func (f fakeStacks) Stacks(context.Context) ([]stacks.Project, error) { return f.projects, f.err }

func TestRemoteDockerHealth(t *testing.T) {
	cfg := pairedHome(t)
	cfg.Components = append(cfg.Components, config.Instance{ID: "sonarr", Host: "nas.lan", Install: true},
		config.Instance{ID: "navidrome", Host: "pi.lan", Install: true}, config.Instance{ID: "radicale", Host: "nas.lan", Install: true})
	cfg.Machines["pi.lan"] = config.Machine{Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:cd"}}
	crash := stacks.DockerState{RestartPolicy: "unless-stopped", Restarting: true, Restarts: 12, ExitCode: 1}
	agents := map[string]fakeStacks{
		"nas.lan": {projects: []stacks.Project{
			{Name: "hemb-immich", HEMB: true, Services: []stacks.Service{{Name: "immich-server", State: "running",
				Docker: stacks.DockerState{RestartPolicy: "unless-stopped", StartedAt: time.Now().Add(-time.Hour)}}}},
			{Name: "hemb-sonarr", HEMB: true, Services: []stacks.Service{{Name: "sonarr", State: "restarting", Docker: crash}}},
		}},
		"pi.lan": {err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: no route to host")}}, // off
	}
	var asked []string
	var mu sync.Mutex
	old := agentStacks
	t.Cleanup(func() { agentStacks = old })
	agentStacks = func(_ config.Config, host string) (interface {
		Stacks(context.Context) ([]stacks.Project, error)
	}, error) {
		mu.Lock()
		asked = append(asked, host)
		mu.Unlock()
		return agents[host], nil
	}
	nodes := []NodeStatus{
		{ID: "immich", Install: true, Host: "nas.lan"}, {ID: "sonarr", Install: true, Host: "nas.lan"},
		{ID: "radicale", Install: true, Host: "nas.lan"}, {ID: "navidrome", Install: true, Host: "pi.lan"},
		{ID: "jellyfin", Install: true, Local: true}, {ID: "home-assistant", Host: "192.168.1.60"},
	}
	h := remoteDockerHealth(context.Background(), cfg, nodes)
	if len(asked) != 2 {
		t.Errorf("each machine is asked once: %v", asked)
	}
	if r := h["immich"]; r == nil || !r.OK || r.Detail != "running" {
		t.Errorf("immich: %+v", r)
	}
	if s := h["sonarr"]; s == nil || s.OK || !strings.Contains(s.Detail, "keeps crashing") || !strings.HasPrefix(s.Fix, "on NAS (nas.lan): ") {
		t.Errorf("sonarr crash-loops on the NAS, and the fix says where: %+v", s)
	}
	for _, id := range []string{"radicale", "navidrome", "jellyfin", "home-assistant"} {
		if _, ok := h[id]; ok {
			t.Errorf("%s: nothing to say (not installed there yet, machine off, on this machine, or not HEMB's)", id)
		}
	}
}
