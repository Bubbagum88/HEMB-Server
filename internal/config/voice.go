package config

import (
	"regexp"
	"strings"
)

// Voice is what the person told the wizard's Voice step (docs/voice-setup.md section 4). HEMB never assumes
// any of it: in particular, Home Assistant Cloud is only used when the person says they already have it.
type Voice struct {
	// Want: "no" (no voice assistant), "local" (fully local) or "cloud-ok" (cloud services may help).
	Want string `json:"want"`
	// Devices that will listen: "voice-speaker" (Home Assistant Voice or another ESPHome speaker, path A),
	// "echo" (a repurposed Echo, path B), "linux-box" (a spare Raspberry Pi or computer, path C),
	// "phones" (phones, tablets and browsers, path D).
	Devices []string `json:"devices,omitempty"`
	// Echo is which Echo, when Devices has "echo": dot2, dot3, echo2, show, spot, newer (Dot 4/5 and later:
	// no unlock, so they go through path E).
	Echo string `json:"echo,omitempty"`
	// Link: stock assistants to keep using with Home Assistant (path E): "alexa", "google", "siri".
	Link []string `json:"link,omitempty"`
	// HACloud: does the person have a Home Assistant Cloud (Nabu Casa) subscription? "yes", "no", "unsure",
	// or "" (not asked yet). Never defaulted to yes.
	HACloud  string `json:"ha_cloud,omitempty"`
	Language string `json:"language,omitempty"` // like "en" or "en-US"; empty: English
	Profile  string `json:"profile,omitempty"`  // the engine profile the person chose; empty: HEMB's recommendation
	// Voice is the voice the person picked from the starter list (catalog voice/profiles.json "voices"), like
	// en_US-lessac-medium; empty: the engine's default. It is used only while the profile's voice engine offers it.
	Voice string `json:"voice,omitempty"`
	// Adopted: the person's own Assist pipeline, which HEMB keeps instead of making "HEMB voice" (hemb voice adopt).
	Adopted *AdoptedPipeline `json:"adopted,omitempty"`
}

var (
	VoiceWants   = []string{"no", "local", "cloud-ok"}
	VoiceDevices = []string{"voice-speaker", "echo", "linux-box", "phones"}
	VoiceEchos   = []string{"dot2", "dot3", "echo2", "show", "spot", "newer"}
	VoiceLinks   = []string{"alexa", "google", "siri"}
	VoiceHACloud = []string{"yes", "no", "unsure"}

	langCode = regexp.MustCompile(`^[a-z]{2,3}([-_][A-Za-z]{2,4})?$`)
	voiceID  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,80}$`)
)

// Lang is the language code to pick engines by: the answer, or "en".
func (v *Voice) Lang() string {
	if v == nil || v.Language == "" {
		return "en"
	}
	return v.Language
}

// BaseLang is the language without its region, lower case: "en-US" and "en_us" are "en".
func (v *Voice) BaseLang() string {
	l := strings.ToLower(v.Lang())
	if i := strings.IndexAny(l, "-_"); i > 0 {
		l = l[:i]
	}
	return l
}

// Active: the person wants a voice assistant.
func (v *Voice) Active() bool { return v != nil && (v.Want == "local" || v.Want == "cloud-ok") }

// HasCloud is true only when the person said they have Home Assistant Cloud.
func (v *Voice) HasCloud() bool { return v != nil && v.HACloud == "yes" }

func (v *Voice) validate() []string {
	if v == nil {
		return nil
	}
	var errs []string
	oneOf := func(field, val string, allowed []string) {
		for _, a := range allowed {
			if val == a {
				return
			}
		}
		errs = append(errs, "voice."+field+" must be one of "+strings.Join(allowed, ", ")+" (got "+val+")")
	}
	oneOf("want", v.Want, VoiceWants)
	for _, d := range v.Devices {
		oneOf("devices", d, VoiceDevices)
	}
	if v.Echo != "" {
		oneOf("echo", v.Echo, VoiceEchos)
	}
	for _, l := range v.Link {
		oneOf("link", l, VoiceLinks)
	}
	if v.HACloud != "" {
		oneOf("ha_cloud", v.HACloud, VoiceHACloud)
	}
	if v.Language != "" && !langCode.MatchString(v.Language) {
		errs = append(errs, "voice.language must be a language code like en or en-US (got "+v.Language+")")
	}
	if v.Voice != "" && !voiceID.MatchString(v.Voice) {
		errs = append(errs, "voice.voice must be a voice name like en_US-lessac-medium (got "+v.Voice+")")
	}
	if a := v.Adopted; a != nil && (a.Name == "" || a.Agent == "") {
		errs = append(errs, "voice.adopted needs the pipeline's name and its agent (run hemb voice adopt again)")
	}
	return errs
}

// AdoptedPipeline is the Assist pipeline that was already running when HEMB took the voice assistant over
// (hemb voice adopt, docs/voice-adopt.md). HEMB keeps that pipeline instead of making its own: it updates the
// speech engines when the ones HEMB links change, and keeps the conversation agent the person chose. The
// agent's own settings and API key stay in Home Assistant; HEMB never reads them.
type AdoptedPipeline struct {
	Name          string `json:"name"`                     // the pipeline's name in Home Assistant
	Agent         string `json:"agent"`                    // its conversation engine: conversation.claude, conversation.home_assistant
	AgentPlatform string `json:"agent_platform,omitempty"` // the integration behind the agent: anthropic, openai_conversation, ollama
	Preferred     bool   `json:"preferred,omitempty"`      // it was Home Assistant's preferred pipeline, so HEMB keeps it preferred
	At            string `json:"at,omitempty"`             // when it was adopted (YYYY-MM-DD)
}

// LocalAgents are conversation integrations that answer on the home network; any other agent is a cloud one.
var LocalAgents = []string{"", "homeassistant", "conversation", "ollama", "wyoming"}

// CloudAgent: the adopted agent sends questions to a cloud service.
func (a *AdoptedPipeline) CloudAgent() bool {
	if a == nil {
		return false
	}
	for _, l := range LocalAgents {
		if a.AgentPlatform == l {
			return false
		}
	}
	return true
}
