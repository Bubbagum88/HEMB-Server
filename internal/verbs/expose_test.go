package verbs

import (
	"context"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
)

func TestHAExpose(t *testing.T) {
	f := hatest.Start(t, &hatest.HA{Entities: []map[string]any{
		{"entity_id": "media_player.kitchen", "platform": "music_assistant", "config_entry_id": "e1", "disabled_by": ""},
		{"entity_id": "media_player.den", "platform": "music_assistant", "config_entry_id": "e1", "disabled_by": ""},
		{"entity_id": "media_player.off", "platform": "music_assistant", "config_entry_id": "e1", "disabled_by": "user"},
		{"entity_id": "sensor.ma_version", "platform": "music_assistant", "config_entry_id": "e1", "disabled_by": ""},
		{"entity_id": "media_player.tv", "platform": "cast", "config_entry_id": "e2", "disabled_by": ""},
	}, Exposed: map[string]map[string]bool{"media_player.den": {"conversation": true}}})
	r := New(ha.New(f.URL, hatest.Token), t.TempDir(), false)
	s := catalog.Step{Verb: "ha-expose", Domain: "music_assistant", Expose: []string{"media_player"}}
	vars := map[string]string{"ha_url": f.URL}
	ctx := context.Background()

	o := r.Run(ctx, catalog.Component{ID: "home-assistant"}, s, vars)
	if o.Status != Done || o.Detail != "shared with Assist: media_player.kitchen" {
		t.Fatalf("first run: %+v", o)
	}
	f.Mu.Lock()
	if !f.Exposed["media_player.kitchen"]["conversation"] || f.Exposed["media_player.tv"] != nil || f.Exposed["media_player.off"] != nil {
		t.Errorf("exposed: %v", f.Exposed)
	}
	f.Calls = nil
	f.Mu.Unlock()

	o = r.Run(ctx, catalog.Component{ID: "home-assistant"}, s, vars)
	if o.Status != Done || !strings.HasPrefix(o.Detail, "already shared") || f.Changed() {
		t.Fatalf("second run should change nothing: %+v", o)
	}

	// nothing made yet: a needs-you step, not a failure
	o = r.Run(ctx, catalog.Component{ID: "home-assistant"}, catalog.Step{Verb: "ha-expose", Domain: "mealie", Expose: []string{"todo"}}, vars)
	if o.Status != Manual {
		t.Fatalf("no entities: %+v", o)
	}

	// no token: instructions with the Expose page
	o = New(ha.New(f.URL, ""), t.TempDir(), false).Run(ctx, catalog.Component{ID: "home-assistant"}, s, vars)
	if o.Status != Manual || !strings.HasSuffix(o.URL, "/config/voice-assistants/expose") {
		t.Fatalf("no token: %+v", o)
	}
}

// The Echo's Identify, Bluetooth pairing and assistant choice are kept away from the agent; its light ring and
// player are shared.
func TestHAExposeHides(t *testing.T) {
	f := hatest.Start(t, &hatest.HA{Entities: []map[string]any{
		{"entity_id": "light.echo_dot_3_ab_light_ring", "platform": "esphome", "config_entry_id": "e1", "disabled_by": ""},
		{"entity_id": "button.echo_dot_3_ab_identify", "platform": "esphome", "config_entry_id": "e1", "disabled_by": ""},
		{"entity_id": "switch.echo_dot_3_ab_bluetooth_pairing", "platform": "esphome", "config_entry_id": "e1", "disabled_by": ""},
		{"entity_id": "select.echo_dot_3_ab_assistant", "platform": "esphome", "config_entry_id": "e1", "disabled_by": ""},
		{"entity_id": "button.tv_identify", "platform": "cast", "config_entry_id": "e2", "disabled_by": ""},
	}, Exposed: map[string]map[string]bool{
		"button.echo_dot_3_ab_identify":  {"conversation": true},
		"select.echo_dot_3_ab_assistant": {"conversation": true},
		"button.tv_identify":             {"conversation": true},
	}})
	r := New(ha.New(f.URL, hatest.Token), t.TempDir(), false)
	s := catalog.Step{Verb: "ha-expose", Domain: "esphome", Expose: []string{"light"},
		Hide: []string{"button.*_identify", "switch.*_bluetooth_pairing", "select.*_assistant"}}
	o := r.Run(context.Background(), catalog.Component{ID: "echo-dot"}, s, map[string]string{"ha_url": f.URL})
	f.Mu.Lock()
	defer f.Mu.Unlock()
	if o.Status != Done || !strings.Contains(o.Detail, "kept from Assist") || f.Exposed["button.echo_dot_3_ab_identify"]["conversation"] ||
		f.Exposed["select.echo_dot_3_ab_assistant"]["conversation"] || !f.Exposed["button.tv_identify"]["conversation"] ||
		!f.Exposed["light.echo_dot_3_ab_light_ring"]["conversation"] {
		t.Fatalf("%+v exposed %v", o, f.Exposed)
	}
}

