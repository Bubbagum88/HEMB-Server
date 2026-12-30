package ha_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
)

// Adding a found speaker shares its new player with Assist and leaves the ones that were there alone.
func TestAddPlayerShares(t *testing.T) {
	fake := hatest.Start(t, &hatest.HA{
		Flows:    []map[string]any{card("f1", "dlna_dmr", "Living Room TV", "ssdp"), card("f2", "webostv", "Bedroom TV", "ssdp")},
		Entities: []map[string]any{{"entity_id": "media_player.garage", "platform": "dlna_dmr", "disabled_by": nil}},
		Pairing:  map[string]string{"f2": "cannot_connect"},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := ha.New(fake.URL, hatest.Token)

	msg, err := c.AddPlayer(ctx, "f1", "dlna_dmr")
	if err != nil || !strings.Contains(msg, "shared with the voice assistant as media_player.living_room_tv") {
		t.Fatalf("add: %q %v", msg, err)
	}
	fake.Mu.Lock()
	if !fake.Exposed["media_player.living_room_tv"][ha.Assist] || fake.Exposed["media_player.garage"] != nil {
		t.Errorf("exposed %v", fake.Exposed)
	}
	fake.Mu.Unlock()

	// A TV nobody accepted: not added, nothing shared.
	if _, err := c.AddPlayer(ctx, "f2", "webostv"); err == nil {
		t.Error("a TV that wasn't accepted must not count as added")
	}
	fake.Mu.Lock()
	defer fake.Mu.Unlock()
	if len(fake.Exposed) != 1 {
		t.Errorf("exposed %v", fake.Exposed)
	}
}

// The device is added but never makes a player in time (it's off): said, not an error.
func TestAddPlayerLate(t *testing.T) {
	was := ha.NewPlayerWait
	ha.NewPlayerWait = 0
	defer func() { ha.NewPlayerWait = was }()
	fake := hatest.Start(t, &hatest.HA{
		Flows: []map[string]any{card("f1", "cast", "Den", "zeroconf")},
		// the player the card would make is there already, so nothing new shows up
		Entities: []map[string]any{{"entity_id": "media_player.den", "platform": "cast", "disabled_by": nil}},
	})
	msg, err := ha.New(fake.URL, hatest.Token).AddPlayer(context.Background(), "f1", "cast")
	if err != nil || !strings.Contains(msg, "hasn't appeared yet") || fake.Changed() {
		t.Fatalf("%q %v exposed %v", msg, err, fake.Exposed)
	}
}
