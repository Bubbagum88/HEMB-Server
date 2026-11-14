package config

import (
	"path/filepath"
	"testing"

	"github.com/Bubbagum88/hemb-server/manager/internal/catalog"
)

func TestDefaultIsValidAndRoundTrips(t *testing.T) {
	c := Default()
	c.ServerName = "HEMB D830"
	p := filepath.Join(t.TempDir(), "hemb.json")
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.ServerName != c.ServerName || got.Backup.Time != "03:30" || got.ID() != "hemb_d830" {
		t.Fatalf("got %+v id %s", got, got.ID())
	}
}

func TestValidate(t *testing.T) {
	c := Default()
	c.DataDir = "relative"
	c.Backup.Time = "25:00"
	c.HA.MQTTURL = "mqtt://x"
	if err := c.Validate(); err == nil {
		t.Fatal("expected errors")
	}
}

func TestPresetsUseKnownApps(t *testing.T) {
	for _, p := range catalog.Presets {
		if _, err := catalog.Check(p.Apps); err != nil {
			t.Errorf("preset %s: %v", p.ID, err)
		}
	}
	if _, err := catalog.Check([]string{"media", "nope"}); err == nil {
		t.Error("unknown app accepted")
	}
}
