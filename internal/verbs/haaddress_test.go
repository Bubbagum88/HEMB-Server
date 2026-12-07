package verbs

import (
	"context"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
)

// After Home Assistant moved, its own address still named the old machine and the Echo went silent: the link
// puts the address devices reach it at back, and leaves a right one alone.
func TestHAAddress(t *testing.T) {
	fake := hatest.Start(t, &hatest.HA{InternalURL: "http://192.168.1.222"})
	r := &Runner{HA: ha.New(fake.URL, hatest.Token)}
	s := catalog.Step{Verb: "ha-address", URL: "http://{provider.host}:{provider.port}"}
	vars := map[string]string{"provider.host": "192.168.1.240", "provider.port": "80", "ha_url": fake.URL}
	ctx := context.Background()

	o := r.Run(ctx, catalog.Component{ID: "echo-dot"}, s, vars)
	if o.Status != Done || !strings.Contains(o.Detail, "was http://192.168.1.222") {
		t.Fatalf("first run: %+v", o)
	}
	if fake.InternalURL != "http://192.168.1.240:80" {
		t.Fatalf("internal URL is %q", fake.InternalURL)
	}

	fake.Mu.Lock()
	fake.InternalURL, fake.Calls = "http://192.168.1.240/", nil // HA's own spelling of the same place
	fake.Mu.Unlock()
	if o := r.Run(ctx, catalog.Component{ID: "echo-dot"}, s, vars); o.Status != Done || !strings.Contains(o.Detail, "already") {
		t.Fatalf("second run: %+v", o)
	}
	if fake.Changed() {
		t.Error("a right address was rewritten")
	}

	r.HA = ha.New(fake.URL, "")
	if o := r.Run(ctx, catalog.Component{ID: "echo-dot"}, s, vars); o.Status != Manual || !strings.Contains(o.Text, "192.168.1.240") {
		t.Fatalf("without a token: %+v", o)
	}
}
