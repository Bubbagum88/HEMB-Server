# Running the apps: settings APIs, reloads, paths, first keys and updates

Research for HEMB, 16 November 2026. Research only: no code was changed.

This builds on two existing documents and does not repeat them:

- `docs/protocols.md` in the repo: ports, auth schemes, no-login identify endpoints, HA integrations.
- `research/deployment-setups-2026-11-16.md`: where the apps run (Docker, HAOS, NAS, Proxmox) and the
  "connect to an existing app" idea.

This one covers the **operational side**: how HEMB changes an app's settings once it is running, how a change
takes effect, where config and data live, how paths line up between apps, how to get the first admin and API key
without clicking through a wizard, and what can go wrong on an update.

How sure each point is: things checked against the app's own source code or official docs today are stated
plainly. Things from experience that I could not confirm against a primary source are marked *(unconfirmed)*.
Everything should still be tried on a real install before a manifest depends on it.

---

## TL;DR

1. **There are only four ways to change an app's settings**, and every app in the list uses one or more of them:
   its REST/RPC API, its own CLI run inside the container, environment variables read at container start, or
   its config file. HEMB should describe which one each app uses **in the manifest**, and have one generic
   engine for each method, not one wrapper per app.
2. **Prefer, in order: pre-seed before first start, then the app's API, then its CLI, then a file edit with
   the app stopped.** Editing a config file while the app runs is unsafe for most of this list: qBittorrent,
   Plex, the *arr apps and Jellyfin all rewrite their own files and will overwrite or lose a live edit.
3. **HEMB can make the first API key itself for the *arr apps** (Sonarr, Radarr, Lidarr, Prowlarr) by setting
   `SONARR__AUTH__APIKEY` and friends before first start. That one change removes most of the "copy the API key
   from Settings > General" steps in today's manifests. Seerr, Jellyfin, Immich, Audiobookshelf, Home Assistant
   and Navidrome all have a first-run API (or env var) that creates the admin without the web wizard.
