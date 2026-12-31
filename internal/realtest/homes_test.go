package realtest

import (
	"sort"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

// home is one set of apps installed together on one machine, small enough for a CI runner.
type home struct {
	apps    []config.Instance
	secrets map[string]string // logins a person would choose: "app.option" (the value is made up per run)
	links   []link
}

// link is one thing HEMB must have made inside an app: name, in the list of app in. from is the app it's for: when
// from isn't in the home, the thing must not be there either.
type link struct{ in, list, name, from string }

const hub = "home-assistant"

func install(ids ...string) (out []config.Instance) {
	for _, id := range ids {
		out = append(out, config.Instance{ID: id, Install: true})
	}
	return out
}

// inHA: one integration of each domain, by the app it's for.
func inHA(domains map[string]string) (out []link) {
	for app, domain := range domains {
		out = append(out, link{hub, "integrations", domain, app})
	}
	return out
}

var homes = map[string]home{
	"media": {
		apps: append(install(hub, "jellyfin", "qbittorrent", "transmission", "sonarr", "radarr", "lidarr", "prowlarr", "nzbget", "deluge"),
			// 8080 is qBittorrent's here: a moved port has to reach every link too
			config.Instance{ID: "sabnzbd", Install: true, Ports: map[string]int{"download-client": 8085}}),
		// a sign-in set from the Logins tab has to come back with an app that lost its data
		secrets: map[string]string{"sonarr.web_password": "", "lidarr.web_password": "", "nzbget.nzbget_pass": "", "prowlarr.web_password": "", "radarr.web_password": ""},
		links: append(inHA(map[string]string{"jellyfin": "jellyfin", "qbittorrent": "qbittorrent", "transmission": "transmission",
			"sonarr": "sonarr", "radarr": "radarr", "sabnzbd": "sabnzbd", "nzbget": "nzbget"}),
			link{"jellyfin", "keys", "HEMB", "jellyfin"},
			link{"jellyfin", "libraries", "Movies", "jellyfin"},
			link{"jellyfin", "libraries", "Shows", "jellyfin"},
			link{"jellyfin", "libraries", "Music", "jellyfin"},
			link{"jellyfin", "libraries", "Photos", "jellyfin"},
			link{"jellyfin", "libraries", "Home videos", "jellyfin"},
			link{"sonarr", "root folders", "/data/media/tv", "sonarr"},
			link{"sonarr", "download clients", "qBittorrent", "qbittorrent"},
			link{"sonarr", "download clients", "Transmission", "transmission"},
			link{"sonarr", "download clients", "SABnzbd", "sabnzbd"},
			link{"sonarr", "download clients", "NZBGet", "nzbget"},
			link{"sonarr", "download clients", "Deluge", "deluge"},
			link{"sonarr", "connections", "Jellyfin", "jellyfin"},
			link{"radarr", "root folders", "/data/media/movies", "radarr"},
			link{"radarr", "download clients", "qBittorrent", "qbittorrent"},
			link{"radarr", "download clients", "Transmission", "transmission"},
			link{"radarr", "download clients", "SABnzbd", "sabnzbd"},
			link{"radarr", "download clients", "NZBGet", "nzbget"},
			link{"radarr", "download clients", "Deluge", "deluge"},
			link{"radarr", "connections", "Jellyfin", "jellyfin"},
			link{"prowlarr", "apps", "Sonarr", "sonarr"},
			link{"lidarr", "root folders", "/data/media/music", "lidarr"},
			link{"lidarr", "download clients", "qBittorrent", "qbittorrent"},
			link{"lidarr", "download clients", "Transmission", "transmission"},
			link{"lidarr", "download clients", "SABnzbd", "sabnzbd"},
			link{"lidarr", "download clients", "NZBGet", "nzbget"},
			link{"lidarr", "download clients", "Deluge", "deluge"},
			link{"prowlarr", "apps", "Radarr", "radarr"},
			link{"prowlarr", "apps", "Lidarr", "lidarr"},
		),
	},
	"family": {
		apps:    install(hub, "immich", "mealie", "radicale", "audiobookshelf", "music-assistant", "mosquitto-docker", "glances"),
		secrets: map[string]string{"radicale.calendar_password": ""},
		links: inHA(map[string]string{"immich": "immich", "mealie": "mealie", "radicale": "caldav",
			"music-assistant": "music_assistant", "mosquitto-docker": "mqtt", "glances": "glances"}),
	},
	"library": {
		apps: append(install(hub, "bazarr", "calibre-web", "kavita", "komga", "navidrome", "gonic", "grocy", "syncthing", "duplicati",
			"jellyseerr", "tautulli", "ombi", "gerbera"),
			config.Instance{ID: "owncast", Install: true, Ports: map[string]int{"live-stream": 8089}}),
		secrets: map[string]string{"duplicati.web_password": ""},
		links:   inHA(map[string]string{"tautulli": "tautulli"}),
	},
	"servers": {
		apps: install(hub, "nextcloud", "photoprism", "tandoor", "jellystat", "lyrion", "plex", "emby", "ersatztv", "tdarr",
			"unmanic", "tvheadend"),
		secrets: map[string]string{"nextcloud.admin_password": "", "photoprism.admin_password": ""},
		links:   inHA(map[string]string{"nextcloud": "caldav", "lyrion": "squeezebox"}),
	},
	"voice": {
		apps: install(hub, "wyoming-piper", "wyoming-whisper", "wyoming-openwakeword"),
		links: inHA(map[string]string{"wyoming-piper": "wyoming", "wyoming-whisper": "wyoming",
			"wyoming-openwakeword": "wyoming"}),
	},
}

func (h home) has(id string) bool {
	for _, a := range h.apps {
		if a.ID == id {
			return true
		}
	}
	return false
}

// without is the home with some apps left out, and the links to and from them.
func (h home) without(ids ...string) home {
	skip := map[string]bool{}
	for _, id := range ids {
		skip[strings.TrimSpace(id)] = true
	}
	out := home{secrets: map[string]string{}}
	for _, a := range h.apps {
		if !skip[a.ID] {
			out.apps = append(out.apps, a)
		}
	}
	for _, l := range h.links {
		if !skip[l.in] && !skip[l.from] {
			out.links = append(out.links, l)
		}
	}
	for k, v := range h.secrets {
		if id, _, _ := strings.Cut(k, "."); !skip[id] {
			out.secrets[k] = v
		}
	}
	return out
}

// afterRemoving is what hemb remove leaves of the home: the app and its links are gone, except its entry in Home
// Assistant, which HEMB asks the person to remove (docs/lifecycle-and-data.md).
func (h home) afterRemoving(id string) home {
	out := h.without(id)
	for _, l := range h.links {
		if l.from == id && l.in == hub {
			out.links = append(out.links, l)
		}
	}
	return out
}

// wanted is every list HEMB writes into, by "app list", with the names that must be in it, sorted. Lists whose
// links all went stay, empty: something left behind in them is a mistake too.
func (h home) wanted(all home) map[string][]string {
	out := map[string][]string{}
	for _, l := range all.links {
		if h.has(l.in) {
			out[l.in+" "+l.list] = []string{}
		}
	}
	for _, l := range h.links {
		out[l.in+" "+l.list] = append(out[l.in+" "+l.list], l.name)
	}
	for _, names := range out {
		sort.Strings(names)
	}
	return out
}
