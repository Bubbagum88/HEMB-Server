package main

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
	"github.com/Bubbagum88/hemb-server/internal/scan"
)

// hemb voice adopt reads the pipeline, asks where the speech program and the Echo run, checks each one by
// asking it, and records them, without changing anything in Home Assistant.
func TestVoiceAdopt(t *testing.T) {
	f := hatest.Start(t, hatest.Awexa())
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "hemb.json")
	cfg := config.Default().WithPath(path)
	cfg.HA.URL = f.URL
	if err := os.WriteFile(filepath.Join(dir, "ha-token"), []byte(hatest.Token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{"192.168.1.5:10300": "whisper", "192.168.1.222:10300": "parakeet"}
	name := func(_ context.Context, host string, port int) (string, error) {
		return names[host+":"+itoa(port)], nil
	}
	identify := func(_ context.Context, _ *catalog.Catalog, host string, port int) []scan.Found {
		switch host {
		case "192.168.1.222":
			return []scan.Found{{ID: "echo-stt", Host: host, Port: port, Sure: true}}
		case "192.168.1.50":
			return []scan.Found{{ID: "echo-dot", Host: host, Port: port, Sure: true}}
		}
		return nil
	}
	input := strings.Join([]string{
		"",                   // keep the preferred pipeline (Awexa)
		"192.168.1.5",        // a different speech service: refused, asked again
		"192.168.1.222",      // the bridge
		"192.168.1.50:26053", // the Echo (a rooted Echo serves the ESPHome API on 26053)
		"y",                  // adopt
	}, "\n") + "\n"
	if err := voiceAdopt(bufio.NewReader(strings.NewReader(input)), path, cfg, cat, name, identify); err != nil {
		t.Fatal(err)
	}
	if f.Changed() {
		t.Fatalf("adopt changed Home Assistant: %v", f.Calls)
	}
	got, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if a := got.Voice.Adopted; a == nil || a.Name != "Awexa" || a.Agent != "conversation.claude" {
		t.Fatalf("adopted: %+v", got.Voice)
	}
	ids := map[string]config.Instance{}
	for _, in := range got.Components {
		ids[in.ID] = in
	}
	if ids["echo-stt"].Host != "192.168.1.222" || ids["echo-dot"].Host != "192.168.1.50" || ids["home-assistant"].Use["tts"] != "echo-stt" {
		t.Fatalf("components: %+v", got.Components)
	}
	if _, err := os.Stat(filepath.Join(dir, "state", "voice-adopted.json")); err != nil {
		t.Fatal(err)
	}
}

func TestVoiceAdoptNeedsAToken(t *testing.T) {
	cat, _ := catalog.Load()
	cfg := config.Default().WithPath(filepath.Join(t.TempDir(), "hemb.json"))
	err := voiceAdopt(bufio.NewReader(strings.NewReader("")), cfg.Path(), cfg, cat, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "Long-lived access tokens") {
		t.Fatal(err)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
