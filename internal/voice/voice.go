// Package voice picks the voice assistant's engines for a machine (docs/voice-setup.md section 3): a profile
// from the hardware, then the first speech-to-text and voice engines in it that this machine can run and that
// speak the person's language. The data is catalog/voice/profiles.json; this only chooses from it.
package voice

import (
	"fmt"
	"maps"
	"strings"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// Recommendation is what the wizard shows: the profile, why, the engines it uses, and what else the person
// may pick instead.
type Recommendation struct {
	Profile   catalog.VoiceProfile `json:"profile"`
	Suggested string               `json:"suggested"`     // the profile HEMB would pick from the hardware
	Chosen    bool                 `json:"chosen"`        // the person picked Profile themselves
	Why       []string             `json:"why"`           // why Suggested fits, in plain words
	STT       *catalog.VoiceEngine `json:"stt,omitempty"` // nil for the cloud profile
	TTS       *catalog.VoiceEngine `json:"tts,omitempty"` // nil for the cloud profile
	// Voices: the starter voices the TTS engine offers in the person's language, for the wizard's voice picker
	// (empty: no picker; the engine's default voice is used). Voice is the one that will be used.
	Voices      []catalog.StarterVoice `json:"voices,omitempty"`
	Voice       string                 `json:"voice,omitempty"`
	CloudHelper bool                   `json:"cloud_helper"`      // also set up a second pipeline with a cloud agent for open questions
	Offered     []string               `json:"offered"`           // profile ids the person may choose
	Notes       []string               `json:"notes,omitempty"`   // engines skipped and why, things to fix
	Problem     string                 `json:"problem,omitempty"` // no engine fits: the voice step can't go ahead as chosen
}

// HardwareProfile is the profile the machine's hardware suggests, with the reasons.
func HardwareProfile(sys sysinfo.Info) (string, []string) {
	id, why := hardwareProfile(sys)
	if sys.Graphics.NVIDIA && !sys.Graphics.NVIDIAToolkit {
		why = append(why, "It has an NVIDIA graphics card, but the NVIDIA Container Toolkit isn't installed, so the card can't be used for voice yet.")
	}
	return id, why
}

func hardwareProfile(sys sysinfo.Info) (string, []string) {
	gb := float64(sys.RAMMB) / 1024
	switch {
	case !sys.Probed:
		return "mini-pc", []string{"This machine's hardware wasn't read, so HEMB assumes a typical mini PC."}
	case sys.Graphics.NVIDIA && sys.Graphics.NVIDIAToolkit:
		return "gpu", []string{"It has an NVIDIA graphics card with the NVIDIA Container Toolkit installed (the card's own memory isn't checked yet; 8 GB or more is needed)."}
	case sys.Arch == "amd64" && !sys.Flags["avx2"]:
		return "old-x86", []string{"Its processor is an older one without AVX2, where Parakeet is much faster than Whisper."}
	case sys.RAMMB > 0 && sys.RAMMB < 6000:
		return "small", []string{fmt.Sprintf("It has %.0f GB of memory, so the light, fast engines fit best.", gb)}
	case sys.Arch == "arm":
		return "small", []string{"It has a 32-bit ARM processor, so the light, fast engines fit best."}
	case sys.Arch == "amd64" && sys.Cores >= 6 && sys.RAMMB >= 15000:
		return "desktop", []string{fmt.Sprintf("It has %d cores and %.0f GB of memory, enough for a more accurate Whisper model.", sys.Cores, gb)}
	}
	return "mini-pc", []string{fmt.Sprintf("It has %d cores and %.0f GB of memory, like a typical mini PC.", sys.Cores, gb)}
}

// Offered lists the profiles the person may pick. The Home Assistant Cloud profile is only offered when the
// person said cloud is fine and that they already have Home Assistant Cloud: it is never pushed.
func Offered(cat *catalog.Catalog, v *config.Voice) []string {
	var ids []string
	for _, p := range cat.Voice.Profiles {
		if p.Cloud && !(v.HasCloud() && v.Want == "cloud-ok") {
			continue
		}
		ids = append(ids, p.ID)
	}
	return ids
}

// Recommend picks the profile and engines for this machine and these answers.
func Recommend(cat *catalog.Catalog, sys sysinfo.Info, v *config.Voice) Recommendation {
	var r Recommendation
	r.Suggested, r.Why = HardwareProfile(sys)
	r.Offered = Offered(cat, v)
	id := r.Suggested
	if v != nil && v.Profile != "" {
		if contains(r.Offered, v.Profile) {
			id, r.Chosen = v.Profile, true
		} else {
			r.Notes = append(r.Notes, fmt.Sprintf("The profile %q you chose isn't available with these answers, so HEMB's recommendation is used.", v.Profile))
		}
	}
	p, ok := cat.Voice.Profile(id)
	if !ok {
		r.Problem = "The voice profile " + id + " isn't in this version of HEMB."
		return r
	}
	r.Profile = p
	if p.Cloud {
		return r
	}
	lang := v.Lang()
	var note string
	r.STT, note = pick(cat, sys, p.STT, lang, "speech-to-text")
	if note != "" {
		r.Notes = append(r.Notes, note)
	}
	r.TTS, note = pick(cat, sys, p.TTS, lang, "voice")
	if note != "" {
		r.Notes = append(r.Notes, note)
	}
	if r.TTS != nil {
		r.pickVoice(cat, v, lang)
	}
	if r.STT == nil || r.TTS == nil {
		r.Problem = fmt.Sprintf("No engine in the %s profile works on this machine for language %s: pick another profile.", p.Name, lang)
	}
	r.CloudHelper = p.FallbackAgent && v != nil && v.Want == "cloud-ok"
	return r
}

// pickVoice lists the voice engine's starter voices for the language and uses the person's pick when it is
// one of them. The engine's vars are copied before the voice is set: they belong to the catalog.
func (r *Recommendation) pickVoice(cat *catalog.Catalog, v *config.Voice, lang string) {
	r.Voices = cat.Voice.VoicesFor(r.TTS.Component, lang)
	r.Voice = r.TTS.Vars["voice"]
	use := func(id string) {
		vars := maps.Clone(r.TTS.Vars)
		if vars == nil {
			vars = map[string]string{}
		}
		vars["voice"] = id
		r.TTS.Vars, r.Voice = vars, id
	}
	if v != nil && v.Voice != "" && v.Voice != r.Voice {
		for _, sv := range r.Voices {
			if sv.ID == v.Voice {
				use(sv.ID)
				return
			}
		}
		r.Notes = append(r.Notes, fmt.Sprintf("The voice %s isn't offered by %s for language %s, so another is used.", v.Voice, r.TTS.Engine, lang))
	}
	// The engine's default voice speaks English: in another language, start with that language's first voice.
	if base, _, _ := strings.Cut(r.Voice, "_"); len(r.Voices) > 0 && base != v.BaseLang() {
		use(r.Voices[0].ID)
	}
}

// pick is the first engine that is installable now, runs on this machine and speaks lang. The note says what
// was passed over, when something better was.
func pick(cat *catalog.Catalog, sys sysinfo.Info, list []catalog.VoiceEngine, lang, what string) (*catalog.VoiceEngine, string) {
	var skipped []string
	for i := range list {
		e := list[i]
		switch c, ok := cat.Get(e.Component); {
		case e.Planned || !ok:
			skipped = append(skipped, e.Engine+" (HEMB can't install it yet)")
		case !e.Speaks(lang):
			skipped = append(skipped, e.Engine+" (doesn't speak "+lang+")")
		case !runs(c.Requires, sys):
			skipped = append(skipped, e.Engine+" (doesn't run on this machine)")
		default:
			if len(skipped) == 0 {
				return &e, ""
			}
			return &e, fmt.Sprintf("For %s, HEMB uses %s instead of %s.", what, e.Engine, join(skipped))
		}
	}
	return nil, fmt.Sprintf("No %s engine fits: %s.", what, join(skipped))
}

// runs: the component's processor needs are met (memory is weighed with the other apps, not here).
func runs(req catalog.Requires, sys sysinfo.Info) bool {
	if !sys.Probed {
		return true
	}
	if req.X86V2 && !sys.X86V2() {
		return false
	}
	return len(req.Arch) == 0 || contains(req.Arch, sys.Arch)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func join(list []string) string {
	out := ""
	for i, s := range list {
		switch {
		case i == 0:
		case i == len(list)-1:
			out += " or "
		default:
			out += ", "
		}
		out += s
	}
	return out
}
