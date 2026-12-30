package ops

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/probe"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// VoicePipeline is the name of the Assist pipeline HEMB makes and keeps; a pipeline by another name is the
// person's and HEMB never changes it.
const VoicePipeline = "HEMB voice"

// pipelinesPage is Home Assistant's voice assistants settings page.
const pipelinesPage = "/config/voice-assistants/assistants"

// applyVoice builds HEMB's Assist pipeline from the engines Home Assistant is linked to (docs/voice-setup.md
// section 4, step 3), after the links have run. It returns false when the person didn't ask for voice.
func applyVoice(ctx context.Context, p *engine.Plan, r *verbs.Runner) (StepResult, bool) {
	v := p.Cfg.Voice
	if !v.Active() {
		return StepResult{}, false
	}
	if !r.DryRun {
		sctx, end := live.Begin(ctx, "home-assistant", "voice pipeline", "setting up the voice assistant", live.Limits{Total: stepLimit})
		ctx = sctx
		defer func() { _ = end() }()
	}
	var stt, tts *engine.Route
	haInPlan := false
	for _, n := range p.Nodes {
		haInPlan = haInPlan || n.Component.ID == "home-assistant"
	}
	for i := range p.Routes {
		rt := &p.Routes[i]
		if rt.Consumer.Component.ID != "home-assistant" {
			continue
		}
		if rt.Need.Protocol == "wyoming" && rt.Provider != nil {
			switch rt.Need.Kind {
			case "stt":
				stt = rt
			case "tts":
				tts = rt
			}
		}
	}
	res := func(o verbs.Outcome) (StepResult, bool) {
		return StepResult{Component: "home-assistant", Label: "voice pipeline", Outcome: o}, true
	}
	page := strings.TrimRight(p.Cfg.HA.URL, "/") + pipelinesPage
	if !haInPlan {
		return res(verbs.Outcome{Status: verbs.Manual, Detail: "voice needs Home Assistant, and it isn't linked",
			Text: "Link Home Assistant on the setup page's Smart home step, then run apply again."})
	}
	if v.Adopted != nil {
		return res(keepAdopted(ctx, p, r, stt, tts, page))
	}
	if v.Profile == "cloud" && v.HasCloud() && v.Want == "cloud-ok" {
		return res(verbs.Outcome{Status: verbs.Manual, Detail: "you chose Home Assistant Cloud's speech engines", URL: page,
			Text: "In Home Assistant, open Settings, Voice assistants, and pick Home Assistant Cloud for speech-to-text and text-to-speech in your assistant."})
	}
	if stt == nil || tts == nil {
		return res(verbs.Outcome{Status: verbs.Manual, Detail: "no speech-to-text or voice engine is linked to Home Assistant yet",
			Text: "Run the setup page's Voice step (it picks the engines for this machine), then apply again."})
	}
	if r.DryRun {
		return res(verbs.Outcome{Status: verbs.Planned, Detail: fmt.Sprintf("make the Assist pipeline %q with %s and %s", VoicePipeline, stt.Provider.Component.Name, tts.Provider.Component.Name)})
	}
	if !r.HA.HasToken() {
		return res(verbs.Outcome{Status: verbs.Manual, Detail: "HEMB has no Home Assistant token",
			Text: "Save a long-lived token on the setup page's Smart home step, then run apply again."})
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	sttEntity, err := wyomingEntity(ctx, r.HA, stt, "stt")
	if err == nil {
		var ttsEntity string
		if ttsEntity, err = wyomingEntity(ctx, r.HA, tts, "tts"); err == nil {
			return res(ensureVoicePipeline(ctx, p, r.HA, tts, sttEntity, ttsEntity, page))
		}
	}
	return res(verbs.Outcome{Status: verbs.Manual, Detail: err.Error(), URL: page,
		Text: "Home Assistant may still be adding the speech services: run apply again in a minute. If it stays, check Settings, Devices & services, Wyoming."})
}

func ensureVoicePipeline(ctx context.Context, p *engine.Plan, c *ha.Client, tts *engine.Route, sttEntity, ttsEntity, page string) verbs.Outcome {
	v := p.Cfg.Voice
	lang := v.BaseLang()
	voiceID := p.Vars(tts.Provider, nil, nil)["voice"] // Piper's voice option; empty for engines without one
	ttsLang := lang
	if l, _, ok := strings.Cut(voiceID, "-"); ok && strings.Contains(l, "_") {
		ttsLang = l // Piper voices start with their language: en_US-hfc_female-medium
	}
	want := ha.Pipeline{Name: VoicePipeline, Language: lang, ConversationEngine: "conversation.home_assistant",
		ConversationLanguage: lang, STTEngine: sttEntity, STTLanguage: lang, TTSEngine: ttsEntity, TTSLanguage: ttsLang,
		TTSVoice: voiceID, PreferLocalIntents: true}
	ws, err := c.Dial(ctx)
	if err != nil {
		return verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}
	}
	defer ws.Close()
	_, did, err := ws.EnsurePipeline(ctx, want, true)
	if err != nil {
		return verbs.Outcome{Status: verbs.Failed, Detail: err.Error(), URL: page}
	}
	if did == "" {
		did = "already set up"
	}
	return verbs.Outcome{Status: verbs.Done, URL: page,
		Detail: fmt.Sprintf("Assist pipeline %q %s: %s, %s, Home Assistant's own commands", VoicePipeline, did, sttEntity, ttsEntity)}
}

