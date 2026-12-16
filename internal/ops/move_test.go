package ops

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// moveHome: jellyfin here, immich on the NAS (data in /volume1/hemb there), a new R730 paired, HA OS on .60.
func moveHome(t *testing.T) (config.Config, *catalog.Catalog) {
	t.Helper()
	cfg := pairedHome(t)
	cfg.DataDir = "/srv/hemb"
	nas := cfg.Machines["nas.lan"]
	nas.DataDir = "/volume1/hemb"
	cfg.Machines["nas.lan"] = nas
	cfg.Machines["r730.lan"] = config.Machine{Name: "R730", DataDir: "/tank/hemb", Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:cd"}}
	cfg.Machines["192.168.1.60"] = config.Machine{Platform: "haos"}
	if err := cfg.Save(cfg.Path()); err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	return cfg, cat
}

func hostOf(t *testing.T, path, id string) string {
	t.Helper()
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range cfg.Components {
		if in.ID == id {
			return in.Host
		}
	}
	return "(gone)"
}

func TestPlanMoveRefuses(t *testing.T) {
	cfg, cat := moveHome(t)
	cfg.Components = append(cfg.Components, config.Instance{ID: "sonarr", Host: "nas.lan"}) // connected, not installed
	for _, tc := range []struct{ id, to, want string }{
		{"navidrome", "r730.lan", "isn't in this home"},
		{"sonarr", "r730.lan", "HEMB didn't install"},
		{"jellyfin", "tv.lan", "isn't paired"},
		{"jellyfin", "192.168.1.60", "isn't paired"},
		{"jellyfin", "local", "already runs on this machine"},
		{"immich", "NAS.lan", "already runs on NAS"},
	} {
		if _, err := PlanMove(cfg, cat, tc.id, tc.to); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s -> %s: %v, want %q", tc.id, tc.to, err, tc.want)
		}
	}
	m := cfg.Machines["192.168.1.60"]
	m.Agent = &config.AgentLink{Port: 8781, Fingerprint: "sha256:ee"}
	cfg.Machines["192.168.1.60"] = m
	if _, err := PlanMove(cfg, cat, "jellyfin", "192.168.1.60"); err == nil || !strings.Contains(err.Error(), "Home Assistant OS") {
		t.Errorf("into HA OS: %v", err)
	}
}

func TestMoveFromHereToAPairedMachine(t *testing.T) {
	cfg, cat := moveHome(t)
	mp, err := PlanMove(cfg, cat, "jellyfin", "R730.lan")
	if err != nil {
		t.Fatal(err)
	}
	if mp.From != "" || mp.To != "r730.lan" || len(mp.Folders) == 0 {
		t.Fatalf("plan %+v", mp)
	}
	for _, f := range mp.Folders {
		if !strings.HasPrefix(f.From, "/srv/hemb/jellyfin") || !strings.HasPrefix(f.To, "/tank/hemb/jellyfin") {
			t.Errorf("each folder goes from this machine's data_dir to the R730's: %+v", f)
		}
	}
	var ran []string
	r := verbs.New(nil, t.TempDir(), false)
	r.Exec = func(_ context.Context, name string, args ...string) ([]byte, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		return nil, nil
	}
	out, ready, err := Move(context.Background(), cfg, cat, r, mp, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ready {
		t.Error("without a way to copy the data, apply waits for the person")
	}
	if !strings.Contains(strings.Join(ran, "\n"), "docker compose -p hemb-jellyfin down") {
		t.Errorf("ran %v", ran)
	}
	if h := hostOf(t, cfg.Path(), "jellyfin"); h != "r730.lan" {
		t.Errorf("jellyfin's host is %q", h)
	}
	last := out[len(out)-1]
	if last.Outcome.Status != verbs.Manual || !strings.Contains(last.Outcome.Text, "rsync -aHAX --numeric-ids root@192.168.1.10:/srv/hemb/jellyfin") ||
		!strings.Contains(last.Outcome.Text, "hemb apply") {
		t.Errorf("copy instructions: %+v", last.Outcome)
	}
}

func TestMoveBetweenPairedMachinesWithCopy(t *testing.T) {
	cfg, cat := moveHome(t)
	f := &fakeRemover{}
	useRemover(t, f)
	var copied []DataMove
	old := CopyData
	t.Cleanup(func() { CopyData = old })
	CopyData = func(_ context.Context, _ config.Config, id, from, to string, folders []DataMove, emit func(StepResult)) error {
		if id != "immich" || from != "nas.lan" || to != "r730.lan" {
			t.Errorf("copy %s %s -> %s", id, from, to)
		}
		copied = folders
		return nil
	}
	mp, err := PlanMove(cfg, cat, "immich", "r730.lan")
	if err != nil {
		t.Fatal(err)
	}
	r := verbs.New(nil, t.TempDir(), false)
	r.Exec = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "docker" {
			t.Errorf("docker ran here for an app on other machines: %v", args)
		}
		return nil, nil
	}
	_, ready, err := Move(context.Background(), cfg, cat, r, mp, nil)
	if err != nil || !ready {
		t.Fatalf("ready=%v err=%v", ready, err)
	}
	if f.req.ID != "immich" || f.n != 1 {
		t.Errorf("the NAS's agent takes it down: %+v", f.req)
	}
	if len(copied) == 0 || !strings.HasPrefix(copied[0].From, "/volume1/hemb/immich") || !strings.HasPrefix(copied[0].To, "/tank/hemb/immich") {
		t.Errorf("copied %+v", copied)
	}
	if h := hostOf(t, cfg.Path(), "immich"); h != "r730.lan" {
		t.Errorf("host %q", h)
	}
}

