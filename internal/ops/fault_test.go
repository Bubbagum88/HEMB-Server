package ops

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/faulttest"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// The power-cut tests: an apply or a remove on one machine is cut off at every file write and every docker
// command, then run again; the machine must end up exactly as if it had never been interrupted, and a password
// that was already on the disk must never be replaced by a new one (the database was set up with it).

var faultScenarios = map[string]faulttest.Scenario{
	"apply":  faultApply,
	"remove": faultRemove,
	"paired": faultPaired,
}

func TestFaultChild(t *testing.T) { faulttest.Child(t, faultScenarios) }

func faultConfig(dir string) config.Config {
	cfg := config.Default().WithPath(filepath.Join(dir, "etc", "hemb.json"))
	cfg.DataDir = filepath.Join(dir, "hemb")
	cfg.MediaDir = filepath.Join(dir, "hemb", "media")
	cfg.DownloadsDir = filepath.Join(dir, "hemb", "downloads")
	cfg.StackDir = filepath.Join(dir, "stack")
	cfg.Components = []config.Instance{{ID: "immich", Install: true}, {ID: "navidrome", Install: true}}
	return cfg
}

func faultSetup(t *testing.T, dir string) {
	if err := faultConfig(dir).Save(filepath.Join(dir, "etc", "hemb.json")); err != nil {
		t.Fatal(err)
	}
}

