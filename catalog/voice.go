package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

// VoiceProfiles are the voice engine profiles (voice/profiles.json, docs/voice-setup.md section 3): which
// speech-to-text, voice and agent suit each kind of hardware. internal/voice picks one for a machine.
type VoiceProfiles struct {
	Notes    string         `json:"notes,omitempty"`
	Profiles []VoiceProfile `json:"profiles"`
	Voices   []VoiceList    `json:"voices,omitempty"` // starter voices the wizard offers, per voice engine
}

// VoiceList is a short, hand-picked set of voices for one voice engine's component, for the wizard's voice
// picker. It is a starting point, not the engine's full list: the component's own voice option still takes
// any voice the engine has.
type VoiceList struct {
	Component string `json:"component"`
	// Sample is the address of a short recording of each voice, made by the engine's own project. {lang}
	// (en_US), {family} (en), {name} (lessac) and {quality} (medium) are filled in from a Piper-style voice
	// id: language_REGION-name-quality.
	Sample string         `json:"sample,omitempty"`
	Note   string         `json:"note,omitempty"`
	List   []StarterVoice `json:"list"`
}

// StarterVoice is one voice in a VoiceList. Lang and Sample are filled in from the id when the catalog loads.
type StarterVoice struct {
	ID     string `json:"id"`    // the value of the component's voice option
	Name   string `json:"name"`  // shown to people
	About  string `json:"about"` // language, accent, man or woman, in plain words
	Lang   string `json:"lang,omitempty"`
	Sample string `json:"sample,omitempty"`
}

// piperVoice splits a Piper-style voice id (en_US-lessac-medium) into its language, name and quality.
func piperVoice(id string) (lang, name, quality string, ok bool) {
	parts := strings.Split(id, "-")
	if len(parts) != 3 || !strings.Contains(parts[0], "_") || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

// VoicesFor are the starter voices of a component that speak lang ("en", "en-US" or "en_US"). Voices from the
// person's own region come first; the rest keep the catalog's order.
func (v VoiceProfiles) VoicesFor(component, lang string) []StarterVoice {
	base, region, _ := strings.Cut(strings.ReplaceAll(strings.ToLower(lang), "-", "_"), "_")
	var same, other []StarterVoice
	for _, l := range v.Voices {
		if l.Component != component {
			continue
		}
		for _, sv := range l.List {
			vb, vr, _ := strings.Cut(strings.ToLower(sv.Lang), "_")
			switch {
			case vb != base:
			case region != "" && vr == region:
				same = append(same, sv)
			default:
				other = append(other, sv)
			}
		}
	}
	return append(same, other...)
}

// StarterVoice finds a component's starter voice by id.
func (v VoiceProfiles) StarterVoice(component, id string) (StarterVoice, bool) {
	for _, l := range v.Voices {
		if l.Component != component {
			continue
		}
		for _, sv := range l.List {
			if sv.ID == id {
				return sv, true
			}
		}
	}
	return StarterVoice{}, false
}

// VoiceProfile is one row of the engines-by-hardware table.
type VoiceProfile struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Hardware string        `json:"hardware"` // what machine it's for, in plain words
	Expect   string        `json:"expect"`   // what the person can expect from it
	Cloud    bool          `json:"cloud,omitempty"`
	STT      []VoiceEngine `json:"stt"` // tried in order
	TTS      []VoiceEngine `json:"tts"` // tried in order
	Agent    string        `json:"agent"`
	// FallbackAgent: offer a second "full" pipeline with a cloud agent for open questions, because the local
	// engines here only handle home commands quickly.
	FallbackAgent bool `json:"fallback_agent"`
}

// VoiceEngine is one engine choice: the component that runs it and the options it is installed with.
type VoiceEngine struct {
	Engine        string            `json:"engine"` // name shown to people
	Component     string            `json:"component"`
	Vars          map[string]string `json:"vars,omitempty"`    // component options to install it with
	Planned       bool              `json:"planned,omitempty"` // the component isn't in the catalog yet: skipped
	Languages     []string          `json:"languages"`         // language codes like "en"; "*" = all
	LanguagesNote string            `json:"languages_note,omitempty"`
}

// Speaks reports whether the engine handles a language ("en", or "en-US": the part before the dash counts).
func (e VoiceEngine) Speaks(lang string) bool {
	lang, _, _ = strings.Cut(strings.ToLower(lang), "-")
	lang, _, _ = strings.Cut(lang, "_")
	for _, l := range e.Languages {
		if l == "*" || l == lang {
			return true
		}
	}
	return false
}

// Profile finds a voice profile by id.
func (v VoiceProfiles) Profile(id string) (VoiceProfile, bool) {
	for _, p := range v.Profiles {
		if p.ID == id {
			return p, true
		}
	}
	return VoiceProfile{}, false
}

