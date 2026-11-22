package ha_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
)

func card(id, domain, name, source string) map[string]any {
	return map[string]any{"flow_id": id, "handler": domain, "step_id": "confirm",
		"context": map[string]any{"source": source, "unique_id": "u-" + id, "title_placeholders": map[string]any{"name": name}}}
}

func TestDiscoveredFlowsAndFinish(t *testing.T) {
	fake := hatest.Start(t, &hatest.HA{
		Flows: []map[string]any{
			card("f2", "dlna_dmr", "Living Room TV", "ssdp"),
			card("f1", "cast", "Kitchen speaker", "zeroconf"),
			card("f3", "webostv", "Bedroom TV", "ssdp"),
		},
		Pairing: map[string]string{"f3": "cannot_connect"},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := ha.New(fake.URL, hatest.Token)
	ws, err := c.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()

	list, err := ws.DiscoveredFlows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].Domain != "cast" || list[0].Name != "Kitchen speaker" || list[0].Source != "zeroconf" || list[0].Step != "confirm" {
		t.Fatalf("list = %+v", list)
	}

	msg, err := c.FinishDiscovered(ctx, "f1", "cast")
	if err != nil || !strings.Contains(msg, "Kitchen speaker") {
		t.Fatalf("finish cast: %q %v", msg, err)
	}
	ents, _ := c.Entries(ctx, "cast")
	if len(ents) != 1 || ents[0].Title != "Kitchen speaker" {
		t.Fatalf("entries = %+v", ents)
	}

	// A TV that wasn't accepted on screen: HEMB says so and leaves the card in HA for the person.
	_, err = c.FinishDiscovered(ctx, "f3", "webostv")
	var np ha.ErrNeedsPerson
	if !errors.As(err, &np) {
		t.Fatalf("webostv: want ErrNeedsPerson, got %v", err)
	}
	list, _ = ws.DiscoveredFlows(ctx)
	if len(list) != 2 {
		t.Fatalf("the TV's card must stay in HA: %+v", list)
	}

	if err := ws.IgnoreDiscovered(ctx, "f2", "Living Room TV"); err != nil {
		t.Fatal(err)
	}
	list, _ = ws.DiscoveredFlows(ctx)
	if len(list) != 1 || list[0].FlowID != "f3" {
		t.Fatalf("after ignore: %+v", list)
	}
}
