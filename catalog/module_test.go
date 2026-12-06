package catalog

import (
	"strings"
	"testing"
)

// blueprintPending are the apps whose turn (docs/APP_MODULE.md, one app at a time) hasn't come yet: the blueprint
// test lets them owe answers. Take an app off when its module is complete; the test fails if one here is complete.
var blueprintPending = map[string]bool{
	"anthropic": true, "audiobookshelf": true, "backrest": true, "bazarr": true, "calibre-web": true,
	"deluge": true, "diun": true, "duplicati": true, "echo-stt": true, "emby": true, "ersatztv": true,
	"gerbera": true, "glances": true, "gonic": true, "grocy": true, "home-assistant": true, "immich": true,
	"jellyfin": true, "jellyseerr": true, "jellystat": true, "kavita": true, "kodi": true, "komga": true,
	"lidarr": true, "lyrion": true, "mealie": true, "mosquitto-docker": true, "mpd": true,
	"music-assistant": true, "navidrome": true, "nextcloud": true, "nzbget": true, "ombi": true,
	"owncast": true, "owntone": true, "photoprism": true, "plex": true, "prowlarr": true, "qbittorrent": true,
	"radarr": true, "radicale": true, "sabnzbd": true, "snapcast": true, "sonarr": true, "syncthing": true,
	"tandoor": true, "tautulli": true, "tdarr": true, "transmission": true, "tvheadend": true, "unmanic": true,
	"wyoming-openwakeword": true, "wyoming-piper": true, "wyoming-whisper": true,
}

// Every app off the pending list answers every blueprint question.
func TestBlueprint(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cat.List {
		gaps := cat.BlueprintGaps(c)
		switch {
		case blueprintPending[c.ID] && len(gaps) == 0:
			t.Errorf("%s answers every blueprint question: take it off blueprintPending in module_test.go", c.ID)
		case !blueprintPending[c.ID] && len(gaps) > 0:
			t.Errorf("%s: module incomplete (docs/APP_MODULE.md):\n  %s", c.ID, strings.Join(gaps, "\n  "))
		}
	}
	for id := range blueprintPending {
		if _, ok := cat.Get(id); !ok {
			t.Errorf("blueprintPending: %s isn't in the catalog", id)
		}
	}
}

const moduleHub = `{"id": "hub", "name": "Hub", "category": "hub", "tier": "hub", "what": "x",
  "provides": [{"kind": "hub", "protocol": "http", "port": 1}]%s}`

const moduleApp = `{"id": "app", "name": "App", "category": "media", "tier": "service", "what": "x",
  "provides": [{"kind": "media-library", "protocol": "app", "port": 2}],
  "integrations": {"hub": {"why": "see it in the hub", "voice": ["play it"],
    "link": [{"verb": "ha-integration", "domain": "app", "data": {"url": "http://{provider.host}:{provider.port}"}}]}}}`

// An app's integration becomes a need on the hub that only that app meets.
func TestIntegrationsBecomeHubNeeds(t *testing.T) {
	cat, err := load(testFS(map[string]string{
		"components/hub/component.json": strings.Replace(moduleHub, "%s", "", 1),
		"components/app/component.json": moduleApp,
	}))
	if err != nil {
		t.Fatal(err)
	}
	hub, _ := cat.Get("hub")
	if len(hub.Needs) != 1 {
		t.Fatalf("hub needs: %+v", hub.Needs)
	}
	n := hub.Needs[0]
	if n.Kind != "media-library" || n.Protocol != "app" || n.From != "app" || !n.Optional || n.Why != "see it in the hub" || n.Link[0].Domain != "app" {
		t.Errorf("folded need: %+v", n)
	}
	for _, err := range cat.Validate() {
		t.Error(err)
	}
}

// One place per connection: an integration and the hub's own need for the same thing can't both exist.
func TestIntegrationTwiceIsAnError(t *testing.T) {
	own := `, "needs": [{"kind": "media-library", "protocol": "app", "why": "x", "link": [{"verb": "manual", "text": "x"}]}]`
	_, err := load(testFS(map[string]string{
		"components/hub/component.json": strings.Replace(moduleHub, "%s", own, 1),
		"components/app/component.json": moduleApp,
	}))
	if err == nil || !strings.Contains(err.Error(), "one place per connection") {
		t.Fatalf("got %v", err)
	}
	_, err = load(testFS(map[string]string{
		"components/app/component.json": strings.Replace(moduleApp, `"hub": {`, `"nowhere": {`, 1),
	}))
	if err == nil || !strings.Contains(err.Error(), "isn't another program") {
		t.Fatalf("unknown hub: got %v", err)
	}
}

// Configure steps run after the install steps; data, update and change values are checked.
func TestModuleFields(t *testing.T) {
	app := `{"id": "app", "name": "App", "category": "media", "tier": "service", "what": "x",
	  "requires": {"ram_mb": 1, "ram_peak_mb": 1, "cpu": "idle", "disk_mb": 1, "gpu": "none", "grows": "x"},
	  "provides": [{"kind": "media-library", "protocol": "app", "port": 2}],
	  "check": {"verb": "test", "probe": "tcp"}, "settings": {"note": "x"},
	  "options": [{"name": "dir", "label": "x", "type": "path", "default": "/x", "change": "%s"}],
	  "install": [{"verb": "install", "file": "compose.yaml"}, {"verb": "wait-for", "probe": "tcp"}],
	  "configure": [{"verb": "manual", "text": "set it"}],
	  "data": [{"path": "{data_dir}/app/db", "is": "%s"}],
	  "update": {"policy": "%s"}}`
	compose := "services:\n  app:\n    image: x\n    restart: unless-stopped\n"
	check := func(change, is, policy string) []error {
		t.Helper()
		j := strings.Replace(strings.Replace(strings.Replace(app, "%s", change, 1), "%s", is, 1), "%s", policy, 1)
		cat, err := load(testFS(map[string]string{"components/app/component.json": j, "components/app/compose.yaml": compose}))
		if err != nil {
			t.Fatal(err)
		}
		c, _ := cat.Get("app")
		if len(c.Install) != 3 || c.Install[2].Text != "set it" {
			t.Fatalf("configure not after install: %+v", c.Install)
		}
		var mine []error
		for _, e := range cat.Validate() {
			if strings.Contains(e.Error(), "change") || strings.Contains(e.Error(), "data[") || strings.Contains(e.Error(), "update") {
				mine = append(mine, e)
			}
		}
		return mine
	}
	if errs := check("fixed", "state", "ask"); len(errs) > 0 {
		t.Errorf("good module: %v", errs)
	}
	if errs := check("sometimes", "database", "always"); len(errs) != 3 {
		t.Errorf("want 3 errors (change, database without dump, policy), got %v", errs)
	}
}
