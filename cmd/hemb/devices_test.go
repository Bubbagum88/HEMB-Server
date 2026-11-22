package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
)

func discovered(id, domain, name string) map[string]any {
	return map[string]any{"flow_id": id, "handler": domain, "step_id": "confirm",
		"context": map[string]any{"source": "zeroconf", "title_placeholders": map[string]any{"name": name}}}
}

func TestDevicesListAndAdd(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	fake := hatest.Start(t, &hatest.HA{
		Flows: []map[string]any{
			discovered("f1", "cast", "Kitchen speaker"),
			discovered("f2", "hue", "Hue bridge"),
			discovered("f3", "webostv", "Den TV"),
		},
		Entries: []map[string]any{},
	})
	c := ha.New(fake.URL, hatest.Token)

	var out bytes.Buffer
	if err := devicesList(&out, config.Default(), cat, c, nil); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if !strings.Contains(s, "Kitchen speaker") || !strings.Contains(s, "hemb devices add 1") || !strings.Contains(s, "hemb devices add 2") ||
		strings.Contains(s, "Hue") || !strings.Contains(s, "pairing: Turn the TV on") {
		t.Fatalf("list:\n%s", s)
	}

	// --listen with no network listed refuses rather than picking one.
	if err := devicesList(&out, config.Default(), cat, c, []string{"--listen"}); err == nil || !strings.Contains(err.Error(), "never picks one") {
		t.Fatalf("--listen without networks: %v", err)
	}

	// add all: only the devices that need nobody at them (the Cast speaker, not the LG TV).
	out.Reset()
	if err := devicesAct(&out, "add", "all", cat, c); err != nil {
		t.Fatal(err)
	}
	fake.Mu.Lock()
	n, left := len(fake.Entries), len(fake.Flows)
	fake.Mu.Unlock()
	if n != 1 || left != 2 {
		t.Fatalf("entries %d, cards left %d\n%s", n, left, out.String())
	}

	out.Reset()
	if err := devicesAct(&out, "ignore", "1", cat, c); err != nil {
		t.Fatal(err)
	}
	fake.Mu.Lock()
	ignored := fake.Ignored
	fake.Mu.Unlock()
	if len(ignored) != 1 || ignored[0] != "f3" {
		t.Fatalf("ignored %v", ignored)
	}
}
