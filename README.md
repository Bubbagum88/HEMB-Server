# HEMB Server

**Home Entertainment, Media and Backup.** HEMB doesn't replace any of your home software. It sets it up,
**connects it together**, keeps checking that the connections work, and when one breaks, it tells you
*which link* and opens *that program's own settings page*.

Speech-to-text, voices, wake words, Home Assistant, a rooted Echo, Jellyfin, Music Assistant, recipes,
calendars, backups: each is good on its own. Getting them to work *together* is the hard part, and that's
the whole job of HEMB.

```
hemb setup         start here: asks what the situation is (fresh install, existing setup, reinstall of a
                   mesh, something else), what the network looks like and which networks to look on,
                   and what devices are in the home. It never scans a network it wasn't told about.
hemb scan          find what's already running on the networks you listed
hemb add <id>      add a program and answer its install options (folders, graphics, VPN, accounts)
hemb options <id>  see or change them later:  hemb options plex gpu=intel-amd
hemb plan          the routes between them (who talks to whom, in which protocol)
sudo hemb apply    install what's marked for this machine, wire every route
hemb check         test every route; names the broken link and where to fix it
hemb serve         the web page: map, checks, settings links  (http://<server>:8780)
```

## How it works

1. **Components are data, not code.** Each program HEMB knows is a folder in [`catalog/components/`](catalog/components):
   a `component.json` saying what it is, what it **provides** (e.g. speech-to-text over Wyoming on port 10300),
   what it **needs** (e.g. Home Assistant needs speech-to-text), how to install it, how to check it, and where its
   settings page is. Adding software to HEMB = adding a folder.
2. **Routes are found, not hand-written.** HEMB matches every *need* to a *provider* that speaks the same protocol.
   Describe each program once; every combination falls out of the matching. Swap Piper for the Echo bridge and the
   routes rewire themselves.
3. **Eight verbs do all the work:** `install` (compose up), `template` (write a config file), `run`, `http`,
   `ha-integration` (add an integration through Home Assistant's own setup flow), `wait-for`, `test`, and `manual`.
4. **"Needs you" instead of guessing.** When a step can't be automated (a login, a personal choice, a device button),
   HEMB shows plain instructions, a button that opens the right settings page, and a **Check again** button.
5. **Testing connections is the main feature.** Every route has a chain of checks, for example *the speech bridge answers
   Wyoming* → *Home Assistant has it set up*. When one fails, later links aren't tested, and the page points at the
   broken side.

Standards and Home Assistant do the heavy lifting: Wyoming (speech), MQTT, HTTP, CalDAV, and HA's thousands of
integrations. The only API HEMB talks to directly is Home Assistant's setup flow. More in [docs/design.md](docs/design.md).

## What's in the catalog

| Area | Components |
|---|---|
| Hub | Home Assistant, Mosquitto (MQTT) |
| Devices | Rooted Echo Dot |
| Voice | Echo speech bridge (Parakeet + Piper/Kokoro), Piper, Whisper, openWakeWord |
| Media | Jellyfin, Emby, Plex, Kodi, Music Assistant, ReadyMedia (MiniDLNA), Gerbera, Owncast |
| Music | Navidrome, gonic, Lyrion (Squeezebox), Mopidy, MPD, Snapcast, OwnTone |
| Photos | Immich, PhotoPrism |
| Books | Audiobookshelf, Kavita, Komga, Calibre-Web |
| Live TV | Tvheadend, ErsatzTV, Tunarr |
| Automation | Sonarr, Radarr, Lidarr, Readarr, Prowlarr, Bazarr, Jellyseerr/Seerr, Ombi, Tautulli, Jellystat, Tdarr, Unmanic |
| Downloads | qBittorrent, Transmission, Deluge, SABnzbd, NZBGet |
| Home | Mealie, Tandoor, Grocy, Radicale (calendars), Syncthing |
| Files | Nextcloud |
| Backup | Backrest (restic), Duplicati |
| System | Glances |

Every one can be **found** on the network by `hemb scan` and checked by `hemb check`. **45 can be installed** with
their options, most popular first: Jellyfin, Plex, Immich, Sonarr, Radarr, Prowlarr, qBittorrent (optionally behind a
WireGuard VPN), Seerr, Navidrome, Audiobookshelf, Bazarr, Lidarr, SABnzbd, Tautulli, Kavita, Calibre-Web, Tdarr; then
Emby, Nextcloud, PhotoPrism, Transmission, Deluge, NZBGet, Komga, Lyrion, Jellystat, Tandoor, ErsatzTV, Tvheadend,
Unmanic, Ombi, gonic, Owncast, Duplicati, Grocy, Gerbera; plus the voice pieces, Music Assistant, Mealie, Radicale,
Syncthing, Backrest and Glances. Connect-only (HEMB finds and checks them but doesn't install them): Home Assistant,
Mosquitto (a Home Assistant add-on), the Echo and its bridge, Kodi (a player app), Snapcast, Mopidy, MPD, OwnTone and
MiniDLNA (no official container image), Tunarr, and Readarr (retired in 2025).

How each one speaks
(ports, APIs, logins): [docs/protocols.md](docs/protocols.md).

Adding one: [docs/writing-components.md](docs/writing-components.md).

## Repository

| Folder | What |
|---|---|
| [`cmd/hemb`](cmd/hemb), [`internal/`](internal) | the engine (Go, standard library only): plan, verbs, probes, Home Assistant client, web page |
| [`catalog/components/`](catalog/components) | one folder per program: the part of the project that grows |
| [`voice/`](voice) | the Echo speech bridge, a component HEMB connects (its own installer and build) |
| [`home-assistant/`](home-assistant) | the Awexa command pack and Echo light-ring designs |
| [`docs/`](docs) | design, writing components, preparing videos for old hardware |

Builds for old x86 (Core 2 era), modern x86, Raspberry Pi 64-bit and 32-bit come from every push.

**Status:** proof of concept. The engine, catalog, checks and web page work and are tested (including against a fake
Home Assistant and a fake Wyoming service); real-world testing on the home setup comes next.

## Security

Passwords and tokens never go in this repository; they live on the machine under `/etc/hemb/` (the Home Assistant
token in `/etc/hemb/ha-token`, root-only). The web page is read-and-check only, for the home network; reach it from
outside through a VPN such as Tailscale, never by opening a router port.