4. **App-to-app connections are almost all "ensure a named object exists" calls** (a download client in Sonarr,
   an app in Prowlarr, a Sonarr server in Seerr, a library in Jellyfin). One generic idempotent verb,
   `api-ensure` (list, match by name, create or update, then call the app's own test endpoint), covers nearly
   every `manual` link step in the catalog today.
5. **Paths: one container path for the same files, everywhere.** Today's catalog already mounts
   `{library_root}:/data` in the *arr apps and download clients, which is right. But Jellyfin mounts the library
   at `/media` and Backrest at `/media`, while Sonarr/Radarr/Plex see it at `/data/media`. That mismatch will
   break Sonarr/Radarr's "tell Jellyfin to rescan this folder" unless HEMB fills in **Map Paths From/To**. The
   simpler fix is to mount the library at `/data/media` in every container. Remote path mappings are only needed
   when a download client runs on another host or HEMB connects to an existing app with different mounts, and
   HEMB can compute them from its own mount table.
6. **Every change should go through one safe pipeline:** back up the app's config, apply, reload or restart as
   the manifest says, wait for the probe, re-check the routes, and roll back the config if the check fails.
7. **Updates are the biggest risk.** Several apps do one-way database migrations (Jellyfin 10.11, every *arr
   update, Immich, Nextcloud, Home Assistant), Nextcloud cannot skip major versions, and Jellyfin 10.11 refuses to
   upgrade from anything but 10.10.7. HEMB should pin image versions in a lock file, back up before every update,
   and treat the apps with known one-way or stepwise migrations as "ask first".

---

## 1. The four ways to change settings

| Method | How HEMB does it | Takes effect | Good for | Watch out for |
|---|---|---|---|---|
| **API** (REST, JSON-RPC, connect-rpc, WebSocket) | HTTP call with the app's key or session | Immediately for most settings; some (port, URL base, bind address) need a restart | Connections between apps, libraries, users, notifications | Needs a key or login first; API shape can change between versions |
| **CLI inside the container** | `docker exec <container> <cmd>` (Nextcloud `occ`, Navidrome `navidrome user ...`, HA's `ha` on HAOS) | Immediately | Apps whose official admin interface is a CLI (Nextcloud) | Must run as the right user (Nextcloud: `www-data`, uid 33, or 82 on Alpine images) |
| **Environment variables** | Written into the compose file or `.env`, then `docker compose up -d` (recreate, not restart) | On container (re)creation; some apps read them only on **first** start | Ports, bind addresses, first admin, first API key, pinned settings | Plex and Nextcloud ignore most of theirs after first run; a plain `docker restart` does not pick up new env |
| **Config file** | Template written before first start, or edited with the app stopped | Next start | Pre-seeding; settings with no API | Apps that rewrite their file on exit or on save will overwrite a live edit |

### Can the config file be edited while the app runs?

| App | Main config file (inside the container) | Edit while running? | After an edit |
|---|---|---|---|
| Sonarr / Radarr / Lidarr / Prowlarr | `/config/config.xml` (key, port, URL base, auth); everything else is in `sonarr.db` (SQLite) | **No.** The app rewrites `config.xml` when settings are saved. Never touch the `.db` | Restart. Or set the same values as env vars (below), which override the file |
| qBittorrent | `/config/qBittorrent/qBittorrent.conf` (linuxserver image) | **No.** It writes the file on exit, so a live edit is lost. The project's own recovery steps say to exit qBittorrent first | Start it again. Prefer `POST /api/v2/app/setPreferences`, which applies live |
| Jellyfin | `/config/config/system.xml`, `network.xml`, `encoding.xml`; libraries and users in `/config/data/jellyfin.db` (10.11+) | Not safely; the server rewrites them when settings change *(unconfirmed which ones it watches)* | Restart. Prefer `POST /System/Configuration` and the named config endpoints |
| Plex | `/config/Library/Application Support/Plex Media Server/Preferences.xml` | **No** (written by the server) *(unconfirmed in official docs; widely documented)* | Restart. Prefer `PUT /:/prefs?<name>=<value>` *(community-documented, not in Plex's published API docs)* |
| Seerr | `/app/config/settings.json` (path set by `CONFIG_DIRECTORY`; confirmed in source) | No; the app holds it in memory and writes it back | Restart. Prefer `/api/v1/settings/*` |
| Immich | No settings file by default (stored in Postgres). Optional `IMMICH_CONFIG_FILE` (JSON or YAML) | The file is read by the server; setting it makes the UI settings read-only | Changing the env var needs a container **recreate**. Whether file edits need a restart is not stated in the docs: assume restart |
| Home Assistant | `/config/configuration.yaml` and included YAML; UI-made config in `/config/.storage/` (JSON) | YAML: yes, then reload or restart. `.storage/`: **never** while HA runs | Check first (`POST /api/config/core/check_config`), then a reload service for that domain, or restart |
| Nextcloud | `/var/www/html/config/config.php` (+ any `*.config.php` beside it) | Technically read on each request, but use `occ config:system:set` instead | None for most keys |
| Navidrome | `navidrome.toml` (optional) or `ND_*` env vars | File only read at start | Restart |
| Audiobookshelf | Settings live in SQLite (`/config/absdatabase.sqlite`); env only sets paths and port | No file to edit | Settings via API apply live |
| Backrest | `/config/config.json` (via `BACKREST_CONFIG`) | Not safely: the app rewrites it, and the API refuses a stale write (see `modno` below) | Docs only say to restart after removing `users`; assume restart for file edits, prefer the API |
| Wyoming (Whisper, Piper, openWakeWord) | None: command-line arguments in the compose `command:` | n/a | Recreate the container; HA's Wyoming entry keeps working if host and port stay the same |

**Recommendation:** add a `config` block to the manifest (sketched in section 7) that says, per app, where its
config file is, whether it may be edited live (`live`, `stopped`, `never`), and what makes a change take effect
(`none`, `reload` with the call to make, `restart`, `recreate`). HEMB's engine then always does the safe thing
without knowing anything about the app itself.

---

## 2. Bootstrapping the first admin and API key without the web wizard

Today most manifests end with a `manual` step: "open the app, create the admin, copy the API key". Most of that
can go. The ladder, best first:

1. **Pre-seed before first start** (env var or config file). HEMB generates the secret, stores it in
   `secrets/<id>.<name>` as it already does, and the app starts already configured. Nothing to read back.
2. **First-run API.** Most apps accept an unauthenticated "create the first admin" call until one exists.
3. **Read what the app generated** from its config file (stopped or read-only), e.g. Seerr's `settings.json`.
4. **Manual**, with the exact page.

| App | First admin | First API key or token | Rung |
|---|---|---|---|
| **Sonarr, Radarr, Lidarr, Prowlarr** | Set `Method=Forms` and `Required=Enabled` via env, then the login is set via `PUT /api/v3/config/host` (`/api/v1` for Lidarr/Prowlarr) with username, password and passwordConfirmation *(unconfirmed field names; check against `/api/v3/config/host` GET)*. Sonarr's development branch adds `SONARR__AUTH__INITIALUSERNAME` / `INITIALPASSWORD` (seen in source, not yet in Radarr, Lidarr or Prowlarr, and possibly not yet released) | **`<APP>__AUTH__APIKEY`** env var, e.g. `SONARR__AUTH__APIKEY=<32 hex chars>`. Confirmed in source: all four apps bind the `Sonarr:Auth` (etc.) config section with ASP.NET's env provider, so `__` separates the levels. Same for `__SERVER__PORT`, `__SERVER__URLBASE`, `__SERVER__BINDADDRESS`, `__AUTH__METHOD`, `__AUTH__REQUIRED`, `__APP__INSTANCENAME`, `__LOG__LEVEL`, `__POSTGRES__*` | 1 |
| **qBittorrent** | User `admin`. Since 4.6.1 the first password is random and printed only in the log | No API key: cookie login (`POST /api/v2/auth/login`). HEMB can pre-seed `WebUI\Password_PBKDF2` in `qBittorrent.conf` before first start. The format, from qBittorrent's source, is PBKDF2-HMAC-SHA512, 100,000 iterations, 16-byte random salt, stored as `@ByteArray(<salt base64>:<hash base64>)` *(the exact string layout is from experience; the algorithm and counts are confirmed in `src/base/utils/password.cpp`)*. Alternative: read the temporary password from the log once, log in, and set a new one with `setPreferences` (`web_ui_password`) | 1, else 3 |
| **Jellyfin** | Startup wizard API: `POST /Startup/Configuration`, `GET`/`POST /Startup/User`, `POST /Startup/RemoteAccess`, `POST /Startup/Complete`. Confirmed in source (10.11 branch): allowed without login **only until the wizard is complete** (`FirstTimeSetupOrElevated` policy) | Log in with `POST /Users/AuthenticateByName` (header `Authorization: MediaBrowser Client="HEMB", Device="hemb", DeviceId="...", Version="..."`), then `POST /Auth/Keys?app=HEMB` and read it back from `GET /Auth/Keys`. Keys are admin-level | 2 |
| **Plex** | Needs a plex.tv account: `PLEX_CLAIM` env var with a token from plex.tv/claim. It is read **only on first run** (pms-docker README), and the token is short-lived (commonly 4 minutes; *unconfirmed*), so HEMB must ask for it just before install | The server's own token ends up in `Preferences.xml` as `PlexOnlineToken` *(unconfirmed in docs)*. HEMB can read it with the server stopped, or ask the person for an `X-Plex-Token`. `ALLOWED_NETWORKS` lets the LAN in without a token; it is also first-run only | 1 (claim) + 3 |
| **Seerr** | Must sign in with a Jellyfin, Emby or Plex admin: `POST /api/v1/auth/jellyfin` with the Jellyfin URL, username and password during setup *(unconfirmed body fields)* | `main.apiKey` in `/app/config/settings.json` (confirmed in source); readable via `GET /api/v1/settings/main` once signed in | 2 then 3 |
| **Immich** | `POST /api/auth/admin-sign-up` (only works while no admin exists) | Log in (`POST /api/auth/login`), then `POST /api/api-keys` with a name and permissions *(unconfirmed field names; Immich 2.x added scoped permissions)* | 2 |
| **Home Assistant** (HA Container only; HAOS is connect-only) | Onboarding API, confirmed in source: `POST /api/onboarding/users` (name, username, password, client_id, language) returns an `auth_code`; then `core_config`, `analytics`, `integration` steps. 403 once done | Exchange the auth_code at `/auth/token` for a refresh token, then the WebSocket command `auth/long_lived_access_token` (`client_name`, `lifespan` in days). HA does not keep a copy, so save it at once | 2 |
| **Nextcloud** | `NEXTCLOUD_ADMIN_USER` + `NEXTCLOUD_ADMIN_PASSWORD`, only honoured together **and** with the full database variables set, on first install (README). All have `_FILE` variants for secrets | App password: `occ user:auth-tokens:add <user>` *(unconfirmed exact name; older versions used `user:add-app-password`)* | 1 |
| **Navidrome** | Web form on first visit. Navidrome has an `ND_DEVAUTOCREATEADMINPASSWORD` option (confirmed in `conf/configuration.go`), but it is a developer option: use it only for the first start, then remove it. `navidrome user` CLI is an alternative *(unconfirmed)* | Subsonic uses the user's password (salted token); no separate key | 1 or 4 |
| **Audiobookshelf** | `POST /init` with `newRoot` (username, password) while `GET /status` says not initialised *(unconfirmed body shape)* | Since 2.26: API keys under Settings > API Keys and an API for them, plus JWT access/refresh tokens; the old non-expiring user tokens are deprecated (removal no earlier than 30 Sept 2025). **Use API keys**, not user tokens | 2 |
| **Backrest** | Prompts on first visit. HEMB can pre-seed `config.json` with `instance` and `auth.users` (bcrypt hash) before first start *(field names unconfirmed; check `proto/v1/config.proto`)* | No API key; HTTP basic auth with that user | 1 |
| **Wyoming** | None | None | n/a |

**What HEMB should do:** add `generate: true` secrets for every *arr API key and pass them as env vars. This turns
"Prowlarr > Settings > Apps > add Sonarr with Sonarr's API key" from a manual step into an API call HEMB can make
the moment both apps are up, because HEMB already knows both keys. Do the same for the first admin of each app,
using one household admin username and a generated password that the web wizard shows once (the passwords page in
the wizard design is the natural place).

---

## 3. Connections between apps (the hooks and APIs that change settings)

### 3.1 Connections HEMB makes

Nearly every link step in the catalog creates one named object inside the consumer app. These are the calls.
All *arr endpoints are `/api/v3` for Sonarr and Radarr and `/api/v1` for Lidarr and Prowlarr; all take
`X-Api-Key`.

| Route | Call | Notes |
|---|---|---|
| Download client → Sonarr/Radarr/Lidarr | `GET /downloadclient/schema` → pick `implementation: "QBittorrent"` (or `Transmission`, `Deluge`, `Sabnzbd`, `Nzbget`), fill `fields[]` (`host`, `port`, `username`, `password`, `tvCategory`/`movieCategory`/`musicCategory`), then `POST /downloadclient/test`, then `POST /downloadclient` | The `fields` array is `[{name, value}]`, so HEMB fills a template from the schema rather than sending a flat object. Give it a fixed name like "qBittorrent (HEMB)" so re-runs find it |
| Root folder → *arr | `POST /rootfolder {"path":"/data/media/tv"}` | Fails if the folder doesn't exist or isn't writable by PUID: create it first |
| Remote path mapping → *arr | `POST /remotepathmapping {"host":"<client host as entered>","remotePath":"<client's path>","localPath":"<this app's path>"}` | Only when paths differ (section 4) |
| Sonarr/Radarr/Lidarr → Prowlarr | In **Prowlarr**: `GET /api/v1/applications/schema`, `implementation: "Sonarr"`, fields `prowlarrUrl`, `baseUrl`, `apiKey`, `syncCategories`; `POST /api/v1/applications/test`, then `POST /api/v1/applications` | Prowlarr then pushes indexers into the app by itself. Use the in-Docker hostnames (`http://sonarr:8989`) when both are on HEMB's network, the LAN address otherwise |
| Download client → Prowlarr | `POST /api/v1/downloadclient` (same shape) | Only needed for Prowlarr's own manual searches |
| Media server rescan → Sonarr/Radarr ("Connect") | `POST /notification` with `implementation: "PlexServer"` or `"MediaBrowser"` (Emby/Jellyfin), `onDownload`/`onUpgrade`/`onRename` true, host, port, API key/token, **`mapFrom` / `mapTo`** | Confirmed in Sonarr source: both the Plex and Emby/Jellyfin connections have "Map Paths From/To" fields. Needed whenever the media server sees the library at a different path |
| Sonarr/Radarr → Seerr | `POST /api/v1/settings/sonarr` and `/settings/radarr` with hostname, port, apiKey, `activeProfileId`, `activeDirectory`, `is4k`, `isDefault` *(unconfirmed exact fields)*; Seerr has `POST /api/v1/settings/sonarr/test` to list profiles and folders first | Profile id and root folder must come from that test call |
| Jellyfin/Plex → Seerr | Done during Seerr's own sign-in (section 2) | |
| Libraries → Jellyfin | `POST /Library/VirtualFolders?name=Movies&collectionType=movies&paths=/data/media/movies&refreshLibrary=true` | `GET /Library/VirtualFolders` to check first |
| Libraries → Plex | `POST /library/sections?name=Movies&type=movie&agent=tv.plex.agents.movie&scanner=Plex%20Movie&language=en-US&location=/data/media/movies` *(community-documented; not in Plex's published API docs)* | Partial scan: `GET /library/sections/<id>/refresh?path=<folder>` |
| Libraries → Audiobookshelf | `POST /api/libraries` with name, folders, mediaType (`book`/`podcast`) | |
| Libraries → Immich | External library: `POST /api/libraries` with `importPaths` *(unconfirmed exact fields in 2.x)* | Immich's own uploads need no setup |
| Folders → Navidrome | `ND_MUSICFOLDER` env (single library); 0.58+ supports several libraries via the UI/API *(unconfirmed API)* | |
| Anything → Home Assistant | Config flows, which HEMB already does (`ha-integration` verb) | HA keeps the credential, which is safer than HEMB holding admin keys |
| Wyoming → HA | Config flow `wyoming` with host/port (already in the catalog). HA also discovers Wyoming over zeroconf *(unconfirmed for the Docker images)* | |
| Backrest repo and plan | connect-rpc: `POST /v1.Backrest/AddRepo`, `GetConfig` / `SetConfig` (all confirmed in `proto/v1/service.proto`), `Backup` with `{"value":"<plan id>"}` (documented as stable). Only `Backup` and `GetOperations` are promised stable by the docs | `SetConfig` refuses a write whose `modno` doesn't match the current config ("config modno mismatch, reload and try again", confirmed in source). So: GetConfig → change → SetConfig with the same modno |
| qBittorrent categories and save path | `POST /api/v2/torrents/createCategory` (`category`, `savePath`), `POST /api/v2/app/setPreferences` with `json={"save_path":"/data/downloads/torrents"}` | Session cookie + matching `Referer` |
| Nextcloud settings | `occ config:system:set trusted_domains 1 --value=<host>`, `occ app:install <app>` | `NEXTCLOUD_TRUSTED_DOMAINS` only helps on first install |

### 3.2 Events the apps send out (webhooks and hooks)

HA is HEMB's hub, so the generic answer is: **point every app's webhook at a Home Assistant webhook trigger**
(`POST http://<ha>:8123/api/webhook/<id>`), and let HA automations (or Awexa) announce failures. HEMB only has to
create the webhook in the app and the matching automation in HA.

| App | Outgoing events | How to set it up by API |
|---|---|---|
| Sonarr/Radarr/Lidarr/Prowlarr | "Connect": Webhook, plus dozens of services (Discord, Gotify, ntfy, Apprise, Plex, Jellyfin...). Events: grab, download, upgrade, rename, health issue, app update | `POST /notification` with `implementation: "Webhook"`, `url`, `method` |
| qBittorrent | "Run external program" on add and on finish (`autorun_program`) | `setPreferences` *(no HTTP webhook built in)* |
| Jellyfin | Webhook plugin (official repo) | Install via `POST /Packages/Installed/Webhook`, then configure the plugin *(plugin config API unconfirmed)* |
| Plex | Webhooks (needs Plex Pass) | Set in the plex.tv account, not on the server |
| Seerr | Notification agents including Webhook (JSON template) | `POST /api/v1/settings/notifications/webhook` *(unconfirmed path)* |
| Immich | No outgoing webhooks *(as far as I found)*. Poll the API or use HA's `immich` integration | |
| Home Assistant | Can call anything (`rest_command`, notify) | |
| Nextcloud | `webhook_listeners` app (Nextcloud 30+) *(unconfirmed version)*; Flow | `occ` |
| Navidrome | None built in (plugin system in recent versions) | |
| Audiobookshelf | Notifications through an Apprise server | API |
| Backrest | Hooks per repo or plan: Command, Discord, Slack, Gotify, Shoutrrr, Healthchecks; conditions `CONDITION_SNAPSHOT_START/END/SUCCESS/ERROR/WARNING`, prune, check and forget events, `CONDITION_ANY_ERROR`; error policy ignore/cancel/fatal (confirmed in docs) | Through `SetConfig`. Shoutrrr can post to a generic webhook, so it can reach HA |
| Wyoming | None | |

### 3.3 Recommendation: one generic "ensure" verb, not wrappers

Every row in 3.1 is "make sure an object with this name exists with these values". A single verb can do that
from data:

```json
{"verb": "api-ensure",
 "base": "http://{host}:{port}/api/v3", "auth": {"header": "X-Api-Key", "secret": "sonarr.api_key"},
 "collection": "/downloadclient", "match": {"name": "qBittorrent (HEMB)"},
 "schema": "/downloadclient/schema", "pick": {"implementation": "QBittorrent"},
 "fields": {"host": "{provider.host}", "port": "{provider.port}", "username": "admin",
            "password": "{secret:qbittorrent.password}", "tvCategory": "tv"},
 "test": "/downloadclient/test"}
```

The engine: GET the collection, find by `match`; if missing, build the body (from `schema` + `pick` + `fields`
when there is a schema, otherwise from a plain `body`), POST it; if present and different, PUT it; then call
`test` if given. That keeps HEMB true to "few custom APIs": the knowledge is in the manifest, and the same verb
works for Prowlarr apps, Seerr services, Jellyfin libraries, Audiobookshelf libraries and notifications. Small
auth adapters are still needed (API-key header, bearer, cookie login with Referer for qBittorrent, Jellyfin's
`MediaBrowser` header, Backrest's basic auth plus `modno`), and those are a short, fixed list.

---

## 4. Where config and data live, and how paths line up

### 4.1 Container paths (official or linuxserver images, as HEMB's catalog uses today)

| App | Config/state (container) | Media or data (container) | Database | Must be on local disk? |
|---|---|---|---|---|
| Sonarr/Radarr/Lidarr/Prowlarr | `/config` (`config.xml`, `*.db`, `Backups/`) | `/data` (HEMB: `{library_root}`) | SQLite (or Postgres via `__POSTGRES__*`) | Yes: SQLite on NFS/SMB corrupts |
| qBittorrent | `/config/qBittorrent/` (conf, `BT_backup/` resume data) | `/data/downloads` | none | Config yes |
| Jellyfin | `/config` (`config/`, `data/jellyfin.db`, `metadata/`, `plugins/`), `/cache` | HEMB: `/media` today (**see 4.3**) | SQLite (EF Core since 10.11) | Yes |
| Plex | `/config/Library/Application Support/Plex Media Server/` | `/data/media` | SQLite | Yes |
| Seerr | `/app/config` (`settings.json`, `db/`, `logs/`) | none | SQLite (or Postgres) | Yes |
| Immich | none (server is stateless) | `/data` (uploads, thumbs, encoded video, `library/`) | Postgres at `/var/lib/postgresql/data` | **Postgres yes**; uploads may be on a NAS |
| Home Assistant | `/config` | none | SQLite `home-assistant_v2.db` (recorder) | Yes |
| Nextcloud | `/var/www/html` (code + `config/`), data `/var/www/html/data` | user files in data | Postgres | DB yes |
| Navidrome | `/data` (`navidrome.db`, cache) | `/music` (read-only) | SQLite | Yes |
| Audiobookshelf | `/config` (SQLite), `/metadata` (covers, cache, backups) | `/audiobooks`, `/podcasts` | SQLite | Yes |
| Backrest | `/config/config.json`, `/data` (oplog), `/cache` (restic cache) | whatever it backs up | SQLite oplog | Yes |
| Wyoming | `/data` (downloaded models) | none | none | No |

On the host, HEMB's catalog puts each app's state under `{data_dir}/<id>`, which makes "back up an app's config"
and "move an app to another machine" a single folder each. Keep that rule.

### 4.2 How path mapping works between apps

The problem: Sonarr asks qBittorrent where a download landed, and qBittorrent answers with **its own** path.
Sonarr then has to find that file at **its own** path. If the two containers mount the folder differently, Sonarr
can't find the file ("No files found are eligible for import") or copies instead of moving.

There are three fixes, best first:

1. **Same mount, same container path in both** (the TRaSH Guides layout): one parent folder holding both
   `media/` and `downloads/`, mounted as `/data` in every *arr app and download client. Then paths match
   exactly, and because it is one filesystem, imports are **hardlinks or instant moves** instead of copies. HEMB's
   catalog already does this with `{library_root}:/data`.
2. **Remote path mapping** in the *arr app (Settings > Download Clients > Remote Path Mappings), when the
   download client is on another host or mounts differently: "when client `<host>` says `remotePath`, look in
   `localPath`". The host must match exactly what is typed in the download client's settings.
3. **Map Paths From/To** on the Plex and Jellyfin/Emby notifications in Sonarr/Radarr, when the media server
   sees the library at a different path than the *arr app (confirmed in Sonarr source).

Hardlinks only work inside **one filesystem and one mount**: two separate bind mounts (`/tv` and `/downloads`)
of folders on the same disk still look like two filesystems to the container, so the move becomes a copy.
That is why the single `/data` mount matters. Across NFS/SMB, hardlinks work only if both paths are on the same
export *(depends on the NAS)*.

Permissions are the other half: every container that writes these folders should run as the same PUID/PGID
(HEMB already passes `{puid}`/`{pgid}`), and the folders should be created owned by them. Seerr runs as 1000 and
the Jellyfin image runs as root unless told otherwise; mixed owners cause "access denied" on import.

### 4.3 A concrete problem in today's catalog

| App | Library seen at |
|---|---|
| Sonarr, Radarr, Lidarr, qBittorrent, Prowlarr | `/data/media/...` (via `{library_root}:/data`) |
| Plex | `/data/media` (via `{media_dir}:/data/media:ro`) — matches |
| **Jellyfin** | **`/media`** (via `{media_dir}:/media:ro`) — does not match |
| Backrest | `/media` and `/hemb-data` — fine for backups, but restores and any path shown to the user differ |
| Navidrome, Audiobookshelf | `/music`, `/audiobooks`, `/podcasts` — fine, nothing passes paths to them |

When Sonarr tells Jellyfin "rescan `/data/media/tv/Show`", Jellyfin has no such folder and the targeted rescan
silently does nothing. Two fixes: change Jellyfin's mount to `{media_dir}:/data/media:ro` (simplest, and its
libraries become `/data/media/movies` like Plex's), or have the link step set `mapFrom=/data/media`,
`mapTo=/media`. **Recommendation: one container path for the library across every app (`/data/media`),** and
keep Map Paths for "connect to an existing Jellyfin" where HEMB doesn't control the mounts.

### 4.4 Recommendation: HEMB computes path translations from its own mount table

HEMB writes every compose file, so it knows each container's mounts (host path → container path) and, for
existing apps, can ask the person or read the app's own settings (the *arr root folders, Jellyfin's
`/Library/VirtualFolders`, qBittorrent's `save_path`). With that table HEMB can:

- translate any host path to any app's container path and back;
- notice when two apps on the same host see the same files at different paths, and either fix the mount or fill in
  a remote path mapping or Map Paths automatically;
- **check** the layout instead of trusting it: create a test file as PUID in the downloads folder, hardlink it
  into the media folder and compare inode numbers. If the link fails, tell the person hardlinks won't work (and
  why) before they find out from a full disk;
- refuse to put SQLite or Postgres state on a network share (the deployment research already flags this);
- rewrite every stored path in one go for the planned `hemb migrate`, using the same table.

Store it per component in the manifest as named mounts (for example `"mounts": {"library": "/data/media",
"downloads": "/data/downloads", "config": "/config"}`) so routes can refer to `{provider.mount.downloads}`.

---

## 5. Applying a change safely: reload versus restart

| App | Reload without restart | Restart method | Needs restart for |
|---|---|---|---|
| Sonarr/Radarr/Lidarr/Prowlarr | Most settings via API apply live | `POST /api/v3/system/restart` (`/api/v1` for Lidarr/Prowlarr) or container restart | Port, URL base, bind address, SSL, auth method *(the UI warns "requires restart")* |
| qBittorrent | `setPreferences` applies live, including WebUI port (you then reconnect on the new port) | Container restart (`POST /api/v2/app/shutdown` + restart policy) | Edits to the `.conf` |
| Jellyfin | Most config endpoints apply live; libraries rescan on demand (`POST /Library/Refresh`) | `POST /System/Restart` *(in Docker this exits and relies on the restart policy; unconfirmed)* | Network settings (ports, base URL), plugin installs |
| Plex | Prefs via API apply live; `GET /library/sections/<id>/refresh` | Container restart | Some network prefs |
| Seerr | Settings API applies live | Container restart | Env changes |
| Immich | System config via admin API (`PUT /api/system-config`) applies live, unless `IMMICH_CONFIG_FILE` is set | `docker compose up -d` (recreate for env changes, per Immich docs) | Env vars, config file |
| Home Assistant | Config check first (`POST /api/config/core/check_config`). Many YAML domains have `<domain>.reload` services (automation, script, scene, template, group, input_*, and "YAML configuration reloading" in Developer tools) *(exact list varies by release)*; integrations set up by UI reload via `config_entries` | `homeassistant.restart` service | `configuration.yaml` core keys, new integrations set up in YAML |
| Nextcloud | `occ` changes apply live | Container restart rarely needed | PHP settings |
| Navidrome | Scans via Subsonic `startScan` | Container restart | Every config change |
| Audiobookshelf | API settings apply live | Container restart | Env (port, paths) |
| Backrest | `SetConfig` applies live | Container restart | File edits (assume) |
| Wyoming | n/a | Recreate (`docker compose up -d`) | Model, language, voice |

### Recommendation: one apply pipeline for every change

1. **Snapshot** the app's config: copy `{data_dir}/<id>` (stop the container first if it holds SQLite open and
   the app has no backup call), or use the app's own backup (`POST /api/v3/command {"name":"Backup"}` in the
   *arr apps, HA backups, Seerr/Jellyfin/ABS have backup features *(per-app API unconfirmed)*). Keep the last few.
2. **Apply** with the method the manifest names, in the preferred order (API, CLI, env + recreate, file with the
   app stopped).
3. **Take effect** as the manifest says: nothing, a reload call, a restart, or a recreate. HA always gets a
   config check before a reload or restart.
4. **Wait** for the component's `wait-for` probe.
5. **Re-check** that component's routes (`hemb check` already does route checks).
6. **Roll back** the snapshot automatically if 4 or 5 fail, and say what failed.

Also: write files atomically (temp file + rename), keep ownership PUID/PGID, never edit a file the manifest marks
`never`, and log every change so the dashboard can show "what HEMB changed and when".

---

## 6. Updates and version-change risks

### 6.1 Per app

| App | Risk on update | Known one-way or stepwise changes | Suggested policy |
|---|---|---|---|
| **Jellyfin** | High | 10.11 (released 19 Oct 2025) moved the library database to EF Core (`library.db` → `jellyfin.db`). Must be on **10.10.7** first (10.9.11 "may be fine"; anything else "WILL fail"); the migration can take **hours** on a big library; **no downgrade** except restoring a backup made before the upgrade (all from the official release post). Plugins break across minor versions | Ask first; back up `/config`; pin minor version |
| **Plex** | Low–medium | Auto-updates inside the image on restart unless `VERSION` is pinned *(unconfirmed for current image)*; feature changes are account-side (remote streaming needs Plex Pass since 2025) | Auto, with backup |
| **Sonarr/Radarr/Lidarr/Prowlarr** | Medium | Every update can migrate the SQLite DB with no downgrade. Big jumps (Sonarr v3 → v4) changed profiles and APIs. linuxserver `:latest` follows the stable branch. Sonarr's develop branch now has OIDC and initial-user options, so a v5 is coming *(timing unknown)* | Auto for patch versions; ask for majors; the apps keep their own `Backups/` folder |
| **qBittorrent** | Medium | 5.0 renamed API calls (`torrents/pause`/`resume` → `stop`/`start`, Web API 2.11) *(unconfirmed exact version numbers)*; libtorrent 2.x vs 1.2 builds differ in performance on some systems | Ask for majors; the *arr apps must be new enough for the API |
| **Seerr** | Medium | Jellyseerr and Overseerr merged into Seerr (catalog note: February 2026); the merge migrates their data, and fixes for that migration were still landing in v3.2–v3.5 (latest v3.5.1, 21 Oct 2026). The catalog already installs `ghcr.io/seerr-team/seerr` | Pin; back up `/app/config` |
| **Immich** | **High** | Frequent breaking releases that require editing the **compose file** itself (new database image, VectorChord replacing pgvecto.rs, removed endpoints like `/api/server-info/*` in 1.118). The image tag is `IMMICH_VERSION` in `.env`, and the compose file must match the release | Never auto. HEMB should treat an Immich update as "fetch the new official compose for that version, diff, apply" |
| **Home Assistant** | Medium–high | Monthly releases with a "Backward-incompatible changes" section; integrations get removed or move from YAML to UI; Core and Supervised installs lost support after 2025.12 (deployment research). HAOS can take a backup before an update | Ask; HAOS is managed by HA itself, HEMB only reminds |
| **Nextcloud** | **High** | **Cannot skip major versions** (README: 14 → 16 must go 14 → 15 → 16). The image runs the upgrade on start when the volume and image versions differ. Apps can be disabled by an upgrade if incompatible | Pin the major tag (`nextcloud:30-apache`), step one major at a time, back up DB + config first |
| **Postgres** (inside Immich and Nextcloud) | High | A major Postgres version change needs dump and restore; just changing the image tag fails to start | Pin; never change the major automatically |
| **Navidrome** | Low–medium | Big releases have changed the scanner and forced full rescans, and added multi-library *(versions unconfirmed)* | Auto, with backup |
| **Audiobookshelf** | Medium | 2.26 changed authentication: everyone must log in again; old tokens deprecated (removal no earlier than 30 Sept 2025); `TOKEN_SECRET` env var removed. Third-party apps needed updates | Ask for minors that mention auth or migrations |
| **Backrest** | Low | Config file has a `version` field and migrates itself (confirmed in `config.proto`); restic itself is bundled | Auto, with backup of `config.json` |
| **Wyoming** | Low | Model names and arguments occasionally change | Auto |

### 6.2 Recommendation: an update policy, not `:latest`

- **Pin every image** in a lock file HEMB owns (tag + digest), written at install. `:latest` in the catalog
  stays as "what to resolve at install time", not what runs forever. This also makes reinstalls on a rebuilt
  server repeatable.
- **Per-component update policy in the manifest:** `auto` (patch releases), `ask` (minor/major), `manual`
  (Immich, Nextcloud majors, Postgres majors), plus `steps` for stepwise upgrades (Nextcloud one major at a time,
  Jellyfin via 10.10.7).
- **Every update goes through the apply pipeline** in section 5: snapshot (with the container stopped for
  SQLite apps), pull, recreate, wait, route check, roll back to the old digest and the snapshot if it fails. A
  rollback only works if the snapshot was taken **before** the new version touched the database, which is why
  the snapshot step comes first.
- **Read the release notes** before an `ask` update and surface lines with "breaking", "migration", "removed" or
  "requires" to the person. The catalog-refresh job already planned in `docs/design.md` can do this.
- **Watch the APIs HEMB depends on**: each manifest's identify and `api-ensure` paths are exactly the things that
  break across versions (Immich 1.118 is the example). Run `hemb check` after every update so a moved endpoint
  shows up as a broken route, not a silent failure.
- **Leave Watchtower-style auto-updaters out**, or detect them and warn: they update behind HEMB's back and skip
  the snapshot.

---

## 7. Putting it together: what to add to the manifest

A sketch only, to show the shape. Field names are suggestions.

```json
"config": {
  "files": [{"path": "/config/config.xml", "format": "xml", "edit": "stopped"}],
  "env": {"SONARR__AUTH__APIKEY": "{secret:api_key}", "SONARR__AUTH__METHOD": "Forms",
          "SONARR__AUTH__REQUIRED": "Enabled"},
  "apply": {"api": "none", "env": "recreate", "file": "restart"},
  "restart": {"verb": "http", "method": "POST", "url": "http://{host}:{port}/api/v3/system/restart"},
  "backup": {"verb": "http", "method": "POST", "url": "http://{host}:{port}/api/v3/command",
             "body": {"name": "Backup"}},
  "state": [{"path": "{data_dir}/sonarr", "local_disk": true}]
},
"auth": {"kind": "header", "header": "X-Api-Key", "secret": "api_key"},
"mounts": {"library": "/data/media", "downloads": "/data/downloads"},
"update": {"policy": "ask-major", "one_way_migrations": true}
```

With these four blocks (`config`, `auth`, `mounts`, `update`) plus the `api-ensure` verb, HEMB's engine can
bootstrap keys, connect apps, apply changes safely and update without any per-app Go code, which keeps to the
design rule.

### Suggested order of work

1. Generate and pass the *arr API keys as env vars; replace the Prowlarr and download-client manual steps with
   `api-ensure`. Biggest win, smallest change.
2. Fix the Jellyfin (and Backrest) mount to `/data/media`, and add the hardlink check.
3. First-run admin APIs for Jellyfin, Immich, Audiobookshelf, Seerr and qBittorrent's pre-seeded password.
4. The apply pipeline (snapshot, apply, wait, check, roll back), used first by `hemb options`.
5. Image lock file and update policies.
6. Webhooks from the *arr apps, Seerr and Backrest into Home Assistant for failure announcements.

---

## Sources

Checked today:

- Sonarr/Radarr/Lidarr/Prowlarr source: `src/NzbDrone.Common/Options/AuthOptions.cs`, `ServerOptions.cs`,
  `AppOptions.cs`; `src/NzbDrone.Host/Bootstrap.cs` (config sections bound with `AddEnvironmentVariables`);
  `src/NzbDrone.Core/Notifications/MediaBrowser/MediaBrowserSettings.cs` and `.../Plex/Server/PlexServerSettings.cs`
  (Map Paths From/To) — github.com/Sonarr/Sonarr (develop branch) and the matching Radarr, Lidarr, Prowlarr repos.
- [Servarr wiki: Sonarr environment variables](https://wiki.servarr.com/sonarr/environment-variables) (page body did not load; names confirmed from source instead).
- [qBittorrent wiki: Web UI password locked](https://github.com/qbittorrent/qBittorrent/wiki/Web-UI-password-locked-on-qBittorrent-NO-X-(qbittorrent-nox)); `src/base/utils/password.cpp` (PBKDF2-SHA512, 100,000 iterations).
- [Jellyfin 10.11.0 release post](https://jellyfin.org/posts/jellyfin-release-10.11.0/); `Jellyfin.Api/Controllers/StartupController.cs` and `FirstTimeSetupHandler.cs` (release-10.11.z branch).
- [Immich config file](https://docs.immich.app/install/config-file) and [environment variables](https://docs.immich.app/install/environment-variables).
- [Audiobookshelf 2.26.0 release notes](https://newreleases.io/project/github/advplyr/audiobookshelf/release/v2.26.0); [ABS API keys guide](https://www.audiobookshelf.org/guides/api-keys/).
- [Navidrome getting started](https://www.navidrome.org/docs/getting-started); `conf/configuration.go` (`DevAutoCreateAdminPassword`).
- [Backrest](https://github.com/garethgeorge/backrest), [Backrest docs: API](https://garethgeorge.github.io/backrest/docs/api), [hooks](https://garethgeorge.github.io/backrest/docs/hooks); `proto/v1/service.proto`, `proto/v1/config.proto`, `internal/api/backresthandler.go` (modno check).
- [Seerr](https://github.com/seerr-team/seerr) and [releases](https://github.com/seerr-team/seerr/releases); `server/lib/settings/index.ts` (settings.json, apiKey).
- [Home Assistant REST API](https://developers.home-assistant.io/docs/api/rest/), [WebSocket API](https://developers.home-assistant.io/docs/api/websocket/), [auth API](https://developers.home-assistant.io/docs/auth_api/); `homeassistant/components/onboarding/views.py`.
- [Nextcloud Docker image README](https://github.com/nextcloud/docker); [occ command docs](https://docs.nextcloud.com/server/latest/admin_manual/occ_command.html).
- [Plex pms-docker README](https://github.com/plexinc/pms-docker); [Plex Media Server API docs](https://developer.plex.tv/pms/).

From experience and community docs, to confirm on hardware: the Plex `/:/prefs` and `/library/sections` calls,
`PlexOnlineToken` in `Preferences.xml`, claim-token lifetime, the qBittorrent hash string layout and 5.0 API
renames, exact JSON field names for Seerr, Immich and Audiobookshelf first-run and settings calls, the *arr
`config/host` login fields, Nextcloud's `user:auth-tokens:add`, and HA's full list of reloadable domains.
