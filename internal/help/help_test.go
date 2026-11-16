package help

import (
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

var box = sysinfo.Info{Arch: "amd64", RAMMB: 8192, Flags: map[string]bool{"sse4_2": true, "popcnt": true, "ssse3": true, "cx16": true}}

func plan(t *testing.T, haURL string, in ...config.Instance) (*engine.Plan, *catalog.Catalog) {
	t.Helper()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.ServerIP = "192.168.1.50"
	cfg.HA.URL = haURL
	cfg.Components = in
	return engine.Build(cfg, cat, box), cat
}

func topic(g Guide, id string) Topic {
	for _, t := range g.Topics {
		if t.ID == id {
			return t
		}
	}
	return Topic{}
}

// The voice question is answered by the programs in this home, with this home's addresses.
func TestVoiceAnswersFollowTheHome(t *testing.T) {
	p, cat := plan(t, "http://192.168.1.60:8123/",
		config.Instance{ID: "home-assistant", Host: "192.168.1.60"},
		config.Instance{ID: "echo-stt", Host: "192.168.1.222"},
		config.Instance{ID: "wyoming-piper", Install: true, Vars: map[string]string{"voice": "en_GB-alan-medium"}},
	)
	g := Build(p, cat)
	v := topic(g, "assistant-voice")
	apps := map[string]Answer{}
	for _, a := range v.Answers {
		apps[a.App] = a
	}
	for _, id := range []string{"home-assistant", "echo-stt", "wyoming-piper"} {
		if _, ok := apps[id]; !ok {
			t.Errorf("assistant-voice: no answer from %s (%v)", id, v.Answers)
		}
	}
	if got := apps["home-assistant"].URL; got != "http://192.168.1.60:8123/config/voice-assistants/assistants" {
		t.Errorf("HA link %q (trailing slash of ha_url should be dropped)", got)
	}
	if !strings.Contains(apps["echo-stt"].Where, "192.168.1.222") {
		t.Errorf("echo-stt answer should name its machine: %q", apps["echo-stt"].Where)
	}
	o := apps["wyoming-piper"].Option
	if o == nil || o.Value != "en_GB-alan-medium" || o.Default != "en_US-hfc_female-medium" || !o.Changeable {
		t.Errorf("piper voice option: %+v", o)
	}
	if len(v.InHome) < 2 || len(v.CouldAdd) != 0 {
		t.Errorf("in home %v, could add %v", v.InHome, v.CouldAdd)
	}
	if g.Topics[0].Answers == nil || len(g.Topics[0].Answers) == 0 {
		t.Error("topics with answers should come first")
	}
}

// With nothing in the home, every topic is still listed, with what could be added.
func TestEmptyHomeSuggestsApps(t *testing.T) {
	p, cat := plan(t, "")
	g := Build(p, cat)
	if len(g.Topics) != len(cat.Topics) {
		t.Fatalf("%d topics, want %d", len(g.Topics), len(cat.Topics))
	}
	stt := topic(g, "speech-accuracy")
	if len(stt.Answers) != 0 || !containsStr(stt.CouldAdd, "Whisper") {
		t.Errorf("speech-accuracy in an empty home: %+v", stt)
	}
	if g := Build(nil, cat); len(g.Topics) != len(cat.Topics) {
		t.Error("no plan should still list topics")
	}
}

// A link whose {var} can't be filled (no Home Assistant address) is dropped, not shown broken; and no help
// text anywhere is left with an unfilled {var}.
func TestNoBrokenPlaceholders(t *testing.T) {
	cat, _ := catalog.Load()
	var all []config.Instance
	for _, c := range cat.List {
		if len(c.Help) > 0 {
			all = append(all, config.Instance{ID: c.ID, Install: len(c.Install) > 0, Host: map[bool]string{true: "", false: "192.168.1.9"}[len(c.Install) > 0]})
		}
	}
	p, _ := plan(t, "http://ha.lan:8123", all...)
	for _, tp := range Build(p, cat).Topics {
		for _, a := range tp.Answers {
			for _, s := range append([]string{a.Where, a.URL}, a.Steps...) {
				if strings.Contains(s, "{") {
					t.Errorf("%s/%s: unfilled placeholder in %q", tp.ID, a.App, s)
				}
			}
		}
	}
	p, _ = plan(t, "", config.Instance{ID: "home-assistant", Host: "192.168.1.60"})
	for _, a := range topic(Build(p, cat), "assistant-voice").Answers {
		if a.URL != "" {
			t.Errorf("no HA address, but a link: %q", a.URL)
		}
	}
}

func TestSearch(t *testing.T) {
	p, cat := plan(t, "http://ha.lan:8123", config.Instance{ID: "home-assistant", Host: "192.168.1.60"})
	g := Build(p, cat)
	cases := map[string]string{
		"how do I change the voice":       "assistant-voice",
		"swap whisper for another engine": "speech-engines",
		"it keeps mishearing me":          "speech-accuracy",
		"hey jarvis":                      "wake-word",
		"video stutters, use the gpu":     "hardware-transcoding",
	}
	for q, want := range cases {
		got := Search(g, q)
		if len(got.Topics) == 0 || got.Topics[0].ID != want {
			ids := []string{}
			for _, t := range got.Topics {
				ids = append(ids, t.ID)
			}
			t.Errorf("%q: got %v, want %s first", q, ids, want)
		}
	}
	if len(Search(g, "").Topics) != len(g.Topics) || len(Search(g, "how do i").Topics) != len(g.Topics) {
		t.Error("an empty search should keep every topic")
	}
	if len(Search(g, "zzzz").Topics) != 0 {
		t.Error("nonsense should match nothing")
	}
}
