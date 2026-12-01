package voice

import (
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

func machine(arch string, cores, ramMB int, flags ...string) sysinfo.Info {
	i := sysinfo.Info{Arch: arch, Cores: cores, RAMMB: ramMB, Flags: map[string]bool{}, Probed: true}
	for _, f := range flags {
		i.Flags[f] = true
	}
	return i
}

var modern = []string{"sse4_2", "popcnt", "ssse3", "cx16", "avx2"}

func load(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

func TestHardwareProfile(t *testing.T) {
	gpu := machine("amd64", 8, 32000, modern...)
	gpu.Graphics = sysinfo.Graphics{NVIDIA: true, NVIDIAToolkit: true}
	gpuNoToolkit := machine("amd64", 8, 32000, modern...)
	gpuNoToolkit.Graphics = sysinfo.Graphics{NVIDIA: true}
	for name, tc := range map[string]struct {
		sys  sysinfo.Info
		want string
	}{
		"not read":                {sysinfo.Info{}, "mini-pc"},
		"HA Green (arm64, 4 GB)":  {machine("arm64", 4, 4000), "small"},
		"Pi 5 8 GB":               {machine("arm64", 4, 8000), "mini-pc"},
		"Pi 2 (arm, 1 GB)":        {machine("arm", 4, 1000), "small"},
		"N5050 laptop, 8 GB":      {machine("amd64", 2, 8000, "sse4_2", "popcnt", "ssse3", "cx16"), "old-x86"},
		"Core 2 Duo, 4 GB":        {machine("amd64", 2, 4000, "ssse3", "cx16"), "old-x86"},
		"N100, 16 GB":             {machine("amd64", 4, 16000, modern...), "mini-pc"},
		"N100, 4 GB":              {machine("amd64", 4, 4000, modern...), "small"},
		"desktop, 8 cores, 32 GB": {machine("amd64", 8, 32000, modern...), "desktop"},
		"NVIDIA with toolkit":     {gpu, "gpu"},
		"NVIDIA without toolkit":  {gpuNoToolkit, "desktop"},
	} {
		got, why := HardwareProfile(tc.sys)
		if got != tc.want || len(why) == 0 {
			t.Errorf("%s: got %s %v, want %s", name, got, why, tc.want)
		}
	}
}

func TestRecommendEngines(t *testing.T) {
	cat := load(t)
	// Old x86 in English: Parakeet.
	r := Recommend(cat, machine("amd64", 2, 8000, "sse4_2", "popcnt", "ssse3", "cx16"), &config.Voice{Want: "local"})
	if r.Problem != "" || r.STT == nil || r.STT.Component != "echo-stt" || r.TTS.Component != "wyoming-piper" {
		t.Fatalf("old x86: %+v", r)
	}
	// Old x86 in German: Parakeet 110M is English only, so Whisper, and say so.
	r = Recommend(cat, machine("amd64", 2, 8000, "sse4_2", "popcnt", "ssse3", "cx16"), &config.Voice{Want: "local", Language: "de"})
	if r.STT == nil || r.STT.Component != "wyoming-whisper" || !strings.Contains(strings.Join(r.Notes, " "), "doesn't speak de") {
		t.Fatalf("old x86 German: %+v", r)
	}
	// Core 2 Duo without x86-64-v2, in German: neither engine runs, so it says to pick another profile.
	r = Recommend(cat, machine("amd64", 2, 4000, "ssse3", "cx16"), &config.Voice{Want: "local", Language: "de"})
	if r.Problem == "" || r.STT != nil {
		t.Fatalf("Core 2 Duo German should have no engine: %+v", r)
	}
	// Small: Speech-to-Phrase isn't installable yet, so Whisper tiny, with a note.
	r = Recommend(cat, machine("arm64", 4, 4000), &config.Voice{Want: "local"})
	if r.Profile.ID != "small" || r.STT.Vars["model"] != "tiny-int8" || !strings.Contains(strings.Join(r.Notes, " "), "Speech-to-Phrase") {
		t.Fatalf("small: %+v", r)
	}
	// Mini PC: Whisper base.
	r = Recommend(cat, machine("amd64", 4, 16000, modern...), nil)
	if r.STT.Vars["model"] != "base-int8" || r.CloudHelper {
		t.Fatalf("mini pc: %+v", r)
	}
}

// Home Assistant Cloud is never the default and only offered to people who said they have it.
func TestCloudOnlyWhenTheySaidSo(t *testing.T) {
	cat := load(t)
	sys := machine("amd64", 4, 16000, modern...)
	for _, v := range []*config.Voice{nil, {Want: "local", HACloud: "yes"}, {Want: "cloud-ok"}, {Want: "cloud-ok", HACloud: "unsure"}, {Want: "cloud-ok", HACloud: "no"}} {
		r := Recommend(cat, sys, v)
		if contains(r.Offered, "cloud") || r.Profile.Cloud {
			t.Errorf("%+v: cloud offered or picked", v)
		}
	}
	// Even when they have it, HEMB still recommends local; cloud is a choice they make.
	r := Recommend(cat, sys, &config.Voice{Want: "cloud-ok", HACloud: "yes"})
	if !contains(r.Offered, "cloud") || r.Profile.Cloud || r.Suggested == "cloud" {
		t.Fatalf("has cloud: %+v", r)
	}
	r = Recommend(cat, sys, &config.Voice{Want: "cloud-ok", HACloud: "yes", Profile: "cloud"})
	if !r.Profile.Cloud || !r.Chosen || r.STT != nil || r.Problem != "" {
		t.Fatalf("chose cloud: %+v", r)
	}
	// Choosing cloud without having it falls back to the recommendation.
	r = Recommend(cat, sys, &config.Voice{Want: "cloud-ok", HACloud: "no", Profile: "cloud"})
	if r.Profile.Cloud || r.Chosen || len(r.Notes) == 0 {
		t.Fatalf("chose cloud without it: %+v", r)
	}
}

func TestCloudHelper(t *testing.T) {
	cat := load(t)
	sys := machine("arm64", 4, 4000)
	if Recommend(cat, sys, &config.Voice{Want: "local"}).CloudHelper {
		t.Error("fully local must not get a cloud helper")
	}
	if !Recommend(cat, sys, &config.Voice{Want: "cloud-ok"}).CloudHelper {
		t.Error("small profile with cloud ok should offer the cloud helper")
	}
}

func TestRecommendVoice(t *testing.T) {
	cat := load(t)
	sys := machine("amd64", 2, 8000, "sse4_2", "popcnt", "ssse3", "cx16")
	def, _ := cat.Voice.Profile("old-x86")
	defVars := def.TTS[0].Vars["voice"]
	// No pick: the engine's default voice, and the English starter voices to choose from.
	r := Recommend(cat, sys, &config.Voice{Want: "local", Language: "en-US"})
	if r.Voice != "en_US-hfc_female-medium" || len(r.Voices) < 4 || r.Voices[0].Lang != "en_US" {
		t.Fatalf("no pick: voice %q, voices %+v", r.Voice, r.Voices)
	}
	// A listed pick is used, and the catalog's own vars stay as they were.
	r = Recommend(cat, sys, &config.Voice{Want: "local", Language: "en-GB", Voice: "en_GB-alan-medium"})
	if r.Voice != "en_GB-alan-medium" || r.TTS.Vars["voice"] != "en_GB-alan-medium" || r.Voices[0].Lang != "en_GB" {
		t.Fatalf("pick: %+v", r)
	}
	if p, _ := cat.Voice.Profile("old-x86"); p.TTS[0].Vars["voice"] != defVars {
		t.Fatal("picking a voice changed the catalog's profile")
	}
	// A pick for another language (the language was changed after picking) falls back to that language's
	// first voice, and says so; the English default isn't used for German.
	r = Recommend(cat, sys, &config.Voice{Want: "local", Language: "de", Voice: "en_GB-alan-medium"})
	if r.Voice != "de_DE-thorsten-medium" || r.TTS.Vars["voice"] != r.Voice || !strings.Contains(strings.Join(r.Notes, " "), "isn't offered") {
		t.Fatalf("pick in another language: %+v", r)
	}
	for _, v := range r.Voices {
		if !strings.HasPrefix(v.ID, "de_") {
			t.Errorf("German list has %s", v.ID)
		}
	}
	// A language with no starter voices keeps the engine's default and offers no picker.
	r = Recommend(cat, sys, &config.Voice{Want: "local", Language: "pl"})
	if len(r.Voices) != 0 || r.Voice != defVars {
		t.Fatalf("Polish: %+v", r)
	}
	// The cloud profile has no voice engine, so no picker.
	r = Recommend(cat, machine("amd64", 4, 16000, modern...), &config.Voice{Want: "cloud-ok", HACloud: "yes", Profile: "cloud", Voice: "en_US-amy-medium"})
	if len(r.Voices) != 0 || r.Voice != "" {
		t.Fatalf("cloud: %+v", r)
	}
}
