# Home media software: protocols, APIs, and how HEMB talks to each

Research notes for the catalog (November 2026). For each program: the ports it uses, the protocol or API it
speaks, how that API authenticates, an endpoint that answers **without** a login (what `hemb scan` and
`hemb check` can use), how it announces itself on the network, and the Home Assistant integration that
connects it. When a manifest is written from this, prefer what's here over memory, then check against a real
install. Rows marked *(to confirm)* are educated guesses that haven't been tested on hardware yet.

## How HEMB uses this

| Manifest field | Comes from |
|---|---|
| `provides` / `needs` | the protocol column (Wyoming, Subsonic, DLNA, MQTT, HTTP...) |
| `identify` | the no-login endpoint plus a word that only that program returns |
| `check` | the same no-login endpoint (a check must work before any key exists) |
| `link` | usually the HA integration (`ha-integration` verb); otherwise the program's own setup page (`manual`) |
| `settings.url` | the program's web settings page |

API keys are never stored in the repo or in `hemb.json`. When HEMB needs one later, it goes in a file next to
the config, like `ha-token`.

## Shared protocols (the routes between programs)

| Protocol | Who speaks it | Transport | Notes |
|---|---|---|---|
| **Wyoming** | Piper, Whisper, openWakeWord, the echo-stt bridge | TCP, JSON line + optional binary payload | `{"type":"describe"}` → `info` lists the services. Already a HEMB probe. |
| **ESPHome native API** | the Echo (ESPHome firmware), ESP32 satellites | TCP 6053; the rooted Echo's firmware uses **26053** (seen on a Dot 3, 2026-12-06: HA's entry and a probe both use it, 6053 doesn't answer), its web page 28931 | Plaintext hello, or an encrypted-frame marker (0x01). mDNS `_esphomelib._tcp` with `friendly_name` and `version` TXT. Already a HEMB probe. |
| **MQTT** | Mosquitto, Zigbee2MQTT, Frigate, HA | TCP 1883 | CONNECT/CONNACK. Already a HEMB probe; it signs in with the broker's login when HEMB set one (mosquitto-docker). The official `eclipse-mosquitto:2` image reads `/mosquitto/config/mosquitto.conf`, keeps data in `/mosquitto/data`; `mosquitto_passwd -c -b <file> <user> <password>` writes a salted hash. |
| **Subsonic API** | Navidrome, Airsonic, Gonic, Ampache... | HTTP `/rest/<method>.view` | Auth by `u`, then `t = md5(password + salt)` and `s` (or plain `p`). `ping` tests connectivity. The music-app standard (DSub, Symfonium, Feishin). |
| **DLNA / UPnP AV** | MiniDLNA, Jellyfin/Emby/Plex (DLNA mode), TVs, speakers | SSDP UDP 1900 multicast 239.255.255.250, then HTTP | `M-SEARCH` with `ST: urn:schemas-upnp-org:device:MediaServer:1` (or `MediaRenderer:1`). The reply's `LOCATION` is an XML description. Control is SOAP. |
| **Chromecast (Google Cast)** | Chromecasts, Google/Nest speakers, Cast TVs | mDNS `_googlecast._tcp`, TCP 8009 (TLS) | Players for Music Assistant and HA. |
| **AirPlay** | Apple TV, AirPlay speakers, shairport-sync | mDNS `_airplay._tcp` (HTTP) and `_raop._tcp` (RTSP audio) | Players for Music Assistant. |
| **Snapcast** | Snapserver/snapclient (multi-room audio) | Audio TCP 1704; control JSON-RPC 2.0 on TCP 1705 (newline-delimited) and HTTP/WebSocket 1780 (`/jsonrpc`) | `Server.GetStatus` returns groups, clients and streams. Fed by Mopidy, MPD, librespot or AirPlay. |
| **MPD protocol** | MPD, Mopidy (Mopidy-MPD) | TCP 6600, text lines | Server greets with `OK MPD <version>` *(to confirm on hardware)*, which is a free identify. |
| **Squeezebox (SlimProto)** | Lyrion Music Server and its players (squeezelite) | TCP/UDP 3483 | Ports can't be remapped; players expect 3483. |
| **CalDAV / CardDAV** | Radicale, Baïkal, Nextcloud | HTTP (WebDAV) | `/.well-known/caldav`. HA's `caldav` integration reads it. |
| **mDNS / DNS-SD** | almost everything above | UDP 5353 multicast 224.0.0.251 | Lets a scan find services without sweeping ports (see "Next for scan"). |
| **HA instance discovery** | Home Assistant | mDNS `_home-assistant._tcp` | TXT has `location_name`, `uuid`, `version`, `base_url`/`internal_url`. |