// faultRunner is what hemb apply runs with, against the fake Docker in dir. The context is already done, so the
// wait-for steps after each compose up end at once: what's tested is everything up to the program answering.
func faultRunner(t *testing.T, dir string) (config.Config, *catalog.Catalog, *verbs.Runner, context.Context) {
	cfg, err := config.Load(filepath.Join(dir, "etc", "hemb.json"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	events.File = ""
	r := verbs.New(nil, cfg.StackDir, false)
	r.Exec = faulttest.NewDocker(dir).Exec
	r.Chown = func(string, int, int) error { return nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return cfg, cat, r, ctx
}

func faultApply(t *testing.T, dir string) {
	cfg, cat, r, ctx := faultRunner(t, dir)
	Apply(ctx, engine.Build(cfg, cat, sysinfo.Info{Arch: "amd64", RAMMB: 16000}), r, nil)
}

// faultRemove: the setup has both apps applied; navidrome is taken out.
func faultRemove(t *testing.T, dir string) {
	cfg, cat, r, ctx := faultRunner(t, dir)
	sys := sysinfo.Info{Arch: "amd64", RAMMB: 16000}
	if _, err := Remove(ctx, engine.Build(cfg, cat, sys), engine.Build(Without(cfg, "navidrome"), cat, sys), r, cat, "navidrome", nil); err != nil {
		t.Fatal(err)
	}
}

// secretFiles: the secrets in a state, by file, for masking.
func secretFiles(st faulttest.State) map[string]string {
	m := map[string]string{}
	for f := range st.Files {
		if _, name, ok := strings.Cut(f, "etc/secrets/"); ok {
			m[f] = name
		}
	}
	return m
}

// sameMachine compares the resumed machine with the uninterrupted one, and checks no password on the disk at
// the cut was replaced.
func sameMachine(t *testing.T, point, ref, got, atCrash string) {
	t.Helper()
	w, g, c := faulttest.Read(t, ref), faulttest.Read(t, got), faulttest.Read(t, atCrash)
	for f := range secretFiles(c) {
		if v := strings.TrimSpace(c.Files[f]); v != "" && strings.TrimSpace(g.Files[f]) != v {
			t.Errorf("cut at %q: %s was on the disk and was replaced when resuming", point, f)
		}
	}
	if d := faulttest.Diff(w.Mask(secretFiles(w)), g.Mask(secretFiles(g)), nil); len(d) > 0 {
		t.Errorf("cut at %q, then resumed: the machine differs from an uninterrupted run:\n%s", point, strings.Join(d, "\n"))
	}
}

func TestPowerCutDuringApply(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process per crash point")
	}
	n := faulttest.Walk(t, "apply", faultSetup, sameMachine)
	t.Logf("apply: %d crash points", n)
}

func TestPowerCutDuringRemove(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process per crash point")
	}
	applied := func(t *testing.T, dir string) {
		faultSetup(t, dir)
		faultApply(t, dir) // no crash points outside a child
	}
	n := faulttest.Walk(t, "remove", applied, sameMachine)
	t.Logf("remove: %d crash points", n)
}

// diskAgent is a paired machine's agent with its own disk (dir/nas) and Docker: it keeps the app's view of the home
// and secrets there and runs the same install steps, like hemb agent does. A cut stops both machines (one power
// strip), the harder case: neither finishes what it started.
type diskAgent struct{ dir string }

func (a diskAgent) Install(ctx context.Context, req agent.InstallRequest, progress func(agent.Step)) (map[string]string, error) {
	if faulttest.Point("before asking the agent to install " + req.ID) {
		return nil, errors.New("dial tcp nas.lan:8781: connect: no route to host") // the NAS is off
	}
	cfg := req.Config.WithPath(filepath.Join(a.dir, "etc", "hemb.json"))
	cfg.StackDir = filepath.Join(a.dir, "stack")
	for opt, v := range req.Secrets {
		if err := cfg.SetSecret(req.ID, opt, v); err != nil {
			return nil, err
		}
	}
	if err := cfg.Save(cfg.Path()); err != nil {
		return nil, err
	}
	cat, err := catalog.Load()
	if err != nil {
		return nil, err
	}
	r := verbs.New(nil, cfg.StackDir, false)
	r.Exec = faulttest.NewDocker(a.dir).Exec
	r.Chown = func(string, int, int) error { return nil }
	saved, err := InstallOne(ctx, engine.Build(cfg, cat, sysinfo.Info{Arch: "amd64", RAMMB: 16000}), r, req.ID, func(sr StepResult) {
		progress(agent.Step{Component: sr.Component, Label: sr.Label, Outcome: sr.Outcome})
	})
	faulttest.Point("after the agent installed " + req.ID + ", before the answer arrives")
	return saved, err
}

func pairedSetup(t *testing.T, dir string) {
	cfg := faultConfig(dir)
	cfg.ServerIP = "192.168.1.10"
	cfg.Components = []config.Instance{{ID: "immich", Host: "nas.lan", Install: true}, {ID: "navidrome", Install: true}}
	cfg.Machines = map[string]config.Machine{"nas.lan": {Name: "NAS", DataDir: filepath.Join(dir, "nas", "data"),
		MediaDir: filepath.Join(dir, "nas", "media"), PUID: 1026, PGID: 100, Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:ab"}}}
	if err := cfg.Save(cfg.Path()); err != nil {
		t.Fatal(err)
	}
}

// faultPaired: immich installs on a paired NAS through its agent, navidrome here.
func faultPaired(t *testing.T, dir string) {
	agentInstaller = func(config.Config, string) (interface {
		Install(context.Context, agent.InstallRequest, func(agent.Step)) (map[string]string, error)
	}, error) {
		return diskAgent{filepath.Join(dir, "nas")}, nil
	}
	faultApply(t, dir)
}

// sameOnBoth: like sameMachine, and the NAS's copy of each password is the controller's.
func sameOnBoth(t *testing.T, point, ref, got, atCrash string) {
	t.Helper()
	sameMachine(t, point, ref, got, atCrash)
	g := faulttest.Read(t, got)
	for f, v := range g.Files {
		if strings.HasPrefix(f, "nas/etc/secrets/") {
			if here := g.Files["etc/secrets/"+strings.TrimPrefix(f, "nas/etc/secrets/")]; strings.TrimSpace(here) != strings.TrimSpace(v) {
				t.Errorf("cut at %q: %s on the NAS isn't the password kept here", point, f)
			}
		}
	}
}

func TestPowerCutDuringPairedInstall(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process per crash point")
	}
	n := faulttest.Walk(t, "paired", pairedSetup, sameOnBoth)
	t.Logf("paired: %d crash points", n)
}

// The same walks with failures instead of cuts: a docker command or the agent fails once (an image pull, the NAS
// off), and running apply again finishes the job.
func TestFailedStepThenRetry(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process per command")
	}
	for _, c := range []struct {
		name  string
		setup func(*testing.T, string)
		same  func(*testing.T, string, string, string, string)
	}{{"apply", faultSetup, sameMachine}, {"paired", pairedSetup, sameOnBoth}} {
		t.Run(c.name, func(t *testing.T) {
			n := faulttest.WalkFailures(t, c.name, c.setup, c.same)
			t.Logf("%s: %d commands failed one at a time", c.name, n)
		})
	}
}
