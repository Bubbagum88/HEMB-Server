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

func TestRemoveRefusesAnAppOnAnotherMachine(t *testing.T) {
	cfg := pairedHome(t)
	if err := cfg.Save(cfg.Path()); err != nil {
		t.Fatal(err)
	}
	cat, _ := catalog.Load()
	p := engine.Build(cfg, cat, sysinfo.Info{})
	_, err := Remove(context.Background(), p, p, verbs.New(nil, t.TempDir(), true), cat, "immich", nil)
	if err == nil || !strings.Contains(err.Error(), "through its agent") {
		t.Errorf("remove: %v", err)
	}
}