## Programs

### Media servers (movies, TV, music, photos)

| Program | Ports | API | Auth | No-login identify / check | Discovery | HA integration |
|---|---|---|---|---|---|---|
| **Jellyfin** | 8096 (HTTP), 8920 (HTTPS) | REST (OpenAPI) | `Authorization: MediaBrowser Token="<key>"` (legacy `X-Emby-Token`, `?ApiKey=`). API keys are admin-level. | `GET /System/Info/Public` → `ProductName`, `ServerName`, `Version`, `Id` | DLNA plugin (SSDP); UDP 7359 client discovery *(to confirm)* | `jellyfin` |
| **Emby** | 8096 / 8920 (**same as Jellyfin**) | REST (same ancestry as Jellyfin) | `X-Emby-Token`; header scheme is `Emby`, not `MediaBrowser` | `GET /System/Info/Public`. Tell it from Jellyfin by `ProductName` *(to confirm)* | DLNA | `emby` |
| **Plex** | 32400 (HTTP); GDM discovery UDP 32410/32412/32413 | REST (XML, or JSON with `Accept: application/json`) | `X-Plex-Token` header or query; tokens come from plex.tv. Plex's new docs call it "legacy" next to JWT. | `GET /identity` → `machineIdentifier`, `version` | GDM broadcast | `plex` |
| **Kodi** (player/media center) | 8080 HTTP, 9090 TCP/WebSocket | JSON-RPC 2.0: `POST /jsonrpc`, `ws://host:9090/jsonrpc`, raw TCP 9090 | Optional HTTP basic auth (web server username/password); must be enabled in Kodi settings | `{"jsonrpc":"2.0","method":"JSONRPC.Ping","id":1}` → `"pong"` | mDNS `_xbmc-jsonrpc-h._tcp` | `kodi` (push over WebSocket) |
| **Immich** (photos/videos) | 2283 | REST under `/api` | `x-api-key` header (user API key). First admin: `POST /api/auth/admin-sign-up` `{"email", "password", "name"}`, public only until set up (`GET /api/server/config` → `isInitialized`, public; deprecated in v3.2.0 for `getPublicConfig`, still served). Sign-in `POST /api/auth/login` `{"email", "password"}` → `accessToken`, sent as `x-immich-session-token` (or `Authorization: Bearer`). Keys: `GET /api/api-keys` (no secrets), `POST /api/api-keys` `{"name", "permissions": ["all"]}` (permissions required) → `secret` (shown only once), `DELETE /api/api-keys/{id}`. External libraries: `POST /api/libraries` `{"ownerId", "name", "importPaths"}` (admin; ownerId required); Immich's docs advise `:ro` mounts and scan daily by default | `GET /api/server/ping` → `{"res":"pong"}`. Old `/api/server-info/*` paths were removed in 1.118. | `/.well-known/immich` names the API path | `immich`: the form takes `url`, `api_key`, `verify_ssl` (stored as host, port, ssl, api_key, verify_ssl) |
| **PhotoPrism** | 2342 | REST | session/app passwords | *(to research)* | none | none built in. `PHOTOPRISM_READONLY` "disables features that require write permission for the originals folder"; `PHOTOPRISM_INDEX_SCHEDULE` takes cron or `@every 3h` ("" turns it off; version it arrived in to confirm); `PHOTOPRISM_AUTO_INDEX` is only the delay after WebDAV uploads |
| **Nextcloud** (files, photos, calendar) | 80/443 | WebDAV, OCS REST | app passwords | `GET /status.php` → `productname` *(to confirm)* | none | `nextcloud` |

### Music

