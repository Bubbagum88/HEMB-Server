package ha_test

import (
	"context"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
)

// Which entry is for the program at an address: by its device's page, by a title that is the host when the
// integration gives its device no page (NZBGet), and never an entry that isn't working.
func TestEntryAt(t *testing.T) {
	h := hatest.Start(t, &hatest.HA{})
	h.Mu.Lock()
	h.Entries = []map[string]any{
		{"entry_id": "hd", "domain": "radarr", "title": "Radarr", "state": "loaded"},
		{"entry_id": "4k", "domain": "radarr", "title": "Radarr", "state": "loaded"},
		{"entry_id": "gone", "domain": "radarr", "title": "Radarr", "state": "setup_retry"},
		{"entry_id": "nzb", "domain": "nzbget", "title": "10.0.0.5", "state": "loaded"},
		{"entry_id": "tv", "domain": "sonarr", "title": "10.0.0.5", "state": "loaded"},
	}
	h.Devices = []map[string]any{
		{"config_entries": []string{"hd"}, "configuration_url": "http://10.0.0.5:7878"},
		{"config_entries": []string{"4k"}, "configuration_url": "https://movies.lan/radarr"},
		{"config_entries": []string{"gone"}, "configuration_url": "http://10.0.0.6:7878"},
		{"config_entries": []string{"nzb"}, "configuration_url": nil},
		{"config_entries": []string{"tv"}, "configuration_url": "http://10.0.0.5:8990"},
	}
	h.Mu.Unlock()
	c := ha.New(h.URL, hatest.Token)
	for _, x := range []struct{ domain, host, port, want string }{
		{"radarr", "10.0.0.5", "7878", "hd"},
		{"radarr", "movies.lan", "443", "4k"},
		{"radarr", "10.0.0.6", "7878", ""},
		{"radarr", "10.0.0.5", "7879", ""},
		{"nzbget", "10.0.0.5", "6789", "nzb"},
		{"sonarr", "10.0.0.5", "8989", ""}, // titled after the host, but its page is another port: a second Sonarr
	} {
		e, err := c.EntryAt(context.Background(), x.domain, x.host, x.port)
		got := ""
		if e != nil {
			got = e.EntryID
		}
		if err != nil || got != x.want {
			t.Errorf("%s at %s:%s: got %q (%v), want %q", x.domain, x.host, x.port, got, err, x.want)
		}
	}
}
