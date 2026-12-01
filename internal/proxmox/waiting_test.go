package proxmox

import (
	"slices"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

// In cluster mode an app still marked for this machine waits for its guest; without it nothing changes.
func TestWaiting(t *testing.T) {
	cfg := config.Config{Components: []config.Instance{
		{ID: "jellyfin", Install: true},                             // its guest isn't made yet
		{ID: "mosquitto-docker", Install: true, Host: "192.0.2.60"}, // in its guest already
		{ID: "home-assistant", URL: "http://192.0.2.53:8123"},       // runs elsewhere, not installed
	}}
	if run, w := Waiting(cfg); len(w) != 0 || len(run.Components) != 3 {
		t.Errorf("without Proxmox: %v %v", w, run.Components)
	}
	cfg.Proxmox = &config.Proxmox{URL: "https://192.0.2.50:8006", InGuests: true}
	run, w := Waiting(cfg)
	if !slices.Equal(w, []string{"jellyfin"}) || len(run.Components) != 2 || len(cfg.Components) != 3 {
		t.Errorf("cluster mode: waiting %v, run %v", w, run.Components)
	}
}