func loadVoice(fsys fs.FS) (VoiceProfiles, error) {
	var v VoiceProfiles
	b, err := fs.ReadFile(fsys, "voice/profiles.json")
	if errors.Is(err, fs.ErrNotExist) { // test catalogs leave it out
		return v, nil
	}
	if err != nil {
		return v, err
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return v, fmt.Errorf("voice/profiles.json: %w", err)
	}
	for i := range v.Voices {
		l := &v.Voices[i]
		for j := range l.List {
			sv := &l.List[j]
			lang, name, quality, ok := piperVoice(sv.ID)
			if !ok {
				continue // validateVoice reports it
			}
			family, _, _ := strings.Cut(lang, "_")
			sv.Lang = lang
			if l.Sample != "" {
				sv.Sample = strings.NewReplacer("{family}", family, "{lang}", lang, "{name}", name, "{quality}", quality).Replace(l.Sample)
			}
		}
	}
	return v, nil
}

// validateVoice checks the profiles against the components: every engine that isn't planned names an
// installable component whose options it sets, and a planned one names a component that doesn't exist yet
// (so the mark is removed when it arrives).
func (cat *Catalog) validateVoice() []error {
	var errs []error
	seen := map[string]bool{}
	for _, p := range cat.Voice.Profiles {
		if p.ID == "" || p.Name == "" || p.Hardware == "" || p.Expect == "" || p.Agent == "" {
			errs = append(errs, fmt.Errorf("voice profile %q: id, name, hardware, expect and agent are required", p.ID))
		}
		if seen[p.ID] {
			errs = append(errs, fmt.Errorf("voice profile %q listed twice", p.ID))
		}
		seen[p.ID] = true
		if !p.Cloud && (len(p.STT) == 0 || len(p.TTS) == 0) {
			errs = append(errs, fmt.Errorf("voice profile %s: a local profile needs speech-to-text and voice engines", p.ID))
		}
		for _, list := range [][]VoiceEngine{p.STT, p.TTS} {
			for _, e := range list {
				errs = append(errs, cat.validateVoiceEngine(p.ID, e)...)
			}
		}
	}
	return append(errs, cat.validateVoiceLists()...)
}

// validateVoiceLists checks the starter voices: each list names a component with a voice option, ids are
// Piper-style and listed once, and every voice has a name and a description.
func (cat *Catalog) validateVoiceLists() []error {
	var errs []error
	for _, l := range cat.Voice.Voices {
		c, ok := cat.Get(l.Component)
		hasVoice := false
		for _, o := range c.Options {
			hasVoice = hasVoice || o.Name == "voice"
		}
		if !ok || !hasVoice {
			errs = append(errs, fmt.Errorf("voice list for %s: no installable component with a voice option", l.Component))
		}
		if l.Sample != "" && !strings.HasPrefix(l.Sample, "https://") {
			errs = append(errs, fmt.Errorf("voice list for %s: the sample address must be https", l.Component))
		}
		seen := map[string]bool{}
		for _, sv := range l.List {
			if _, _, _, ok := piperVoice(sv.ID); !ok {
				errs = append(errs, fmt.Errorf("voice list for %s: %q isn't a voice id like en_US-lessac-medium", l.Component, sv.ID))
			}
			if sv.Name == "" || sv.About == "" {
				errs = append(errs, fmt.Errorf("voice list for %s: %s needs a name and an about", l.Component, sv.ID))
			}
			if seen[sv.ID] {
				errs = append(errs, fmt.Errorf("voice list for %s: %s listed twice", l.Component, sv.ID))
			}
			seen[sv.ID] = true
		}
	}
	return errs
}

func (cat *Catalog) validateVoiceEngine(profile string, e VoiceEngine) []error {
	where := fmt.Sprintf("voice profile %s, engine %q", profile, e.Engine)
	if len(e.Languages) == 0 {
		return []error{fmt.Errorf("%s: list its languages (\"*\" for all)", where)}
	}
	c, ok := cat.Get(e.Component)
	if e.Planned {
		if ok {
			return []error{fmt.Errorf("%s: component %s exists now: remove \"planned\"", where, e.Component)}
		}
		return nil
	}
	if !ok {
		return []error{fmt.Errorf("%s: no component %s (mark it planned if it's still to come)", where, e.Component)}
	}
	if len(c.Install) == 0 {
		return []error{fmt.Errorf("%s: component %s can't be installed by HEMB", where, e.Component)}
	}
	var errs []error
	for name, val := range e.Vars {
		var opt *Option
		for i := range c.Options {
			if c.Options[i].Name == name {
				opt = &c.Options[i]
			}
		}
		switch {
		case opt == nil:
			errs = append(errs, fmt.Errorf("%s: %s has no option %s", where, e.Component, name))
		case len(opt.Choices) > 0 && !contains(opt.Choices, val):
			errs = append(errs, fmt.Errorf("%s: %s option %s can't be %q (choices: %s)", where, e.Component, name, val, strings.Join(opt.Choices, ", ")))
		}
	}
	return errs
}
