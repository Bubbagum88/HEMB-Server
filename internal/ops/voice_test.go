package ops

import (
	"context"
	"net"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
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

// An adopted pipeline (hemb voice adopt) is kept as the person's: HEMB doesn't make "HEMB voice", puts the
// agent back if it changed, keeps it preferred, and asks when the pipeline is gone.
func TestApplyKeepsAnAdoptedPipeline(t *testing.T) {
	ctx := context.Background()
	cfg, _, wy := setup(t, true) // its speech bridge calls itself "parakeet", like the fake's Wyoming entry
	f := hatest.Start(t, hatest.Awexa())
	haHost, haPort, _ := net.SplitHostPort(strings.TrimPrefix(f.URL, "http://"))
	cfg.HA.URL = f.URL
	cfg.Components[0] = config.Instance{ID: "home-assistant", Host: haHost, Vars: map[string]string{"port": haPort}}
	cfg.Voice = &config.Voice{Want: "cloud-ok", Adopted: &config.AdoptedPipeline{Name: "Awexa", Agent: "conversation.claude",
		AgentPlatform: "anthropic", Preferred: true}}
	run := func(dry bool) *StepResult {
		return voiceStep(Apply(ctx, plan(t, cfg, wy), verbs.New(ha.New(f.URL, hatest.Token), t.TempDir(), dry), nil))
	}

	if s := run(true); s == nil || s.Outcome.Status != verbs.Planned || !strings.Contains(s.Outcome.Detail, `"Awexa"`) {
		t.Fatalf("dry run: %+v", s)
	}
	s := run(false)
	if s == nil || s.Outcome.Status != verbs.Done || !strings.Contains(s.Outcome.Detail, "as adopted") {
		t.Fatalf("first apply: %+v", s)
	}
	if f.Changed() || f.Pipeline(VoicePipeline) != nil {
		t.Fatalf("apply changed a pipeline that was already right: %v", f.Calls)
	}

	// someone switched the agent and the preferred pipeline in Home Assistant: apply puts them back
	f.Mu.Lock()
	f.Pipelines[1]["conversation_engine"] = "conversation.home_assistant"
	f.Preferred = "p-ha"
	f.Mu.Unlock()
	s = run(false)
	if s == nil || s.Outcome.Status != verbs.Done || !strings.Contains(s.Outcome.Detail, "agent back to conversation.claude") {
		t.Fatalf("drift: %+v", s)
	}
	if p := f.Pipeline("Awexa"); p["conversation_engine"] != "conversation.claude" || p["tts_voice"] != "en_US-lessac-medium" || f.Preferred != "p-awexa" {
		t.Fatalf("after drift: %v preferred %s", p, f.Preferred)
	}

	// the pipeline was renamed: HEMB asks instead of making a new one
	f.Mu.Lock()
	f.Pipelines[1]["name"] = "Kitchen"
	f.Calls = nil
	f.Mu.Unlock()
	s = run(false)
	if s == nil || s.Outcome.Status != verbs.Manual || !strings.Contains(s.Outcome.Text, "hemb voice adopt") || f.Changed() {
		t.Fatalf("renamed: %+v %v", s, f.Calls)
	}
}

// The adopted agent comes through a rebuild: an Anthropic integration already in Home Assistant counts as linked
// without HEMB holding its key, and when the agent's entity changed (Home Assistant set up again), the pipeline
// gets the same integration's new agent; with no agent at all, apply says how to get it back.
func TestAdoptedAgentThroughARebuild(t *testing.T) {
	ctx := context.Background()
	cfg, _, wy := setup(t, true)
	f := hatest.Start(t, hatest.Awexa())
	haHost, haPort, _ := net.SplitHostPort(strings.TrimPrefix(f.URL, "http://"))
	cfg.HA.URL = f.URL
	cfg.Components[0] = config.Instance{ID: "home-assistant", Host: haHost, Vars: map[string]string{"port": haPort}}
	cfg.Components = append(cfg.Components, config.Instance{ID: "anthropic"})
	cfg.Voice = &config.Voice{Want: "cloud-ok", Adopted: &config.AdoptedPipeline{Name: "Awexa", Agent: "conversation.claude",
		AgentPlatform: "anthropic", Preferred: true}}
	run := func() []StepResult {
		return Apply(ctx, plan(t, cfg, wy), verbs.New(ha.New(f.URL, hatest.Token), t.TempDir(), false), nil)
	}

	res := run()
	var link *StepResult
	for i := range res {
		if strings.Contains(res[i].Label, "agent (anthropic)") {
			link = &res[i]
		}
	}
	if link == nil || link.Outcome.Status != verbs.Done || !strings.Contains(link.Outcome.Detail, "doesn't need its key") {
		t.Fatalf("agent link: %+v\n%+v", link, res)
	}

	// Home Assistant set up again: the integration's agent has a new entity id
	f.Mu.Lock()
	for _, e := range f.Entities {
		if e["entity_id"] == "conversation.claude" {
			e["entity_id"] = "conversation.claude_conversation"
		}
	}
	f.Mu.Unlock()
	if s := voiceStep(run()); s == nil || s.Outcome.Status != verbs.Done || f.Pipeline("Awexa")["conversation_engine"] != "conversation.claude_conversation" {
		t.Fatalf("new agent entity: %+v %v", s, f.Pipeline("Awexa"))
	}

	// no Anthropic agent at all: the pipeline is left alone
	f.Mu.Lock()
	f.Entities = f.Entities[:2]
	f.Calls = nil
	f.Mu.Unlock()
	s := voiceStep(run())
	if s == nil || s.Outcome.Status != verbs.Manual || !strings.Contains(s.Outcome.Text, "hemb options anthropic") || f.Changed() {
		t.Fatalf("no agent: %+v %v", s, f.Calls)
	}
}
