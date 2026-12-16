package agent

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// pairedClient pairs a client with s.
func pairedClient(t *testing.T, s *Server) *Client {
	t.Helper()
	addr := start(t, s, nil)
	code, err := NewCode(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	fp, token, _, err := Pair(ctx(t), addr, code, "controller")
	if err != nil {
		t.Fatal(err)
	}
	return &Client{Addr: addr, Fingerprint: fp, Token: token}
}

func TestRemove(t *testing.T) {
	s := newServer(t)
	var got []string
	s.Remove = func(_ context.Context, cfg config.Config, id string, dry bool, progress func(Step)) error {
		got = append(got, id)
		if dry {
			progress(Step{Component: id, Label: "stop", Outcome: verbs.Outcome{Status: verbs.Planned}})
			return nil
		}
		if id == "broken" {
			return errors.New("docker compose down failed")
		}
		progress(Step{Component: id, Label: "stop", Outcome: verbs.Outcome{Status: verbs.Done, Detail: "containers and network removed"}})
		cfg.Components = nil
		return cfg.Save(s.ConfigPath())
	}
	c := pairedClient(t, s)
	home := config.Default().WithPath(s.ConfigPath())
	home.Components = []config.Instance{{ID: "immich", Install: true}, {ID: "broken", Install: true}, {ID: "jellyfin", Host: "192.168.1.10"}}
	if err := home.Save(s.ConfigPath()); err != nil {
		t.Fatal(err)
	}

	var steps []Step
	if err := c.Remove(ctx(t), RemoveRequest{Version: "v1", ID: "immich", DryRun: true}, func(st Step) { steps = append(steps, st) }); err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].Outcome.Status != verbs.Planned {
		t.Errorf("dry run steps %+v", steps)
	}

	steps = nil
	if err := c.Remove(ctx(t), RemoveRequest{Version: "v1", ID: "immich"}, func(st Step) { steps = append(steps, st) }); err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].Outcome.Status != verbs.Done {
		t.Errorf("steps %+v", steps)
	}

	// again: it isn't there any more, which is what was asked
	steps = nil
	if err := c.Remove(ctx(t), RemoveRequest{Version: "v1", ID: "immich"}, func(st Step) { steps = append(steps, st) }); err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || !strings.Contains(steps[0].Outcome.Detail, "not installed on this machine") {
		t.Errorf("second removal: %+v", steps)
	}
	// an app another machine runs is never the agent's to remove
	if err := c.Remove(ctx(t), RemoveRequest{Version: "v1", ID: "jellyfin"}, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "immich,immich" {
		t.Errorf("the agent removed %v; only immich (dry run, then for real) was installed here", got)
	}

	if err := c.Remove(ctx(t), RemoveRequest{Version: "v2", ID: "immich"}, nil); err == nil || !strings.Contains(err.Error(), "same version") {
		t.Errorf("version mismatch: %v", err)
	}
	s.install.Lock()
	err := c.Remove(ctx(t), RemoveRequest{Version: "v1", ID: "immich"}, nil)
	s.install.Unlock()
	if err == nil || !strings.Contains(err.Error(), "already installing") {
		t.Errorf("busy: %v", err)
	}
	bad := &Client{Addr: c.Addr, Fingerprint: c.Fingerprint, Token: strings.Repeat("0", 64)}
	if err := bad.Remove(ctx(t), RemoveRequest{Version: "v1", ID: "immich"}, nil); err == nil || !strings.Contains(err.Error(), "not paired") {
		t.Errorf("unpaired: %v", err)
	}
}

func TestRemoveFailureReachesTheController(t *testing.T) {
	s := newServer(t)
	s.Remove = func(context.Context, config.Config, string, bool, func(Step)) error {
		return errors.New("docker compose down failed")
	}
	c := pairedClient(t, s)
	home := config.Default().WithPath(s.ConfigPath())
	home.Components = []config.Instance{{ID: "immich", Install: true}}
	if err := home.Save(s.ConfigPath()); err != nil {
		t.Fatal(err)
	}
	if err := c.Remove(ctx(t), RemoveRequest{Version: "v1", ID: "immich"}, nil); err == nil || err.Error() != "docker compose down failed" {
		t.Errorf("err %v", err)
	}
}

func TestRemoveOnAnOldAgent(t *testing.T) {
	s := newServer(t)
	ts := httptest.NewUnstartedServer(http.NotFoundHandler())
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{s.Cert}}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	c := &Client{Addr: strings.TrimPrefix(ts.URL, "https://"), Fingerprint: s.Fingerprint, Token: "x"}
	if err := c.Remove(ctx(t), RemoveRequest{Version: "v1", ID: "immich"}, nil); !errors.Is(err, ErrOldAgent) {
		t.Errorf("err %v", err)
	}
	if _, err := c.Stacks(ctx(t)); !errors.Is(err, ErrOldAgent) {
		t.Errorf("stacks: %v", err)
	}
}

func TestStacks(t *testing.T) {
	s := newServer(t)
	var dockerDown bool
	s.ListStacks = func(context.Context) ([]stacks.Project, error) {
		if dockerDown {
			return nil, errors.New("Cannot connect to the Docker daemon")
		}
		return []stacks.Project{
			{Name: "hemb-immich", HEMB: true, Services: []stacks.Service{{Name: "immich-server", State: "restarting",
				Docker: stacks.DockerState{Restarting: true, Restarts: 7}}}},
			{Name: "portainer", Services: []stacks.Service{{Name: "portainer", State: "running"}}}, // not HEMB's
		}, nil
	}
	c := pairedClient(t, s)
	got, err := c.Stacks(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "hemb-immich" || got[0].Services[0].Docker.Restarts != 7 {
		t.Errorf("only HEMB's projects, with Docker's record: %+v", got)
	}
	dockerDown = true
	if _, err := c.Stacks(ctx(t)); err == nil || !strings.Contains(err.Error(), "Docker doesn't answer") {
		t.Errorf("Docker down: %v", err)
	}
	bad := &Client{Addr: c.Addr, Fingerprint: c.Fingerprint, Token: strings.Repeat("0", 64)}
	if _, err := bad.Stacks(ctx(t)); err == nil || !strings.Contains(err.Error(), "not paired") {
		t.Errorf("unpaired: %v", err)
	}
}