// Jellyfin makes a media player for every session: the TV's app (can be told what to play, also while it's
// closed) is shared; HEMB's and Home Assistant's own API sessions are kept away from the agent.
func TestHAExposeFeatures(t *testing.T) {
	f := hatest.Start(t, &hatest.HA{Entities: []map[string]any{
		{"entity_id": "media_player.living_room_tv", "platform": "jellyfin", "config_entry_id": "e1", "disabled_by": ""},
		{"entity_id": "media_player.hemb", "platform": "jellyfin", "config_entry_id": "e1", "disabled_by": ""},
		{"entity_id": "sensor.hemb_media_active_clients", "platform": "jellyfin", "config_entry_id": "e1", "disabled_by": ""},
	}, States: []map[string]any{
		{"entity_id": "media_player.living_room_tv", "state": "unavailable", "attributes": map[string]any{"supported_features": 4194304 | 512 | 1}},
		{"entity_id": "media_player.hemb", "state": "idle", "attributes": map[string]any{"supported_features": 0}},
		{"entity_id": "sensor.hemb_media_active_clients", "state": "0", "attributes": map[string]any{}},
	}, Exposed: map[string]map[string]bool{"media_player.hemb": {"conversation": true}}})
	r := New(ha.New(f.URL, hatest.Token), t.TempDir(), false)
	s := catalog.Step{Verb: "ha-expose", Domain: "jellyfin", Expose: []string{"media_player"}, Features: 512}
	vars := map[string]string{"ha_url": f.URL}
	ctx := context.Background()

	o := r.Run(ctx, catalog.Component{ID: "jellyfin"}, s, vars)
	f.Mu.Lock()
	if o.Status != Done || o.Detail != "shared with Assist: media_player.living_room_tv; kept from Assist: media_player.hemb" ||
		!f.Exposed["media_player.living_room_tv"]["conversation"] || f.Exposed["media_player.hemb"]["conversation"] ||
		f.Exposed["sensor.hemb_media_active_clients"] != nil {
		t.Fatalf("%+v exposed %v", o, f.Exposed)
	}
	f.Calls = nil
	f.Mu.Unlock()

	o = r.Run(ctx, catalog.Component{ID: "jellyfin"}, s, vars)
	if o.Status != Done || !strings.HasPrefix(o.Detail, "already shared") || f.Changed() {
		t.Fatalf("second run should change nothing: %+v", o)
	}

	// only API sessions so far: ask the person to open the app once
	f.Mu.Lock()
	f.Entities, f.States = f.Entities[1:], f.States[1:]
	f.Mu.Unlock()
	o = r.Run(ctx, catalog.Component{ID: "jellyfin"}, s, vars)
	if o.Status != Manual || !strings.Contains(o.Text, "open the jellyfin app") {
		t.Fatalf("no app yet: %+v", o)
	}
}