| Program | Ports | API | Auth | No-login identify / check | Discovery | HA integration |
|---|---|---|---|---|---|---|
| **Music Assistant** | 8095 (UI + API), 8097 (audio stream server) | WebSocket at `/ws`; HTTP RPC: `POST /api` with `{"message_id","command","args"}` and `Authorization: Bearer <token>` (HEMB uses this; same commands). Docs served at `/api-docs` (2.7+). First admin: `POST /setup` `{username (2+), password (8+), display_name, device_name}`, 409 once an admin exists (2.10+). Sign-in: `POST /auth/login` `{provider_id: "builtin", credentials: {username, password}, device_name}` answers `token` (30-day sliding session). `GET /auth/me` tests a token. Providers: `config/providers` (`provider_domain`) lists, `config/providers/setup` (`provider_domain`) starts a setup flow whose steps are `{flow_id, step_id, type: form/external/progress/finish/abort, entries: [{key, type}], errors}`, `config/flows/submit` `{flow_id, values}` answers the form, `config/providers/remove` (`instance_id`). Form keys: Jellyfin `url`, `username`, `password` (dev builds first ask `auth_method`: `password`); Audiobookshelf `url`, `api_token`; Subsonic `baseURL`, `port`, `username`, `password` or `api_key`. | Long-lived token (Settings → Profile → Long-lived access tokens; expires, no auto-renew), or a session by user and password | Web page title on `/` *(to confirm the exact word)* | Its own player discovery: Chromecast, AirPlay, DLNA, Squeezebox, Sonos... | `music_assistant` |
| **Navidrome** | 4533 | Subsonic API `/rest/`, plus native `/api/` (JWT in `X-ND-Authorization: Bearer`) | Subsonic token+salt, or a password | `/rest/ping` answers with `"type":"navidrome"` and `serverVersion` (errors still return `subsonic-response`) *(confirm the no-login error body)* | none | none built in; through Music Assistant (Subsonic provider) |
| **Lyrion Music Server** (LMS, Squeezebox) | 9000 HTTP + JSON-RPC, 9090 CLI (telnet), 3483 SlimProto | JSON-RPC 1.0: `POST /jsonrpc.js` `{"method":"slim.request","params":[player,[cmd...]]}`; CLI text on 9090 | none by default (LAN) | `Server: Lyrion Music Server (...)` HTTP header, or `version ?` on the CLI | SlimProto UDP 3483 | `squeezebox` |
| **Mopidy** | 6680 HTTP, 6600 MPD (extension) | JSON-RPC 2.0: `POST /mopidy/rpc`, WebSocket `/mopidy/ws` | none; **listens on localhost only by default** (`http/hostname`) | `core.describe` / `core.playback.get_state` | mDNS `_mopidy-http._tcp` | through MPD (`mpd`) |
| **MPD** | 6600 | MPD text protocol | optional password command | greeting line *(to confirm)* | mDNS `_mpd._tcp` *(to confirm)* | `mpd` |
| **Snapcast** | 1704 audio, 1705 control, 1780 web/JSON-RPC | JSON-RPC 2.0 | none | `Server.GetRPCVersion` / `Server.GetStatus` on 1705 or `POST :1780/jsonrpc` | mDNS `_snapcast._tcp` *(to confirm)* | `snapcast` |
| **Audiobookshelf** (audiobooks, podcasts) | 13378 (Docker maps to container 80) | REST `/api`, Socket.io. First run (checked against 2.38): `GET /status` says `isInit`; `POST /init` `{newRoot: {username, password}}` makes the root user (500 once it exists); `POST /login` `{username, password}` answers `user.accessToken` and `user.id`; `POST /api/api-keys` `{name, userId, isActive}` answers `apiKey.apiKey` once (2.26+), `GET /api/api-keys` lists `apiKeys` without it; `GET/POST /api/libraries` `{name, folders: [{fullPath}], mediaType: book/podcast}` | `Authorization: Bearer <token>` (API key, or a session's access token) | `GET /ping` answers `{"success":true}`. Native installs listen on localhost only by default. | none | none built in; through Music Assistant (Audiobookshelf provider) |

### Media automation (requests, downloads)

| Program | Ports | API | Auth | No-login identify / check | HA integration |
|---|---|---|---|---|---|
| **Sonarr** (TV) | 8989 | REST `/api/v3` | `X-Api-Key` header or `apikey` query (key in Settings → General → Security) | `GET /ping` (no login, since 2023). `/api/v3/system/status` needs the key. | `sonarr` |
| **Radarr** (movies) | 7878 | REST `/api/v3` | `X-Api-Key` | `/ping` | `radarr` |
| **Lidarr** (music) | 8686 | REST `/api/v1` | `X-Api-Key` | `/ping` *(to confirm)* | `lidarr` |
| **Prowlarr** (indexers) | 9696 | REST `/api/v1` | `X-Api-Key` | `/ping` *(to confirm)* | none |
| **Jellyseerr / Seerr / Overseerr** | 5055 | REST `/api/v1` (docs at `/api-docs`) | `X-Api-Key`, or a cookie session | `GET /api/v1/status` (public) | `overseerr` *(to confirm the domain)* |
| **qBittorrent** | 8080 (WebUI) | REST `/api/v2/<group>/<method>` | Cookie (`SID`) from `POST /api/v2/auth/login`. Every method except login needs it, and `Referer`/`Origin` must match the host. | only the login page itself | `qbittorrent` |
| **Transmission** | 9091 | JSON-RPC at `/transmission/rpc` | Optional basic auth, plus CSRF: the first call gets **409** with an `X-Transmission-Session-Id` to resend. Settings live in `settings.json`; linuxserver copies its own only when there is none, then applies `USER`/`PASS` (login), `WHITELIST`, `HOST_WHITELIST` and `PEERPORT` on every start (its init-transmission-config script) | the 409 itself identifies it | `transmission` |

### Home: recipes, calendar

| Program | Ports | API | Auth | No-login identify / check | HA integration |
|---|---|---|---|---|---|
| **Mealie** | 9000 (UI and API on one port since v1; older installs had 3000 + 9000) | REST `/api` (OpenAPI at `/docs`) | `Authorization: Bearer <long-lived token>` (Profile → API Tokens). First start makes an admin `changeme@example.com` / `MyPassword` (only when there are no users; not settable by env, the `_DEFAULT_*` settings are internal). Sign-in `POST /api/auth/token`, **form** fields `username`, `password` → `access_token`. Tokens: listed in `GET /api/users/self` → `tokens` (name, id; never the value); `POST /api/users/api-tokens` `{"name"}` → `token` (shown only here, lasts 5 years); `DELETE /api/users/api-tokens/{id}`. Password: `PUT /api/users/password` `{"current_password", "new_password"}` | `GET /api/app/about` → `version` (no login); `GET /api/app/about/startup-info` → `is_first_login` (true while the first-start email still exists) | `mealie`: `host` (URL), `api_token`, `verify_ssl`; needs Mealie v3.2.0 or newer. Current images stop with "Illegal instruction" on a Core 2 Duo (no SSE4.2), seen on a live install, so the catalog asks for x86-64-v2 *(upstream cause to confirm)*. Profile page for tokens `/user/profile/api-tokens` *(to confirm)* |
| **Tandoor** | 8080 | REST `/api` | token | *(to research)* | none; Tandoor pushes its shopping list to an HA to-do list itself (its Home Assistant connector: HA URL with `/api`, a long-lived token, the to-do entity id) |
| **Radicale** | 5232 | CalDAV/CardDAV | htpasswd basic auth (bcrypt file; HEMB writes it from a one-off `httpd:2.4-alpine` container) | `GET /.web/` page says Radicale | `caldav` |
| **Baïkal** | 80 | CalDAV/CardDAV | digest/basic | *(to research)* | `caldav` |

### Backups

| Program | Ports | API | Auth | No-login identify / check | HA integration |
|---|---|---|---|---|---|
| **Backrest** | 9898 | Connect RPC (`POST /v1.Backrest/<Method>`, JSON); config in `config.json` (`BACKREST_CONFIG`), format in `proto/v1/config.proto` | none until a user is made (the page asks on first visit), then a login | `GET /` page says Backrest | none (hooks can call an HA webhook) |

Backrest facts HEMB relies on (checked against release 1.14.1, Nov 2026): it reads `config.json` at start; `version`
4 or later is accepted (older formats migrate up); a repository needs `guid` or `autoInitialize: true`, and
auto-initialize runs at start and **stops Backrest from starting if it fails** (so HEMB writes the config only once the
drive is mounted); repository `env` entries expand `${VAR}` from Backrest's own environment, so
`RESTIC_PASSWORD=${BACKREST_REPO_PASSWORD}` keeps the password out of the file. Don't set `RESTIC_PASSWORD` itself in
the container: in recent releases a repository password plus that variable stops Backrest at start (issue 1139). The
`latest` image is Alpine with `openssh` and `rclone`; SSH keys go in `/root/.ssh`.

### Voice (already in the catalog)

| Program | Port | Protocol | Identify |
|---|---|---|---|
| wyoming-piper | 10200 | Wyoming | `info.tts[].name` contains piper |
| wyoming-whisper / faster-whisper | 10300 | Wyoming | `info.asr[].name` contains whisper |
| wyoming-openwakeword | 10400 | Wyoming | `info.wake` present |
| echo-stt bridge | 10300 | Wyoming (asr + tts on one port) | `info.asr[].name` = parakeet |
| Home Assistant | 8123 | REST + WebSocket `/api/websocket` (sign in with `{"type":"auth","access_token":...}`; Assist pipelines, the entity registry and backups are websocket-only, confirmed on 2026.11.2: `backup/agents/info`, `backup/generate` {agent_ids, name, include_homeassistant, include_database} answers a job id at once, `backup/info` lists backups and `state` (`idle` when done) with `last_action_event`, `backup/delete` {backup_id}; local agent `backup.local` on a container, `hassio.local` on HAOS *(HAOS to confirm)*); config flows | `/manifest.json` (frontend, no login) *(to confirm)*; mDNS `_home-assistant._tcp` |

### Second pass: books, live TV, downloads, stats, transcoding

| Program | Ports | API / protocol | Auth | Identify used by `hemb scan` | Notes |
|---|---|---|---|---|---|
| **Kavita** | 5000 | REST, OPDS at `/api/opds/<key>` | per-user API key | page says Kavita | DietPi installs use 2036 |
| **Komga** | 25600 | REST, OPDS | user login | page says Komga | |
| **Calibre-Web** | 8083 | web, OPDS | user login (default admin/admin123: change it) | page says Calibre-Web | reads an existing Calibre `metadata.db` |
| **OwnTone** | 3689 (DAAP + JSON API + web), 3688 WebSocket | JSON API `/api/...`, DAAP, MPD | optional library password | `/api/config` has `websocket_port` | AirPlay/Chromecast outputs |
| **gonic** | 4747 | Subsonic | Subsonic login | `/rest/ping` says gonic *(to confirm)* | |
| **Tvheadend** | 9981 web/JSON API, 9982 HTSP | HTTP, HTSP | user login | `tvheadend` in page or headers | ports can't be turned off, only access-controlled |
| **ErsatzTV** | 8409 | M3U `/iptv/channels.m3u`, XMLTV `/iptv/xmltv.xml`, HDHomeRun emulation | none | page says ErsatzTV | feeds Jellyfin/Plex live TV |
| **Tunarr** | 8000 | M3U `/api/channels/m3u`, XMLTV `/api/xmltv.xml`, HDHomeRun emulation | none | page says Tunarr | successor to dizqueTV |
| **SABnzbd** | 8080 | `/api?mode=...` | API key, except `version` and `auth`. The key is `[misc] api_key` in sabnzbd.ini; SABnzbd makes a random one only when there is none (`OptionStr("misc", "api_key", create_api_key())` in cfg.py), so a key written before the first start is kept. The API works before the wizard is done (only the page redirects to it). Host check: IPs, localhost and `.local` names always pass; other names must be in `[misc] host_whitelist` (lowercase, no port) | page says SABnzbd | `sabnzbd`: `url`, `api_key` |
| **NZBGet** | 6789 | XML-RPC `/xmlrpc`, JSON-RPC `/jsonrpc` | HTTP basic auth | `realm="NZBGet"` in the login challenge *(to confirm)* | |
| **Deluge** | 8112 | web JSON-RPC at `/json` (`auth.login` with the password, then `web.connected`/`web.get_hosts`/`web.connect` to reach the daemon: Sonarr's DelugeProxy does this itself) | web password only, no user name (default `deluge`). `web.conf` holds `pwd_salt` and `pwd_sha1` = sha1(salt + password) (deluge/ui/web/auth.py); config files are two JSON objects, a version (`{"file": 2, "format": 1}` for web.conf, file 1 for core.conf) then the settings, and missing keys take Deluge's defaults. linuxserver copies its own core.conf only when there is none. core.conf: `download_location`, `listen_ports`, `random_port`, `enabled_plugins` (`Label`, which the *arr apps need for categories) | page says Deluge | `deluge`: talks to the daemon (`host`, `username`, `password` from the daemon's auth file, `port` 58846, `web_port`), not the web page |
| **Tautulli** | 8181 | `/api/v2?apikey=...&cmd=...` | API key (`[General] api_key`, made when empty). Every setting can come from a `TAUTULLI_<SETTING>` variable, read before config.ini and then locked in its page (`_from_env` in plexpy/config.py, master 2026-11) | page says Tautulli | `tautulli`: `url`, `api_key`, `verify_ssl` |
| **Jellystat** | 3000 | REST | API key | page says Jellystat | Jellyfin statistics |
| **Tdarr** | 8265 web, 8266 server (nodes), 8267 internal node | REST | optional login and `tapi_` keys | page says Tdarr | spreads transcodes across machines |
| **Unmanic** | 8888 | REST | none by default | page says Unmanic | single-machine transcoder |
| **Duplicati** | 8200 (tries the next port if taken) | REST | web password | page says Duplicati | same default port as MiniDLNA |

## Migration notes (`hemb migrate`)

- **What carries over between Plex and Jellyfin by itself:** media files stay where they are, and the new server
  re-fetches metadata and artwork from the same sources (TMDB/TVDB). Watch history, playlists, users and custom
  artwork don't.
- **Watch history:** JellyPlex-Watched syncs it between Plex and Jellyfin (several users too); Watchstate also
  pulls from Plex into Jellyfin or Emby; Trakt works as a go-between with a plugin on each side.
- **What `hemb migrate` calls** ([migrate.md](migrate.md)): Plex `GET /library/sections` (with `Accept:
  application/json`: `MediaContainer.Directory[]` with `title`, `type` movie/show/artist/photo, `Location[].path`)
  and `GET /accounts` (`MediaContainer.Account[]`, `id` 0 is the server itself; it lists accounts that have used
  this server, which should include Plex Home members and friends *(to confirm on a real server)*). Jellyfin
  `GET /Library/VirtualFolders` (`Name`, `CollectionType`, `Locations`), `POST /Library/VirtualFolders?name=&
  collectionType=&paths=...&refreshLibrary=true`, `GET /Users`, `POST /Users/New` with `{"Name", "Password"}`, and
  `GET /ScheduledTasks` (`Key` RefreshLibrary, `State` Running while it scans). Jellyfin's collection types have no
  photos: photo libraries become `homevideos`. Emby's `/Library/VirtualFolders` and `/Users` read the same way
  *(to confirm)*.
- **JellyPlex-Watched 9** (`luigi311/jellyplex-watched:9.0`, Docker Hub, 2026-11-04): reads
  `/app/config/config.yaml` (`YAML_FILE` in its Dockerfile); `dryrun` defaults to true; `run_only_once: true` runs
  one pass and exits. `JPW_SERVER_TOKENS` (a JSON object, server name → key) is applied before the config is
  checked (`_apply_credential_overrides`, a `mode="before"` validator in src/settings.py), so the YAML can leave
  `token` out. Library and user names that differ go in `library_mappings` / `user_mappings` (`canonical` plus
  `aliases` of `{server, library|username}`); same names match by themselves, case-insensitively. Its default
  type filters skip music and photo libraries.
- **Naming differences:** Jellyfin wants square brackets where Plex accepts curly ones (`{tmdb-...}`,
  `{edition-...}`), and multiple versions are named differently. Sonarr/Radarr's rename patterns can rewrite a
  library to either convention.

## Port collisions to handle

These programs share default ports, so a port alone never identifies anything:

- **8096**: Jellyfin and Emby (same API family; compare `ProductName`).
- **8080**: qBittorrent, Kodi, Tandoor, and many admin pages.
- **9000**: Mealie, Lyrion, Portainer.
- **8200**: Duplicati and MiniDLNA.
- **3000**: Jellystat, Homepage, Grafana and many dashboards.
- **9090**: Kodi's JSON-RPC TCP port and Lyrion's CLI.
- **10300**: wyoming-whisper and the echo-stt bridge (the Wyoming `info` answer tells them apart).

## Home Assistant config-flow fields HEMB fills

Read from each integration's `config_flow.py` (HA core, dev branch, 2026-11-17). HEMB fills a form's fields by
name, and a section's fields (Sonarr's collapsed "more options") from the same data; anything it doesn't send keeps
HA's default.

| Integration | User step fields |
|---|---|
| `sonarr` | `url`, `api_key`; section `more_options` with `verify_ssl` (default false) |
| `radarr` | `url` (default `http://127.0.0.1:7878`), `api_key` (optional: without it HA looks for Radarr on the network), `verify_ssl` |
| `qbittorrent` | `url`, `username`, `password`, `verify_ssl` (default true) |
| `caldav` | `url`, `username`, `password` (default ""), `verify_ssl` (default true) |
| `anthropic` | `api_key` only (checked on 2026.11.2: a wrong or unreachable key answers `cannot_connect` or `authentication_error`); the entry is titled `Claude` and makes a `Claude conversation` agent limited to the Assist tools (`llm_hass_api: [assist]`), plus a `Claude AI Task` |
| `jellyfin` | `url`, `username`, `password` |
| `mealie` | `host` (a URL), `api_token`, `verify_ssl`; Mealie v3.2.0 or newer |
| `immich` | `url`, `api_key`, `verify_ssl` |
| `mqtt` | on Home Assistant OS a menu first (`addon` or `broker`); `broker` step: `broker`, `port` (default 1883), `protocol` (default 3.1.1), `username`, `password`, section `other_settings` |
| `nzbget` | `host`, `username`, `password` (both optional), `port` (int, default 6789), `ssl`; section `more_options` with `verify_ssl` |

## Gotchas found

- **Localhost-only by default:** Mopidy's HTTP server and native (non-Docker) Audiobookshelf. A scan won't
  see them until their bind address is changed. HEMB should say this as a `manual` step with the setting name.
- **Fixed ports:** Lyrion's 9000/9090/3483 must be mapped 1:1 in Docker, because players are told those ports.
- **Keys with admin power:** Jellyfin API keys act as an administrator. HEMB should prefer HA's integration flow
  (HA stores the credential) over holding keys itself.
- **CSRF handshakes:** Transmission needs the 409 → session-id retry, and qBittorrent needs a matching `Referer`.
- **Keys and logins HEMB sets before first start** (used by the `api-ensure` links, [APP_STANDARD.md](APP_STANDARD.md)):
  - Sonarr, Radarr, Lidarr, Prowlarr: `<APP>__AUTH__APIKEY` (for example `SONARR__AUTH__APIKEY`) sets the API key;
    the apps bind their `Auth` settings section from the environment with `__` between levels (confirmed in
    source, [research](research/app-operations-2026-11-16.md) section 2). An existing install given the variable
    switches to that key, so programs holding the old key need it again.
  - qBittorrent: `WebUI\Password_PBKDF2="@ByteArray(<salt base64>:<hash base64>)"` under `[Preferences]` in
    `qBittorrent.conf`, PBKDF2-HMAC-SHA512, 100,000 rounds, 16-byte salt (algorithm from `src/base/utils/password.cpp`;
    the string layout confirmed by reproducing the well-known hash of the old default password `adminadmin`
    with salt `ARQ77eY1NUZaQsuDHbIMCA==`). qBittorrent 5 moves the login once into its own `[WebUI]` section as
    `Username` and `Password_PBKDF2` and ignores the old keys after that (seen 2026-12-05 in `MigrationVersion=12`
    files), so the login script writes whichever layout the file has. It saves its settings when it stops, so a new
    login is written while it's stopped. Its sign-in answers 204 (5.x) or 200 `Ok.` (older); wrong: 401, or 200 `Fails.`.
  - *arr download-client fields: `host`, `port`, `username`, `password`, and the category field `tvCategory`
    (Sonarr), `movieCategory` (Radarr), `musicCategory` (Lidarr; Readarr *(to confirm)*). Prowlarr applications:
    `prowlarrUrl`, `baseUrl`, `apiKey`, with top-level `syncLevel: fullSync` *(the schema's default level to confirm)*.
  - Jellyfin first run: `GET`/`POST /Startup/User` (`Name`, `Password`) and `POST /Startup/Complete`, open
    without a login only until the wizard is complete (`FirstTimeSetupOrElevated`, research section 2);
    `/System/Info/Public` says `StartupWizardCompleted`. Sign-in: `POST /Users/AuthenticateByName` (`Username`, `Pw`)
    with `Authorization: MediaBrowser Client=..., Device=..., DeviceId=..., Version=...` answers `AccessToken`; API
    keys: `POST /Auth/Keys?app=HEMB`, `GET /Auth/Keys` (`Items[].AppName`, `AccessToken`).
  - Logins (docs/logins.md), confirmed 2026-12-05 against the latest images (Jellyfin 12.4, Audiobookshelf 2.38,
    Sonarr 4, NZBGet, Mosquitto 2.1): Jellyfin `POST /Users/{id}/Password` (`NewPw`; an admin API key needs no
    `CurrentPw`) and `POST /Users/{id}` with the whole user to rename; Audiobookshelf `PATCH /api/users/{id}`
    (`username`, `password`) with the root user's API key; *arr `GET /api/v3/config/host` then
    `PUT /api/v3/config/host/{id}` with `authenticationMethod: forms`, `username`, `password`,
    `passwordConfirmation` (sign-in `POST /login` form: 302 to `/`, or to `/login?...loginFailed=true`); NZBGet's
    linuxserver image sets `NZBGET_USER`/`NZBGET_PASS` on every start; Mosquitto 2.1 runs as its `mosquitto` user
    (1883), so the password file must be readable by it, and `mosquitto_passwd -c` won't overwrite a file.
  - Home Assistant's Jellyfin integration asks for `url`, `username` and `password`.
  - Sonarr/Radarr Connect → Emby / Jellyfin: implementation `MediaBrowser`, fields `host`, `port`, `apiKey`,
    `updateLibrary`, `notify` *(field names to confirm)*.
  - Jellyfin libraries: `GET /Library/VirtualFolders`, `POST /Library/VirtualFolders?name=&collectionType=&paths=`,
    `DELETE /Library/VirtualFolders?name=`.
- **API churn:** Immich removed `/api/server-info/*` in 1.118. Identify paths need a test against real installs
  and should be easy to fix in data, which manifests already allow.

## What this means for HEMB's code

1. **One more probe shape covers most of the list:** an HTTP probe that can `POST` a JSON body and look for a
   word in the answer handles Kodi, Snapcast (1780), Mopidy, Lyrion, Music Assistant and Transmission (409
   counts as identified). A "line" probe (connect, optionally send a line, read one line) covers MPD,
   Snapcast 1705 and Lyrion's CLI. With those two, every program above can be identified from data alone.
2. **Discovery beyond port sweeps:** listen for mDNS (`_home-assistant`, `_esphomelib`, `_googlecast`,
   `_airplay`, `_raop`, `_xbmc-jsonrpc-h`, `_mopidy-http`) and send one SSDP `M-SEARCH`. That finds speakers,
   TVs and Cast devices, which have no fixed port to sweep, and they become **players** for Music Assistant.
3. **Credentials as files:** when a route needs a key (an *arr key for Jellyseerr, say), HEMB asks for it once
   and stores it beside the config (`keys/<component>`), never in `hemb.json` or the repo.
4. **Routes these protocols add:** Navidrome → Music Assistant (Subsonic), Jellyfin → Music Assistant
   (jellyfin), Snapcast/Chromecast/AirPlay/DLNA renderers → Music Assistant (players), Sonarr/Radarr → Jellyseerr,
   qBittorrent/Transmission → Sonarr/Radarr (download client), Radicale → HA (CalDAV), Immich → HA.
