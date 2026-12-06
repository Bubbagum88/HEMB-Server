package adopt

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
)

func readAwexa(t *testing.T) (Inventory, *hatest.HA) {
	f := hatest.Start(t, hatest.Awexa())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := ha.New(f.URL, hatest.Token)
	ws, err := c.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	inv, err := Read(ctx, Source{C: c, WS: ws})
	if err != nil {
		t.Fatal(err)
	}
	return inv, f
}

func TestReadFindsThePipelineAndWhereEachEngineComesFrom(t *testing.T) {
	inv, f := readAwexa(t)
	if f.Changed() {
		t.Fatalf("reading changed Home Assistant: %v", f.Calls)
	}
	p, ok := inv.Pipeline("")
	if !ok || p.Name != "Awexa" {
		t.Fatalf("preferred pipeline: %+v %v", p, ok)
	}
	agent, _ := inv.Engine("agent", p.ConversationEngine)
	if agent.Platform != "anthropic" || agent.EntryTitle != "Claude" {
		t.Fatalf("agent: %+v", agent)
	}
	if e, _ := inv.Engine("agent", "conversation.home_assistant"); e.Platform != "homeassistant" {
		t.Fatalf("built-in agent: %+v", e)
	}
	sp := inv.Speech(p)
	if len(sp) != 1 || sp[0].EntryTitle != "parakeet" {
		t.Fatalf("one Wyoming service gives both speech-to-text and voice: %+v", sp)
	}
	if len(inv.ESPHome) != 1 || inv.ESPHome[0].Title != "Echo Dot" {
		t.Fatalf("esphome: %+v", inv.ESPHome)
	}
	d := strings.Join(Describe(inv, p), "\n")
	for _, w := range []string{"stt.parakeet (parakeet, wyoming)", "voice en_US-lessac-medium", "conversation.claude (Claude, anthropic)"} {
		if !strings.Contains(d, w) {
			t.Errorf("describe lacks %q:\n%s", w, d)
		}
	}
}

func TestRecordKeepsThePipelineAndConnectsProgramsWhereTheyRun(t *testing.T) {
	inv, _ := readAwexa(t)
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	p, _ := inv.Pipeline("")
	cfg := config.Default()
	cfg.HA.URL = "http://192.168.122.93:8123"
	cfg.Components = []config.Instance{{ID: "wyoming-whisper", Install: true}}
	did := Record(&cfg, cat, inv, p, []Program{
		{Component: "echo-stt", Host: "192.168.1.222", Port: 10301, Kind: "stt", Roles: []string{"stt", "tts"}},
		{Component: "echo-dot", Host: "192.168.1.50", Port: 26053, Kind: "satellite"},
	})
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	v := cfg.Voice
	if v.Want != "cloud-ok" || v.Language != "en" || v.Adopted == nil || v.Adopted.Name != "Awexa" ||
		v.Adopted.Agent != "conversation.claude" || v.Adopted.AgentPlatform != "anthropic" || !v.Adopted.Preferred {
		t.Fatalf("voice: %+v %+v", v, v.Adopted)
	}
	if len(v.Devices) != 1 || v.Devices[0] != "echo" {
		t.Fatalf("devices: %v", v.Devices)
	}
	got := map[string]config.Instance{}
	for _, in := range cfg.Components {
		got[in.ID] = in
	}
	if s := got["echo-stt"]; s.Install || s.Host != "192.168.1.222" || s.Ports["stt"] != 10301 || s.Ports["tts"] != 10301 {
		t.Fatalf("echo-stt: %+v", s)
	}
	if s := got["echo-dot"]; s.Host != "192.168.1.50" || s.Ports != nil {
		t.Fatalf("echo-dot on its usual port: %+v", s)
	}
	if _, ok := got["anthropic"]; !ok {
		t.Fatalf("the agent's integration isn't connected: %+v", cfg.Components)
	}
	h := got["home-assistant"]
	if h.Host != "192.168.122.93" || h.Install || h.Use["stt"] != "echo-stt" || h.Use["tts"] != "echo-stt" {
		t.Fatalf("home-assistant: %+v", h)
	}
	if !strings.Contains(strings.Join(did, "\n"), `keeps your Assist pipeline "Awexa"`) {
		t.Fatalf("did: %v", did)
	}

	// adopting again updates addresses, and never takes over a copy the config installs itself
	did = Record(&cfg, cat, inv, p, []Program{
		{Component: "echo-stt", Host: "192.168.1.223", Port: 10300, Kind: "stt", Roles: []string{"stt", "tts"}},
		{Component: "wyoming-whisper", Host: "192.168.1.9", Port: 10300, Kind: "stt"},
	})
	got = map[string]config.Instance{}
	for _, in := range cfg.Components {
		got[in.ID] = in
	}
	if s := got["echo-stt"]; s.Host != "192.168.1.223" || s.Ports != nil {
		t.Fatalf("echo-stt again: %+v", s)
	}
	if s := got["wyoming-whisper"]; !s.Install || s.Host != "" {
		t.Fatalf("installed copy changed: %+v", s)
	}
	if !strings.Contains(strings.Join(did, "\n"), "already installs one") {
		t.Fatalf("did: %v", did)
	}
}

func TestLocalAgentKeepsVoiceLocal(t *testing.T) {
	inv, _ := readAwexa(t)
	cat, _ := catalog.Load()
	p, _ := inv.Pipeline("Home Assistant")
	cfg := config.Default()
	Record(&cfg, cat, inv, p, nil)
	if cfg.Voice.Want != "local" || cfg.Voice.Adopted.Preferred || cfg.Voice.Adopted.CloudAgent() || len(cfg.Components) != 1 {
		t.Fatalf("%+v %+v", cfg.Voice, cfg.Voice.Adopted)
	}
}

func TestSnapshotGoesInTheStateFolder(t *testing.T) {
	inv, _ := readAwexa(t)
	dir := t.TempDir()
	cfg := config.Default().WithPath(dir + "/hemb.json")
	path, err := Save(cfg, inv)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, "state", "voice-adopted.json") {
		t.Fatal(path)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `"name": "Awexa"`) || strings.Contains(string(b), hatest.Token) {
		t.Fatalf("snapshot:\n%s", b)
	}
}
