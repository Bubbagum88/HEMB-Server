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
