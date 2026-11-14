package ha

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDiscovery(t *testing.T) {
	msgs := Discovery("homeassistant", Device{ID: "d830", Name: "HEMB d830", Model: "family-hub", SW: "v0.1.0"}, true)
	if len(msgs) != len(Entities(true)) {
		t.Fatalf("%d messages for %d entities", len(msgs), len(Entities(true)))
	}
	ids := map[string]bool{}
	for topic, payload := range msgs {
		if !strings.HasPrefix(topic, "homeassistant/") || !strings.HasSuffix(topic, "/config") {
			t.Errorf("bad topic %s", topic)
		}
		var p map[string]any
		if err := json.Unmarshal(payload, &p); err != nil {
			t.Fatalf("%s: %v", topic, err)
		}
		uid := p["unique_id"].(string)
		if ids[uid] {
			t.Errorf("duplicate unique_id %s", uid)
		}
		ids[uid] = true
		if p["availability_topic"] != "hemb/d830/availability" {
			t.Errorf("%s: availability %v", topic, p["availability_topic"])
		}
		_, hasState := p["state_topic"]
		_, hasCmd := p["command_topic"]
		if !hasState && !hasCmd {
			t.Errorf("%s has neither state nor command topic", topic)
		}
	}
	// every sensor's value_template field exists in State's JSON
	var st map[string]any
	b, _ := json.Marshal(State{Battery: new(int)})
	_ = json.Unmarshal(b, &st)
	for _, e := range Entities(true) {
		if e.Component == "button" {
			continue
		}
		if _, ok := st[e.Key]; !ok {
			t.Errorf("entity %s reads a field State doesn't have", e.Key)
		}
	}
}

func TestNoBatteryEntitiesOnDesktops(t *testing.T) {
	for _, e := range Entities(false) {
		if e.Key == "battery" || e.Key == "on_battery" {
			t.Errorf("%s offered without a battery", e.Key)
		}
	}
}

func TestEntityIDs(t *testing.T) {
	// the HA package's voice commands rely on these exact ids
	want := map[string]bool{"sensor.hemb_d830_status": false, "sensor.hemb_d830_backup_last_ok": false,
		"sensor.hemb_d830_drives_summary": false, "button.hemb_d830_backup_now": false,
		"button.hemb_d830_restore_test_now": false, "switch.hemb_d830_backup_paused": false}
	for _, payload := range Discovery("homeassistant", Device{ID: "d830"}, false) {
		var p map[string]any
		_ = json.Unmarshal(payload, &p)
		if id, ok := p["default_entity_id"].(string); ok {
			if _, tracked := want[id]; tracked {
				want[id] = true
			}
		}
	}
	for id, found := range want {
		if !found {
			t.Errorf("no entity %s", id)
		}
	}
}
