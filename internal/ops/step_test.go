package ops

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

func twoApps(t *testing.T) *engine.Plan {
	t.Helper()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.MediaDir, cfg.DownloadsDir = cfg.DataDir+"/media", cfg.DataDir+"/downloads" // never this machine's own
	cfg.StackDir = t.TempDir()
	cfg = cfg.WithPath(t.TempDir() + "/hemb.json")
	cfg.Components = []config.Instance{{ID: "jellyfin", Install: true}, {ID: "glances", Install: true}}
	return engine.Build(cfg, cat, sysinfo.Info{Graphics: sysinfo.Graphics{RenderGID: -1}})
}

// hangs is a docker whose compose up for one app never says anything and never ends until it's stopped.
func hangs(app string, started chan<- struct{}) (func(context.Context, string, ...string) ([]byte, error), func() []string) {
	var mu sync.Mutex
	var ran []string
	return func(ctx context.Context, name string, args ...string) ([]byte, error) {
		line := strings.Join(args, " ")
		mu.Lock()
		ran = append(ran, line)
		mu.Unlock()
		if strings.Contains(line, "-p hemb-"+app) && strings.Contains(line, " up ") {
			if started != nil {
				close(started)
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return nil, nil
	}, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), ran...) }
}

func upFor(ran []string, app string) bool {
	for _, l := range ran {
		if strings.Contains(l, "-p hemb-"+app) && strings.Contains(l, " up ") {
			return true
		}
	}
	return false
}

// An install that goes silent is ended and says why, and the next app is still installed.
func TestSilentInstallIsEndedAndTheRestGoesOn(t *testing.T) {
	old := quietLimit
	quietLimit = 50 * time.Millisecond
	defer func() { quietLimit = old }()
	p := twoApps(t)
	r := verbs.New(nil, p.Cfg.StackDir, false)
	r.Chown = func(string, int, int) error { return nil }
	exec, ran := hangs("jellyfin", nil)
	r.Exec = exec
	// stop at glances' own install: its later steps probe a program that isn't there
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res := Apply(ctx, p, r, func(sr StepResult) {
		if sr.Component == "glances" && strings.HasPrefix(sr.Label, "install step") {
			cancel()
		}
	})
	var jf *StepResult
	for i := range res {
		if res[i].Component == "jellyfin" && res[i].Outcome.Status == verbs.Failed {
			jf = &res[i]
		}
	}
	if jf == nil || !strings.Contains(jf.Outcome.Detail, "no progress for") || jf.Outcome.Text == "" {
		t.Fatalf("jellyfin: %+v", res)
	}
	if !upFor(ran(), "glances") {
		t.Errorf("glances wasn't installed: %v", ran())
	}
}

// Stop ends the running step at once and starts nothing new.
func TestStopStartsNothingNew(t *testing.T) {
	p := twoApps(t)
	r := verbs.New(nil, p.Cfg.StackDir, false)
	r.Chown = func(string, int, int) error { return nil }
	first, second := p.Nodes[0].Component.ID, p.Nodes[1].Component.ID
	started := make(chan struct{})
	exec, ran := hangs(first, started)
	r.Exec = exec
	view := &live.View{}
	ctx, cancel := context.WithCancel(live.With(context.Background(), view.Hear))
	defer cancel()
	done := make(chan []StepResult)
	go func() { done <- Apply(ctx, p, r, nil) }()
	select {
	case <-started:
	case res := <-done:
		t.Fatalf("it ended before the install started: %+v", res)
	}
	if n := view.Now(); n == nil || n.Component != first || n.Doing != "downloading and starting it" {
		t.Errorf("the running step: %+v", n)
	}
	cancel()
	select {
	case res := <-done:
		if last := res[len(res)-1]; last.Component != first || last.Outcome.Detail != stopped.Detail {
			t.Errorf("last step: %+v", last)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it didn't stop")
	}
	if upFor(ran(), second) {
		t.Errorf("%s was started after Stop", second)
	}
}

// A removal that's stopped leaves the app in the home, so it can be finished.
func TestStoppedRemovalKeepsTheApp(t *testing.T) {
	p := twoApps(t)
	if err := p.Cfg.Save(p.Cfg.Path()); err != nil {
		t.Fatal(err)
	}
	cat, _ := catalog.Load()
	r := verbs.New(nil, p.Cfg.StackDir, false)
	ctx, cancel := context.WithCancel(context.Background())
	r.Exec = func(context.Context, string, ...string) ([]byte, error) { cancel(); return nil, context.Canceled }
	after := engine.Build(Without(p.Cfg, "glances"), cat, p.Sys)
	if _, err := Remove(ctx, p, after, r, cat, "glances", nil); err == nil {
		t.Error("no error")
	}
	cfg, err := config.Load(p.Cfg.Path())
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Components) != 2 {
		t.Errorf("components: %+v", cfg.Components)
	}
}

func TestSecretsStayOutOfLiveLines(t *testing.T) {
	var got string
	ctx := live.With(context.Background(), func(e live.Event) { got = e.Text })
	ctx = hideSecrets(ctx, map[string]string{engine.SecretKey("DB"): "hunter2-long", "host": "192.168.1.2"})
	live.Send(ctx, live.Event{Kind: live.Line, Text: "login hunter2-long at 192.168.1.2"})
	if got != "login (hidden) at 192.168.1.2" {
		t.Error(got)
	}
}
