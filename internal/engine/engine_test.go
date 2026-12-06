package engine

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

func home(instances ...config.Instance) config.Config {
	c := config.Default()
	c.ServerIP = "192.168.1.50"
	c.Components = instances
	return c
}

func TestVoiceChainRoutes(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg := home(
		config.Instance{ID: "home-assistant", Host: "192.168.1.60"},
		config.Instance{ID: "echo-stt", Host: "192.168.1.222"},
		config.Instance{ID: "wyoming-piper", Install: true},
		config.Instance{ID: "echo-dot", Host: "192.168.1.80"},
	)
	p := Build(cfg, cat, sysinfo.Info{Arch: "amd64", RAMMB: 4096, Flags: map[string]bool{"sse4_2": true, "popcnt": true, "ssse3": true, "cx16": true}})
	got := map[string]string{}
	for _, r := range p.Routes {
		prov := ""
		if r.Provider != nil {
			prov = r.Provider.Component.ID
		}
		got[r.Consumer.Component.ID+"/"+r.Need.Kind] = prov
	}
	if got["home-assistant/stt"] != "echo-stt" {
		t.Errorf("stt: %q", got["home-assistant/stt"])
	}
	if got["home-assistant/tts"] != "echo-stt" && got["home-assistant/tts"] != "wyoming-piper" {
		t.Errorf("tts: %q", got["home-assistant/tts"])
	}
	if got["echo-dot/voice-hub"] != "home-assistant" {
		t.Errorf("echo -> HA: %q", got["echo-dot/voice-hub"])
	}
	if _, ok := got["home-assistant/music"]; ok {
		t.Error("an optional need with no provider should not become a route")
	}
	for _, r := range p.Routes {
		if r.Consumer.Component.ID == "wyoming-piper" {
			t.Error("piper has no needs")
		}
	}
	// local components resolve to this machine's address
	for _, n := range p.Nodes {
		if n.Component.ID == "wyoming-piper" && n.Host != "192.168.1.50" {
			t.Errorf("local host %q", n.Host)
		}
	}
}

func TestUsePicksProvider(t *testing.T) {
	cat, _ := catalog.Load()
	cfg := home(
		config.Instance{ID: "home-assistant", Host: "ha", Use: map[string]string{"tts": "wyoming-piper"}},
		config.Instance{ID: "echo-stt", Host: "laptop"},
		config.Instance{ID: "wyoming-piper", Host: "laptop"},
	)
	p := Build(cfg, cat, sysinfo.Info{})
	for _, r := range p.Routes {
		if r.Need.Kind == "tts" && (r.Provider == nil || r.Provider.Component.ID != "wyoming-piper") {
			t.Fatalf("use.tts ignored: %+v", r.Provider)
		}
		if r.Need.Kind == "tts" && len(r.Choices) != 2 {
			t.Fatalf("choices %v", r.Choices)
		}
	}
}

func TestRequiredNeedMissingWarns(t *testing.T) {
	cat, _ := catalog.Load()
	p := Build(home(config.Instance{ID: "echo-dot", Host: "echo"}), cat, sysinfo.Info{})
	if len(p.Routes) != 1 || p.Routes[0].Provider != nil {
		t.Fatalf("routes %+v", p.Routes)
	}
	if len(p.Warnings) == 0 || !strings.Contains(p.Warnings[0], "home-assistant") {
		t.Fatalf("warnings %v", p.Warnings)
	}
}

func TestHardwareFit(t *testing.T) {
	cat, _ := catalog.Load()
	core2 := sysinfo.Info{Arch: "amd64", RAMMB: 2048, Flags: map[string]bool{"ssse3": true}}
	p := Build(home(config.Instance{ID: "wyoming-whisper", Install: true}, config.Instance{ID: "jellyfin", Install: true}, config.Instance{ID: "music-assistant", Install: true}), cat, core2)
	joined := strings.Join(p.Warnings, " | ")
	if !strings.Contains(joined, "Whisper needs a newer processor") || !strings.Contains(joined, "this machine has 2048 MB") {
		t.Fatalf("warnings: %s", joined)
	}
}

