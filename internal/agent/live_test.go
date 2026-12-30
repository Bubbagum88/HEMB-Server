package agent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/live"
)

func installReq() InstallRequest {
	cfg := config.Default()
	cfg.Components = []config.Instance{{ID: "jellyfin", Install: true}}
	return InstallRequest{Version: "v1", ID: "jellyfin", Config: cfg}
}

// What a step does on the agent's machine reaches whoever watches on the controller, while it runs.
func TestInstallStreamsLiveProgress(t *testing.T) {
	s := newServer(t)
	seen := make(chan struct{})
	s.Install = func(ctx context.Context, _ config.Config, _ string, _ bool, _ func(Step)) (map[string]string, error) {
		ctx, end := live.Begin(ctx, "jellyfin", "install step 1 (install)", "downloading and starting it", live.Limits{})
		defer func() { _ = end() }()
		live.Say(ctx, "downloading: 1 of 3 parts done")
		select {
		case <-seen: // the controller heard it before this step ended
		case <-time.After(10 * time.Second):
			t.Error("the progress didn't arrive while the step ran")
		}
		return nil, nil
	}
	c := pairedClient(t, s)
	var once sync.Once
	var began bool
	lctx := live.With(ctx(t), func(e live.Event) {
		began = began || (e.Kind == live.Start && e.Component == "jellyfin")
		if e.Text == "downloading: 1 of 3 parts done" {
			once.Do(func() { close(seen) })
		}
	})
	if _, err := c.Install(lctx, installReq(), nil); err != nil {
		t.Fatal(err)
	}
	if !began {
		t.Error("the step's start didn't arrive")
	}
}

// Stop on the controller stops the work on the agent's machine too.
func TestHangingUpStopsTheAgentsWork(t *testing.T) {
	s := newServer(t)
	running, ended := make(chan struct{}), make(chan struct{})
	s.Install = func(ctx context.Context, _ config.Config, _ string, _ bool, _ func(Step)) (map[string]string, error) {
		close(running)
		<-ctx.Done()
		close(ended)
		return nil, ctx.Err()
	}
	c := pairedClient(t, s)
	cctx, cancel := context.WithCancel(ctx(t))
	go func() { <-running; cancel() }()
	if _, err := c.Install(cctx, installReq(), nil); err == nil {
		t.Error("no error from a stopped install")
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the agent carried on")
	}
}

// A machine that goes away in the middle of an install is noticed by its silence; one that's only slow isn't.
func TestSilentAgentIsNoticed(t *testing.T) {
	s := newServer(t)
	s.beat = 20 * time.Millisecond
	s.Install = func(context.Context, config.Config, string, bool, func(Step)) (map[string]string, error) {
		time.Sleep(900 * time.Millisecond) // slow, but the agent keeps saying it's there
		return map[string]string{"k": "v"}, nil
	}
	c := pairedClient(t, s)
	c.silent = 400 * time.Millisecond
	if saved, err := c.Install(ctx(t), installReq(), nil); err != nil || saved["k"] != "v" {
		t.Fatalf("a slow install: %v %v", saved, err)
	}

	gone := newServer(t)
	c = pairedClient(t, gone)
	c.silent, c.reconnect = 400*time.Millisecond, 500*time.Millisecond
	gone.beat = time.Hour // one sign at the start, then nothing: like a machine whose power went
	release := make(chan struct{})
	defer close(release)
	gone.Install = func(ctx context.Context, _ config.Config, _ string, _ bool, _ func(Step)) (map[string]string, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil, nil
	}
	_, err := c.Install(ctx(t), installReq(), nil)
	ne, ok := err.(interface{ Timeout() bool })
	if err == nil || !strings.Contains(err.Error(), "went silent") || !ok || !ne.Timeout() {
		t.Fatalf("a machine that went away: %v", err)
	}
}
