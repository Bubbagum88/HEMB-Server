package catalog

import (
	"strings"
	"testing"
)

func TestVoiceProfilesLoad(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"small", "old-x86", "mini-pc", "desktop", "gpu", "cloud"} {
		if _, ok := cat.Voice.Profile(id); !ok {
			t.Errorf("voice profile %s missing", id)
		}
	}
	if errs := cat.validateVoice(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestVoiceValidateCatchesMistakes(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	cat.Voice = VoiceProfiles{Profiles: []VoiceProfile{{
		ID: "x", Name: "X", Hardware: "h", Expect: "e", Agent: "a",
		STT: []VoiceEngine{
			{Engine: "bad model", Component: "wyoming-whisper", Vars: map[string]string{"model": "huge"}, Languages: []string{"*"}},
			{Engine: "missing", Component: "no-such-thing", Languages: []string{"*"}},
			{Engine: "planned but here", Component: "wyoming-piper", Planned: true, Languages: []string{"*"}},
		},
		TTS: []VoiceEngine{{Engine: "no languages", Component: "wyoming-piper"}},
	}}}
	got := ""
	for _, e := range cat.validateVoice() {
		got += e.Error() + "\n"
	}
	for _, want := range []string{"can't be \"huge\"", "no component no-such-thing", "remove \"planned\"", "list its languages"} {
		if !strings.Contains(got, want) {
			t.Errorf("want an error with %q, got:\n%s", want, got)
		}
	}
}

func TestVoiceEngineSpeaks(t *testing.T) {
	e := VoiceEngine{Languages: []string{"en", "fr"}}
	for lang, want := range map[string]bool{"en": true, "en-US": true, "fr_FR": true, "EN": true, "de": false} {
		if e.Speaks(lang) != want {
			t.Errorf("Speaks(%q) = %v", lang, !want)
		}
	}
	if !(VoiceEngine{Languages: []string{"*"}}).Speaks("sw") {
		t.Error("* should speak everything")
	}
}

func TestStarterVoices(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	def, ok := cat.Voice.StarterVoice("wyoming-piper", "en_US-hfc_female-medium")
	if !ok {
		t.Fatal("the default Piper voice must be in the starter list")
	}
	if want := "https://rhasspy.github.io/piper-samples/samples/en/en_US/hfc_female/medium/speaker_0.mp3"; def.Sample != want || def.Lang != "en_US" {
		t.Errorf("sample %q lang %q, want %q en_US", def.Sample, def.Lang, want)
	}
	gb := cat.Voice.VoicesFor("wyoming-piper", "en-GB")
	if len(gb) < 4 || gb[0].Lang != "en_GB" || gb[len(gb)-1].Lang != "en_US" {
		t.Errorf("en-GB: British voices first, then the other English ones; got %+v", gb)
	}
	for _, v := range cat.Voice.VoicesFor("wyoming-piper", "de") {
		if !strings.HasPrefix(v.ID, "de_") {
			t.Errorf("German list has %s", v.ID)
		}
	}
	if got := cat.Voice.VoicesFor("wyoming-piper", "xx"); len(got) != 0 {
		t.Errorf("a language with no starter voices: want none, got %v", got)
	}
	if got := cat.Voice.VoicesFor("echo-stt", "en"); len(got) != 0 {
		t.Errorf("echo-stt has no starter list yet, got %v", got)
	}
}

func TestVoiceListsValidate(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	cat.Voice.Voices = []VoiceList{
		{Component: "wyoming-whisper", List: []StarterVoice{{ID: "en_US-a-medium", Name: "A", About: "x"}}},
		{Component: "wyoming-piper", Sample: "http://x", List: []StarterVoice{{ID: "lessac", Name: "L", About: "x"}, {ID: "en_US-b-medium"}, {ID: "en_US-b-medium", Name: "B", About: "x"}}},
	}
	got := ""
	for _, e := range cat.validateVoiceLists() {
		got += e.Error() + "\n"
	}
	for _, want := range []string{"wyoming-whisper: no installable component", "must be https", "\"lessac\" isn't a voice id", "needs a name", "listed twice"} {
		if !strings.Contains(got, want) {
			t.Errorf("want an error with %q, got:\n%s", want, got)
		}
	}
}