func TestExpand(t *testing.T) {
	v := map[string]string{"host": "10.0.0.5", "provider.port": "10300"}
	cases := map[string]string{
		"{host}:{provider.port}":                      "10.0.0.5:10300",
		"keep {unknown} as is":                        "keep {unknown} as is",
		`json {"a": 1} stays`:                         `json {"a": 1} stays`,
		"no braces":                                   "no braces",
		"unclosed {host":                              "unclosed {host",
		"{\n \"h\": \"{host}\",\n \"p\": [{host}]\n}": "{\n \"h\": \"10.0.0.5\",\n \"p\": [10.0.0.5]\n}",
		"${ENV} and {{host}}":                         "${ENV} and {10.0.0.5}",
	}
	for in, want := range cases {
		if got := Expand(in, v); got != want {
			t.Errorf("Expand(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPortOverrideDoesNotLeakIntoCatalog(t *testing.T) {
	cat, _ := catalog.Load()
	cfg := home(config.Instance{ID: "home-assistant", Host: "ha"}, config.Instance{ID: "echo-stt", Host: "x", Ports: map[string]int{"stt": 10399}})
	p := Build(cfg, cat, sysinfo.Info{})
	for _, r := range p.Routes {
		if r.Need.Kind == "stt" && r.Endpoint.Port != 10399 {
			t.Fatalf("override not applied: %d", r.Endpoint.Port)
		}
	}
	c, _ := cat.Get("echo-stt")
	if c.Provides[0].Port != 10300 {
		t.Fatalf("catalog changed to %d", c.Provides[0].Port)
	}
}

func TestPortClashAndDownloadsBesideLibrary(t *testing.T) {
	cat := mustCatalog(t)
	cfg := home(config.Instance{ID: "qbittorrent", Install: true}, config.Instance{ID: "sabnzbd", Install: true})
	cfg.DownloadsDir = "/mnt/other/downloads"
	p := Build(cfg, cat, sysinfo.Info{})
	all := strings.Join(p.Warnings, "\n")
	if !strings.Contains(all, "both want port 8080") {
		t.Errorf("no port clash warning: %v", p.Warnings)
	}
	if !strings.Contains(all, "share a parent folder") {
		t.Errorf("no downloads layout warning: %v", p.Warnings)
	}
	cfg.Components[1].Ports = map[string]int{"download-client": 8085}
	if p := Build(cfg, cat, sysinfo.Info{}); strings.Contains(strings.Join(p.Warnings, "\n"), "both want port") {
		t.Errorf("moving the port should clear the clash: %v", p.Warnings)
	}
}

func TestOptionDefaultsAndSecrets(t *testing.T) {
	cat := mustCatalog(t)
	cfg := home(config.Instance{ID: "navidrome", Install: true}, config.Instance{ID: "immich", Install: true, Vars: map[string]string{"machine_learning": "false"}})
	cfg = cfg.WithPath(filepath.Join(t.TempDir(), "hemb.json"))
	if err := cfg.SetSecret("immich", "db_password", "s3cret"); err != nil {
		t.Fatal(err)
	}
	p := Build(cfg, cat, sysinfo.Info{})
	nav := p.Vars(p.Nodes[0], nil, nil)
	if nav["music_dir"] != cfg.MediaDir+"/music" {
		t.Errorf("music_dir default = %q (defaults should expand {media_dir})", nav["music_dir"])
	}
	im := p.Vars(p.Nodes[1], nil, nil)
	if im["machine_learning"] != "false" {
		t.Errorf("instance answer should win over the default: %q", im["machine_learning"])
	}
	if im[SecretKey("DB_PASSWORD")] != "s3cret" || Expand("{db_password}", im) != "{db_password}" {
		t.Error("a secret must be in vars only under its unspellable key")
	}
}

func mustCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

func TestGraphicsFromTheHost(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	jf := config.Instance{ID: "jellyfin", Install: true, Vars: map[string]string{"gpu": "intel-amd"}}
	withGPU := sysinfo.Info{Probed: true, Graphics: sysinfo.Graphics{DRI: true, RenderNodes: []string{"/dev/dri/renderD128"}, RenderGID: 993}}
	p := Build(home(jf), cat, withGPU)
	if w := strings.Join(p.Warnings, "\n"); strings.Contains(w, "graphics") {
		t.Fatalf("unexpected graphics warning: %s", w)
	}
	if got := p.Vars(p.Nodes[0], nil, nil)["render_gid"]; got != "993" {
		t.Fatalf("render_gid = %q, want the host's 993", got)
	}

	p = Build(home(jf), cat, sysinfo.Info{Probed: true, Graphics: sysinfo.Graphics{RenderGID: -1}})
	if w := strings.Join(p.Warnings, "\n"); !strings.Contains(w, "no /dev/dri") {
		t.Fatalf("want a no /dev/dri warning, got %q", w)
	}
	if got := p.Vars(p.Nodes[0], nil, nil)["render_gid"]; got != "44" {
		t.Fatalf("render_gid fallback = %q", got)
	}

	jf.Vars["gpu"] = "nvidia"
	p = Build(home(jf), cat, sysinfo.Info{Probed: true, Graphics: sysinfo.Graphics{NVIDIA: true}})
	if w := strings.Join(p.Warnings, "\n"); !strings.Contains(w, "Container Toolkit") {
		t.Fatalf("want a toolkit warning, got %q", w)
	}

	// a plan built without reading a machine (tests, hemb options) never warns about its graphics
	if p := Build(home(jf), cat, sysinfo.Info{}); strings.Contains(strings.Join(p.Warnings, "\n"), "NVIDIA") {
		t.Fatal("warned about graphics on an unread machine")
	}
}

func TestExistingProgramByURL(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	p := Build(home(
		config.Instance{ID: "jellyfin", URL: "https://nas.lan:8920/jellyfin/"},
		config.Instance{ID: "sonarr", URL: "https://media.example.lan"},
	), cat, sysinfo.Info{})
	jf, so := p.Vars(p.Nodes[0], nil, nil), p.Vars(p.Nodes[1], nil, nil)
	if jf["host"] != "nas.lan" || jf["port"] != "8920" || jf["scheme"] != "https" || jf["base_path"] != "/jellyfin" {
		t.Errorf("jellyfin vars: host %q port %q scheme %q base %q", jf["host"], jf["port"], jf["scheme"], jf["base_path"])
	}
	if so["port"] != "443" || so["base_path"] != "" {
		t.Errorf("an https url without a port is 443: %q %q", so["port"], so["base_path"])
	}
	if p.Nodes[0].Instance.Local() {
		t.Error("a program with a url is not on this machine")
	}
}

// A port clash with a program on the host's network suggests moving the other one: HEMB can't remap a port
// that isn't published through Docker.
func TestClashWithHostNetwork(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	p := Build(home(config.Instance{ID: "emby", Install: true}, config.Instance{ID: "jellyfin", Install: true}), cat, sysinfo.Info{})
	w := strings.Join(p.Warnings, "\n")
	if !strings.Contains(w, "Jellyfin runs on the host's network") || !strings.Contains(w, "move Emby") {
		t.Fatalf("want advice to move Emby, got %q", w)
	}
}

// The api-ensure verb gets each side's login and secrets under names no template can spell: Sonarr's generated
// API key is its login key, and qBittorrent's generated password is {secret:provider.webui_password}.
func TestAPIVars(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg := home(config.Instance{ID: "sonarr", Install: true}, config.Instance{ID: "qbittorrent", Install: true}).WithPath(filepath.Join(t.TempDir(), "hemb.json"))
	if err := cfg.SetSecret("sonarr", "api_key", "sonarr-key"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetSecret("qbittorrent", "webui_password", "qbt-pw"); err != nil {
		t.Fatal(err)
	}
	p := Build(cfg, cat, sysinfo.Info{})
	var rt *Route
	for i := range p.Routes {
		if p.Routes[i].Need.Kind == "download-client" && p.Routes[i].Consumer.Component.ID == "sonarr" {
			rt = &p.Routes[i]
		}
	}
	if rt == nil {
		t.Fatal("no sonarr download-client route")
	}
	v := p.Vars(rt.Consumer, rt.Provider, &rt.Endpoint)
	for key, want := range map[string]string{
		SecretKey("login.key"): "sonarr-key", SecretKey("secret:consumer.login"): "sonarr-key",
		SecretKey("secret:consumer.api_key"): "sonarr-key", SecretKey("secret:provider.webui_password"): "qbt-pw",
		"login.base": "/api/v3", "login.header": "X-Api-Key", "provider.name": "qBittorrent",
	} {
		if v[key] != want {
			t.Errorf("vars[%q] = %q, want %q", key, v[key], want)
		}
	}
	if got := Expand("{secret:provider.webui_password}", v); got != "{secret:provider.webui_password}" {
		t.Errorf("a template could spell a secret: %q", got)
	}
}

// The catalog's resource figures turn into plain warnings: makers' machine minimums, cores, swap, and memory
// running out while one app is busy.
func TestResourceWarnings(t *testing.T) {
	cat, _ := catalog.Load()
	old := sysinfo.Info{Arch: "amd64", RAMMB: 4096, Cores: 1, Probed: true, Flags: map[string]bool{"ssse3": true}}
	p := Build(home(config.Instance{ID: "immich", Install: true}, config.Instance{ID: "photoprism", Install: true}), cat, old)
	joined := strings.Join(p.Warnings, " | ")
	for _, want := range []string{
		"Immich needs a newer processor (x86-64-v2, about 2012 on) than this one for face recognition and smart search: set machine_learning to something other than true",
		"Immich's makers ask for a machine with at least 6 GB of memory (with face recognition and smart search on); this one has 4 GB",
		"PhotoPrism's makers ask for at least 2 processor cores; this machine has 1",
		"PhotoPrism's makers ask for at least 4 GB of swap",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in: %s", want, joined)
		}
	}

	// Without machine learning, Immich fits a 4 GB machine with a newer processor.
	v2 := sysinfo.Info{Arch: "amd64", RAMMB: 4096, Cores: 4, SwapMB: 4096, Probed: true, Flags: map[string]bool{"sse4_2": true, "popcnt": true, "ssse3": true, "cx16": true}}
	p = Build(home(config.Instance{ID: "immich", Install: true, Vars: map[string]string{"machine_learning": "false"}}), cat, v2)
	if len(p.Warnings) != 0 {
		t.Errorf("Immich without machine learning on 4 GB: %v", p.Warnings)
	}

	// Typical use fits 8 GB, but Immich's machine learning at its peak doesn't, with no swap.
	eight := v2
	eight.RAMMB, eight.SwapMB = 8192, 0
	p = Build(home(config.Instance{ID: "immich", Install: true}, config.Instance{ID: "photoprism", Install: true}), cat, eight)
	joined = strings.Join(p.Warnings, " | ")
	if !strings.Contains(joined, "while Immich is busy") || strings.Contains(joined, "typically need about") && !strings.Contains(joined, "and up to") {
		t.Errorf("want the busy-peak warning: %s", joined)
	}
	eight.SwapMB = 4096
	p = Build(home(config.Instance{ID: "immich", Install: true}, config.Instance{ID: "photoprism", Install: true}), cat, eight)
	if joined := strings.Join(p.Warnings, " | "); strings.Contains(joined, "is busy") {
		t.Errorf("4 GB of swap covers the peak: %s", joined)
	}
}

// Jellyfin's Home Assistant and Music Assistant links are written in Jellyfin's own module (integrations) and
// still make routes from both hubs to Jellyfin, even when the hub's use picks another media server.
func TestIntegrationRoutes(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	p := Build(home(
		config.Instance{ID: "home-assistant", Host: "192.168.1.60", Use: map[string]string{"media-library": "plex"}},
		config.Instance{ID: "music-assistant", Host: "192.168.1.61"},
		config.Instance{ID: "jellyfin", Host: "192.168.1.62"},
		config.Instance{ID: "plex", Host: "192.168.1.63"},
	), cat, sysinfo.Info{})
	got := map[string]string{}
	for _, r := range p.Routes {
		if r.Need.Protocol == "jellyfin" && r.Provider != nil {
			got[r.Consumer.Component.ID] = r.Provider.Component.ID
			if r.Need.From != "jellyfin" || len(r.Candidates) != 1 {
				t.Errorf("%s: need from %q, candidates %v", r.Name(), r.Need.From, r.Candidates)
			}
		}
	}
	if got["home-assistant"] != "jellyfin" || got["music-assistant"] != "jellyfin" {
		t.Errorf("jellyfin routes: %v", got)
	}
}
