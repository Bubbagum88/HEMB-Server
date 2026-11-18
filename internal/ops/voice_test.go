package ops

import (
	"context"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

func voiceStep(res []StepResult) *StepResult {
	for i := range res {
		if res[i].Label == "voice pipeline" {
			return &res[i]
		}
	}
	return nil
}

func TestApplyVoiceSteps(t *testing.T) {
	ctx := context.Background()
	cfg, haC, wy := setup(t, true)

	// no voice asked for: no step at all
	if s := voiceStep(Apply(ctx, plan(t, cfg, wy), verbs.New(haC, t.TempDir(), true), nil)); s != nil {
		t.Fatalf("voice step without voice: %+v", s)
	}
	cfg.Voice = &config.Voice{Want: "no"}
	if s := voiceStep(Apply(ctx, plan(t, cfg, wy), verbs.New(haC, t.TempDir(), true), nil)); s != nil {
		t.Fatalf("voice step for want=no: %+v", s)
	}

	cfg.Voice = &config.Voice{Want: "local", HACloud: "no"}
	s := voiceStep(Apply(ctx, plan(t, cfg, wy), verbs.New(haC, t.TempDir(), true), nil))
	if s == nil || s.Outcome.Status != verbs.Planned || !strings.Contains(s.Outcome.Detail, VoicePipeline) {
		t.Fatalf("dry run: %+v", s)
	}
	s = voiceStep(Apply(ctx, plan(t, cfg, wy), verbs.New(ha.New(cfg.HA.URL, ""), t.TempDir(), false), nil))
	if s == nil || s.Outcome.Status != verbs.Manual || !strings.Contains(s.Outcome.Detail, "token") {
		t.Fatalf("no token: %+v", s)
	}

	// Home Assistant Cloud's engines, only when the person has it and chose it: they pick it in HA
	cfg.Voice = &config.Voice{Want: "cloud-ok", HACloud: "yes", Profile: "cloud"}
	s = voiceStep(Apply(ctx, plan(t, cfg, wy), verbs.New(haC, t.TempDir(), true), nil))
	if s == nil || s.Outcome.Status != verbs.Manual || !strings.Contains(s.Outcome.URL, pipelinesPage) {
		t.Fatalf("cloud: %+v", s)
	}
	cfg.Voice.HACloud = "no" // chose cloud but doesn't have it: not treated as cloud
	if s = voiceStep(Apply(ctx, plan(t, cfg, wy), verbs.New(haC, t.TempDir(), true), nil)); s == nil || s.Outcome.Status != verbs.Planned {
		t.Fatalf("cloud without a subscription: %+v", s)
	}

	// no engines linked to Home Assistant
	cfg.Voice = &config.Voice{Want: "local", HACloud: "no"}
	cfg.Components = cfg.Components[:1]
	s = voiceStep(Apply(ctx, plan(t, cfg, wy), verbs.New(haC, t.TempDir(), true), nil))
	if s == nil || s.Outcome.Status != verbs.Manual || !strings.Contains(s.Outcome.Text, "Voice step") {
		t.Fatalf("no engines: %+v", s)
	}
	// no Home Assistant at all
	cfg.Components = nil
	s = voiceStep(Apply(ctx, plan(t, cfg, wy), verbs.New(haC, t.TempDir(), true), nil))
	if s == nil || s.Outcome.Status != verbs.Manual || !strings.Contains(s.Outcome.Detail, "Home Assistant") {
		t.Fatalf("no Home Assistant: %+v", s)
	}
}

// Home Assistant's Wyoming setup doesn't refuse a service it already has: HEMB checks by name first, so
// running apply again doesn't add a second entry.
func TestApplyDoesNotAddWyomingTwice(t *testing.T) {
	cfg, haC, wy := setup(t, true) // HA already has "parakeet"
	for _, r := range Apply(context.Background(), plan(t, cfg, wy), verbs.New(haC, t.TempDir(), false), nil) {
		if strings.HasPrefix(r.Label, "link") && (r.Outcome.Status != verbs.Done || !strings.Contains(r.Outcome.Detail, "already in Home Assistant")) {
			t.Fatalf("%s: %+v", r.Label, r.Outcome)
		}
	}
}
