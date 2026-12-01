package ops

import (
	"context"
	"net"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

type offAgent struct{ calls *int }

func (a offAgent) Install(context.Context, agent.InstallRequest, func(agent.Step)) (map[string]string, error) {
	*a.calls++
	return nil, &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no route to host", Name: "nas.lan"}}
}

// TestOffMachineWaits: apps on a paired machine that is off wait (needs you, with how to turn it on), they don't
// fail, and the machine is asked once per apply, not once per app.
func TestOffMachineWaits(t *testing.T) {
	cfg := pairedHome(t)
	cfg.Components = []config.Instance{{ID: "immich", Host: "nas.lan", Install: true}, {ID: "navidrome", Host: "nas.lan", Install: true}}
	m := cfg.Machines["nas.lan"]
	m.PowerOn = "press its power button"
	cfg.Machines["nas.lan"] = m
	calls := 0
	old := agentInstaller
	defer func() { agentInstaller = old }()
	agentInstaller = func(config.Config, string) (interface {
		Install(context.Context, agent.InstallRequest, func(agent.Step)) (map[string]string, error)
	}, error) {
		return offAgent{&calls}, nil
	}
	cat, _ := catalog.Load()
	r := verbs.New(nil, t.TempDir(), false)
	r.Exec = func(context.Context, string, ...string) ([]byte, error) { return nil, nil }
	res := Apply(context.Background(), engine.Build(cfg, cat, sysinfo.Info{}), r, nil)
	waits := 0
	for _, s := range res {
		if s.Outcome.Status == verbs.Failed {
			t.Errorf("an off machine is not a failure: %+v", s)
		}
		if strings.HasPrefix(s.Label, "on NAS") && s.Outcome.Status == verbs.Manual && strings.Contains(s.Outcome.Text, "press its power button") {
			waits++
		}
	}
	if waits != 2 || calls != 1 {
		t.Fatalf("%d apps wait (want 2), the machine was asked %d times (want 1): %+v", waits, calls, res)
	}
}

func TestStartNeverStarted(t *testing.T) {
	rep := Report{Nodes: []NodeStatus{
		{ID: "immich", Name: "Immich", Local: true, Install: true, Docker: &DockerHealth{Containers: []ContainerHealth{
			{Service: "server", State: "created", Docker: stacks.DockerState{Container: "hemb-immich-server-1"}},
			{Service: "db", State: "running", Docker: stacks.DockerState{Container: "hemb-immich-db-1"}},
			{Service: "ml", State: "created", Docker: stacks.DockerState{Container: "hemb-immich-ml-1", Error: "no such device"}},
		}}},
		{ID: "plex", Name: "Plex", Local: true, Install: false, Docker: &DockerHealth{Containers: []ContainerHealth{
			{Service: "plex", State: "created", Docker: stacks.DockerState{Container: "plex"}},
		}}},
	}}
	var ran []string
	r := verbs.New(nil, t.TempDir(), false)
	r.Exec = func(_ context.Context, name string, args ...string) ([]byte, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		return nil, nil
	}
	got := StartNeverStarted(context.Background(), rep, r)
	if len(ran) != 1 || ran[0] != "docker start hemb-immich-server-1" || len(got) != 1 || got[0] != "Immich (server)" {
		t.Fatalf("ran %v, started %v: only HEMB's never-started container that Docker didn't refuse", ran, got)
	}
}
