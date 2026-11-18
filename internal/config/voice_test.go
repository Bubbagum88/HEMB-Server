package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVoiceValidate(t *testing.T) {
	c := Default()
	c.Voice = &Voice{Want: "local", Devices: []string{"echo", "phones"}, Echo: "dot3", Link: []string{"siri"}, HACloud: "no", Language: "en-US"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.Voice = &Voice{Want: "maybe", Devices: []string{"toaster"}, Echo: "dot9", Link: []string{"bixby"}, HACloud: "probably", Language: "English"}
	err := c.Validate()
	if err == nil {
		t.Fatal("bad voice answers passed")
	}
	for _, f := range []string{"voice.want", "voice.devices", "voice.echo", "voice.link", "voice.ha_cloud", "voice.language"} {
		if !strings.Contains(err.Error(), f) {
			t.Errorf("no error for %s in %v", f, err)
		}
	}
}

// Home Assistant Cloud is never assumed: only an explicit "yes" counts.
func TestVoiceHasCloud(t *testing.T) {
	var none *Voice
	for _, v := range []*Voice{none, {Want: "cloud-ok"}, {Want: "cloud-ok", HACloud: "unsure"}, {Want: "cloud-ok", HACloud: "no"}} {
		if v.HasCloud() {
			t.Errorf("%+v counted as having Home Assistant Cloud", v)
		}
	}
	if !(&Voice{HACloud: "yes"}).HasCloud() {
		t.Error("yes should count")
	}
	if none.Lang() != "en" || (&Voice{Language: "de"}).Lang() != "de" {
		t.Error("Lang")
	}
}

func TestVoiceRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hemb.json")
	c := Default()
	c.Voice = &Voice{Want: "cloud-ok", HACloud: "yes", Profile: "mini-pc"}
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Voice == nil || !got.Voice.HasCloud() {
		t.Fatalf("voice answers lost: %+v", got.Voice)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `"ha_cloud": "yes"`) || got.Voice.Profile != "mini-pc" {
		t.Fatalf("voice answers not kept:\n%s", b)
	}
}
