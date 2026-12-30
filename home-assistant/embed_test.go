package haassets

import (
	"regexp"
	"testing"

	"go.yaml.in/yaml/v3"
)

// Every package is valid YAML with unique automation ids, and the scripts its automations call are in it or in
// another package: Home Assistant only finds out about a missing script when someone says the phrase.
func TestPackages(t *testing.T) {
	type pkg struct {
		Script     map[string]any `yaml:"script"`
		Automation []struct {
			ID string `yaml:"id"`
		} `yaml:"automation"`
	}
	scripts, ids := map[string]bool{}, map[string]string{}
	for name, b := range Packages() {
		var p pkg
		if err := yaml.Unmarshal(b, &p); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for s := range p.Script {
			scripts[s] = true
		}
		for _, a := range p.Automation {
			if other, dup := ids[a.ID]; a.ID != "" && dup {
				t.Errorf("automation id %s is in %s and %s", a.ID, other, name)
			}
			ids[a.ID] = name
		}
	}
	call := regexp.MustCompile(`(?m)^\s*(?:- )?action: script\.(\w+)`)
	builtin := map[string]bool{"turn_on": true, "turn_off": true, "toggle": true, "reload": true}
	for name, b := range Packages() {
		for _, m := range call.FindAllSubmatch(b, -1) {
			if s := string(m[1]); !scripts[s] && !builtin[s] {
				t.Errorf("%s calls script.%s, which no package has", name, s)
			}
		}
	}
	if !scripts["hemb_play_on_screen"] {
		t.Error("hemb_media lost its play script")
	}
}