// wyomingEntity finds the stt or tts entity Home Assistant made for the service a route links to: HEMB asks
// the service its name, finds Home Assistant's Wyoming entry with that name, then the entry's entity.
func wyomingEntity(ctx context.Context, c *ha.Client, rt *engine.Route, domain string) (string, error) {
	name, err := probe.WyomingName(ctx, rt.Provider.Host, strconv.Itoa(rt.Endpoint.Port))
	if err != nil || name == "" {
		return "", fmt.Errorf("%s didn't say its name (%v)", rt.Provider.Component.Name, err)
	}
	entries, err := c.Entries(ctx, "wyoming")
	if err != nil {
		return "", err
	}
	var ids []string
	for _, e := range entries {
		if e.Title == name {
			ids = append(ids, e.EntryID)
		}
	}
	if len(ids) == 0 {
		return "", fmt.Errorf("Home Assistant has no Wyoming entry for %s (%s) yet", rt.Provider.Component.Name, name)
	}
	ws, err := c.Dial(ctx)
	if err != nil {
		return "", err
	}
	defer ws.Close()
	for _, id := range ids {
		ents, err := ws.EntryEntities(ctx, id, domain)
		if err != nil {
			return "", err
		}
		if len(ents) > 0 {
			return ents[0], nil
		}
	}
	return "", fmt.Errorf("Home Assistant's %s entry has no %s entity yet", name, domain)
}

