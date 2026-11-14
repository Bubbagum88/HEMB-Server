// Package catalog is what HEMB can deploy: the apps (compose profiles) and ready-made server presets.
// The compose file and app configs are built into the binary, so one file carries everything.
package catalog

import (
	_ "embed"
	"fmt"
	"sort"
	"strings"
)

//go:embed compose.yaml
var Compose string

//go:embed radicale.conf
var RadicaleConf string

type App struct {
	ID       string
	Name     string
	What     string
	MemMB    int    // typical RAM while running
	Port     int    // web page port (0: none)
	Path     string // web page path
	Needs    string // hardware note shown in setup
	MinRAMMB int    // don't offer below this much RAM
	NeedsV2  bool   // needs an x86-64-v2 CPU (~2012 or newer) on amd64
}

var Apps = []App{
	{ID: "media", Name: "Jellyfin", What: "movies, TV, music, home videos and photos", MemMB: 450, Port: 8096},
	{ID: "recipes", Name: "Mealie", What: "recipes, meal plans, shopping list", MemMB: 350, Port: 9000},
	{ID: "calendar", Name: "Radicale", What: "shared calendars and contacts (CalDAV)", MemMB: 30, Port: 5232},
	{ID: "sync", Name: "Syncthing", What: "phone photo and video backup into the library", MemMB: 80, Port: 8384},
	{ID: "monitor", Name: "Glances", What: "detailed system stats for Home Assistant", MemMB: 60, Port: 61208},
	{ID: "dashboard", Name: "Homepage", What: "one start page for everything", MemMB: 100, Port: 3000},
}

type Preset struct {
	ID       string
	Name     string
	What     string
	Apps     []string
	MinRAMMB int
}

var Presets = []Preset{
	{ID: "media", Name: "Media server", What: "Jellyfin only: movies, TV, music, home videos", Apps: []string{"media", "monitor"}, MinRAMMB: 1500},
	{ID: "family-hub", Name: "Family hub", What: "media + recipes + calendars + phone photo backup", Apps: []string{"media", "recipes", "calendar", "sync", "monitor"}, MinRAMMB: 3000},
	{ID: "everything", Name: "Everything", What: "family hub + start page", Apps: []string{"media", "recipes", "calendar", "sync", "monitor", "dashboard"}, MinRAMMB: 3500},
	{ID: "custom", Name: "Custom", What: "pick the apps yourself"},
}

func AppByID(id string) (App, bool) {
	for _, a := range Apps {
		if a.ID == id {
			return a, true
		}
	}
	return App{}, false
}

func PresetByID(id string) (Preset, bool) {
	for _, p := range Presets {
		if p.ID == id {
			return p, true
		}
	}
	return Preset{}, false
}

// Check reports unknown apps and returns the apps in catalog order with no repeats.
func Check(apps []string) ([]string, error) {
	seen := map[string]bool{}
	var bad []string
	for _, a := range apps {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if _, ok := AppByID(a); !ok {
			bad = append(bad, a)
			continue
		}
		seen[a] = true
	}
	if len(bad) > 0 {
		return nil, fmt.Errorf("unknown app(s): %s (known: %s)", strings.Join(bad, ", "), strings.Join(IDs(), ", "))
	}
	var out []string
	for _, a := range Apps {
		if seen[a.ID] {
			out = append(out, a.ID)
		}
	}
	return out, nil
}

func IDs() []string {
	ids := make([]string, len(Apps))
	for i, a := range Apps {
		ids[i] = a.ID
	}
	sort.Strings(ids)
	return ids
}

// MemMB is the typical RAM the chosen apps use together.
func MemMB(apps []string) int {
	t := 0
	for _, id := range apps {
		if a, ok := AppByID(id); ok {
			t += a.MemMB
		}
	}
	return t
}