func TestMoveStopsWhenTheOldMachineIsOff(t *testing.T) {
	cfg, cat := moveHome(t)
	useRemover(t, &fakeRemover{fail: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: no route to host")}})
	mp, err := PlanMove(cfg, cat, "immich", "local")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Move(context.Background(), cfg, cat, verbs.New(nil, t.TempDir(), false), mp, nil); err == nil || !strings.Contains(err.Error(), "doesn't answer") {
		t.Errorf("err %v", err)
	}
	if h := hostOf(t, cfg.Path(), "immich"); h != "nas.lan" {
		t.Errorf("nothing changes when the old machine is off: host %q", h)
	}
}

func TestMoveDryRunAndFailedCopy(t *testing.T) {
	cfg, cat := moveHome(t)
	mp, err := PlanMove(cfg, cat, "jellyfin", "r730.lan")
	if err != nil {
		t.Fatal(err)
	}
	r := verbs.New(nil, t.TempDir(), true)
	r.Exec = func(context.Context, string, ...string) ([]byte, error) {
		t.Error("a dry run runs nothing")
		return nil, nil
	}
	out, ready, err := Move(context.Background(), cfg, cat, r, mp, nil)
	if err != nil || ready || len(out) < 3 {
		t.Fatalf("dry run: %+v %v %v", out, ready, err)
	}
	if h := hostOf(t, cfg.Path(), "jellyfin"); h != "" {
		t.Errorf("dry run changed the host to %q", h)
	}

	old := CopyData
	t.Cleanup(func() { CopyData = old })
	CopyData = func(context.Context, config.Config, string, string, string, []DataMove, func(StepResult)) error {
		return errors.New("disk full on the R730")
	}
	r = verbs.New(nil, t.TempDir(), false)
	r.Exec = func(context.Context, string, ...string) ([]byte, error) { return nil, nil }
	_, ready, err = Move(context.Background(), cfg, cat, r, mp, nil)
	if err == nil || ready || !strings.Contains(err.Error(), "hemb move jellyfin --to local") {
		t.Errorf("a failed copy says how to go back: %v", err)
	}
}

func TestMoveBackBeforeApply(t *testing.T) {
	// moved to the NAS but not applied yet: the NAS's agent never had it, so there's no data to bring back
	cfg, cat := moveHome(t)
	old := agentRemover
	t.Cleanup(func() { agentRemover = old })
	agentRemover = func(config.Config, string) (interface {
		Remove(context.Context, agent.RemoveRequest, func(agent.Step)) error
	}, error) {
		return notThere{}, nil
	}
	mp, err := PlanMove(cfg, cat, "immich", "local")
	if err != nil {
		t.Fatal(err)
	}
	r := verbs.New(nil, t.TempDir(), false)
	_, ready, err := Move(context.Background(), cfg, cat, r, mp, nil)
	if err != nil || !ready {
		t.Errorf("ready=%v err=%v: nothing to copy, apply can go ahead", ready, err)
	}
}

type notThere struct{}

func (notThere) Remove(_ context.Context, req agent.RemoveRequest, progress func(agent.Step)) error {
	progress(agent.Step{Component: req.ID, Label: "remove", Outcome: verbs.Outcome{Status: verbs.Done, Detail: agent.NotInstalledHere}})
	return nil
}