// keepAdopted looks after the person's own pipeline (hemb voice adopt) instead of making HEMB's: it stays
// named as it is, keeps the agent recorded when it was adopted, and stays preferred if it was. Only its speech
// engines follow the programs HEMB links to Home Assistant, so moving the speech service (say, from a laptop
// to a HEMB-installed container) updates the pipeline. Everything else in it is left as Home Assistant has it.
func keepAdopted(ctx context.Context, p *engine.Plan, r *verbs.Runner, stt, tts *engine.Route, page string) verbs.Outcome {
	ad := p.Cfg.Voice.Adopted
	if r.DryRun {
		return verbs.Outcome{Status: verbs.Planned, Detail: fmt.Sprintf("keep your Assist pipeline %q with agent %s", ad.Name, ad.Agent)}
	}
	if !r.HA.HasToken() {
		return verbs.Outcome{Status: verbs.Manual, Detail: "HEMB has no Home Assistant token",
			Text: "Save a long-lived token on the setup page's Smart home step, then run apply again."}
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	ws, err := r.HA.Dial(ctx)
	if err != nil {
		return verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}
	}
	defer ws.Close()
	list, _, err := ws.Pipelines(ctx)
	if err != nil {
		return verbs.Outcome{Status: verbs.Failed, Detail: err.Error(), URL: page}
	}
	var want *ha.Pipeline
	for i := range list {
		if list[i].Name == ad.Name {
			want = &list[i]
		}
	}
	if want == nil {
		return verbs.Outcome{Status: verbs.Manual, URL: page,
			Detail: fmt.Sprintf("your Assist pipeline %q isn't in Home Assistant any more", ad.Name),
			Text:   "If you renamed it, run hemb voice adopt again to keep the new one. To let HEMB build its own pipeline instead, remove \"adopted\" from the voice section of hemb.json."}
	}
	agent := ad.Agent
	if ad.AgentPlatform != "" && ad.AgentPlatform != "homeassistant" {
		ents, err := ws.Entities(ctx)
		if err != nil {
			return verbs.Outcome{Status: verbs.Failed, Detail: err.Error(), URL: page}
		}
		var ok bool
		if agent, ok = currentAgent(ents, ad); !ok {
			return verbs.Outcome{Status: verbs.Manual, URL: page,
				Detail: fmt.Sprintf("Home Assistant has no %s agent, so your pipeline %q was left as it is", ad.AgentPlatform, ad.Name),
				Text:   agentHint(p, ad.AgentPlatform)}
		}
	}
	var changed []string
	if want.ConversationEngine != agent {
		want.ConversationEngine = agent
		changed = append(changed, "agent back to "+agent)
	}
	if stt != nil {
		e, err := wyomingEntity(ctx, r.HA, stt, "stt")
		if err != nil {
			return verbs.Outcome{Status: verbs.Manual, Detail: err.Error(), URL: page,
				Text: "Home Assistant may still be adding the speech service: run apply again in a minute."}
		}
		if e != want.STTEngine {
			want.STTEngine = e
			changed = append(changed, "speech-to-text "+e)
		}
	}
	if tts != nil {
		e, err := wyomingEntity(ctx, r.HA, tts, "tts")
		if err != nil {
			return verbs.Outcome{Status: verbs.Manual, Detail: err.Error(), URL: page,
				Text: "Home Assistant may still be adding the voice service: run apply again in a minute."}
		}
		if e != want.TTSEngine {
			want.TTSEngine = e
			want.TTSVoice = p.Vars(tts.Provider, nil, nil)["voice"] // the old engine's voice may not exist in the new one
			changed = append(changed, "voice "+e)
		}
	}
	_, did, err := ws.EnsurePipeline(ctx, *want, ad.Preferred)
	if err != nil {
		return verbs.Outcome{Status: verbs.Failed, Detail: err.Error(), URL: page}
	}
	detail := fmt.Sprintf("your Assist pipeline %q is as adopted (agent %s)", ad.Name, ad.Agent)
	if did != "" {
		detail = fmt.Sprintf("your Assist pipeline %q %s", ad.Name, did)
		if len(changed) > 0 {
			detail += ": " + strings.Join(changed, ", ")
		}
	}
	return verbs.Outcome{Status: verbs.Done, URL: page, Detail: detail}
}

// currentAgent is the adopted agent's entity, or, when Home Assistant no longer has it (rebuilt, or the
// integration set up again under another name), the conversation agent the same integration has now.
func currentAgent(ents []ha.RegistryEntity, ad *config.AdoptedPipeline) (string, bool) {
	var other string
	for _, e := range ents {
		if e.DisabledBy != "" || e.Platform != ad.AgentPlatform || !strings.HasPrefix(e.EntityID, "conversation.") {
			continue
		}
		if e.EntityID == ad.Agent {
			return e.EntityID, true
		}
		if other == "" {
			other = e.EntityID
		}
	}
	return other, other != ""
}

// agentHint says how to get the agent back: its key, when the catalog knows the integration.
func agentHint(p *engine.Plan, platform string) string {
	for _, n := range p.Nodes {
		for _, e := range n.Component.Provides {
			if e.Kind == "agent" && e.Protocol == platform {
				return fmt.Sprintf("Give HEMB the agent's API key (hemb options %s), so apply adds the %s integration to Home Assistant, then run apply again. Or add it in Home Assistant yourself.", n.Component.ID, platform)
			}
		}
	}
	return fmt.Sprintf("Add the %s integration in Home Assistant (Settings > Devices & services), then run apply again.", platform)
}
