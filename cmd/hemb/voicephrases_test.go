package main

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

func TestVoicePhrases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hemb.json")
	if err := config.Default().WithPath(path).Save(path); err != nil {
		t.Fatal(err)
	}
	run := func(want string, args ...string) {
		t.Helper()
		var out bytes.Buffer
		if err := voicePhrases(&out, path, args); err != nil || !strings.Contains(out.String(), want) {
			t.Fatalf("%v: %q %v", args, out.String(), err)
		}
	}
	on := func() []string {
		c, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		return c.HA.Packages
	}
	run("hemb apply", "on")
	run("already on", "on", "hemb_media")
	if !slices.Equal(on(), []string{"hemb_media"}) {
		t.Fatalf("packages %v", on())
	}
	run("hemb_media       on")
	run("is off", "off", "hemb_media")
	if len(on()) != 0 {
		t.Fatalf("packages %v", on())
	}
	for _, bad := range [][]string{{"on", "nope"}, {"off"}, {"maybe"}} {
		if err := voicePhrases(&bytes.Buffer{}, path, bad); err == nil {
			t.Errorf("%v must be refused", bad)
		}
	}
}
