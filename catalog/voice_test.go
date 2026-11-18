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
