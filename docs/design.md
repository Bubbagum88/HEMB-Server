# Design

HEMB is glue. Most of what a home voice-and-media setup needs already exists and is good; what's missing is
setting the pieces up so they find each other, and noticing when they stop. HEMB keeps its own code small and puts
the knowledge in data.

## Principles

1. **Never re-implement a feature another program has.** Backups are Backrest's job, playback is Jellyfin's, voice
   pipelines are Home Assistant's. HEMB installs, connects and checks.
2. **Prefer standards to custom APIs.** Wyoming for speech, MQTT for messages, HTTP for pages and health, CalDAV for
   calendars. A program that speaks a standard works with everything else that speaks it.
3. **Home Assistant is the hub.** Almost every route ends there, so its setup flow is the one API client HEMB has.
4. **Manual is a first-class step.** If something needs a person, say exactly what, link to the page, and verify after.
5. **Test the connection, not just the program.** "Piper is running" isn't the question; "Home Assistant can use Piper" is.

## Pieces

```
catalog/components/<id>/component.json   what each program provides, needs, installs, checks, and where its settings live
          │
config (/etc/hemb/hemb.json)             which programs are in this home and where each runs
          │
engine.Build ──► Plan                    nodes + routes (each need matched to a provider by kind + protocol)
          │
ops.Apply  ──► verbs                     install local components, run each route's link steps
ops.Check  ──► probes                    test each component and each route's chain; first broken link wins
          │
web / CLI                                the map, the checks, "needs you", settings links
```

### Components

```json
{
  "id": "wyoming-piper",
  "name": "Piper",
  "category": "voice",
  "tier": "service",
  "what": "Fast local voices (text-to-speech)",
  "requires": {"ram_mb": 300, "docker": true},
  "provides": [{"kind": "tts", "protocol": "wyoming", "port": 10200}],
  "install": [{"verb": "install", "file": "compose.yaml"},
              {"verb": "wait-for", "probe": "wyoming", "timeout": 300}],
  "check": {"verb": "test", "probe": "wyoming"},
  "settings": {"note": "Voice and speed are picked in Home Assistant: Settings > Voice assistants"}
}
```

A consumer describes how to connect to a provider in its `needs`:

```json
{"kind": "tts", "protocol": "wyoming", "optional": true, "why": "Voices for the voice assistant",
 "link":   [{"verb": "ha-integration", "domain": "wyoming", "data": {"host": "{provider.host}", "port": "{provider.port}"}}],
 "verify": {"verb": "test", "probe": "ha-entry", "domain": "wyoming"}}
```

Connections that many pairs of programs share are written once as a **connection template**
(`catalog/connections/<id>.json`): which consumers and needs it applies to, and its `connect`, `verify` and `undo`
steps with `{param.*}` values per program. The catalog copies a template's steps into every need it matches when it
loads. The rules, and the tiers templates match on, are in [APP_STANDARD.md](APP_STANDARD.md).

### Routes

For each need of each component in the home, the engine finds the components in the home that provide the same
`kind` over the same `protocol`. One match: that's the route. Several: the first, unless the config picks one with
`"use": {"tts": "wyoming-piper"}`. None: a required need becomes a warning listing catalog components that would meet it.

### Verbs

| Verb | Fields | Notes |
|---|---|---|
| `install` | `file` | writes the component's compose file to `{stack_dir}/<id>/compose.yaml`, `docker compose up -d` |
| `template` | `file`, `dest`, `once` | writes a config file, `{vars}` expanded; `once`: only if it doesn't exist yet (a starting config the program then owns) |
| `run` | `cmd`, `text` | a command (argument list, no shell); with `text` it's a check: if it fails, it becomes "needs you" with that text and the component's later steps wait |
| `http` | `method`, `url`, `body`, `expect`, `unless`, `already` | e.g. a REST settings call, or a first-run API call skipped once the program says it's done (`unless`), or whose "done already" status is success (`already`: Music Assistant's 409); `{secret:...}` in the body |
| `ha-integration` | `domain`, `data` | Home Assistant's own setup flow; "already configured" = done; anything it asks that isn't in `data` → needs you |
| `ha-expose` | `domain`, `expose` | shares the entities an integration made (`expose`: entity domains such as `media_player`, `todo`, `calendar`) with Assist, Home Assistant's voice assistant, through its websocket API; only ones not shared yet are changed; `hide` keeps matching entities away; `features` shares only entities whose supported features include those bits and keeps the rest of those kinds away (Jellyfin: only apps that can be told what to play); with no token → needs you, with the Expose page |
| `ha-address` | `url` | makes Home Assistant's own local address (its internal URL, Settings > System > Network) the one devices reach it at; voice satellites like the Echo fetch every spoken reply from it, so after Home Assistant moves an old one leaves them silent. Already right → nothing changes; with no token → needs you, with the Network page |
| `wait-for` | `probe`, `timeout`; `contains` (http: words the page must have, for a program that answers before it's ready) | until a probe passes |
| `test` | `probe` | one probe |
| `manual` | `text`, `url` | a "needs you" step |
| `api-ensure` | `on`, `collection`, `match`, `schema`, `pick`, `data`, `body`, `create`, `delete`, `test`, `absent`, `flow` | makes sure one named object exists in a program through its own API, signing in with its `login`: looks first, then creates, updates or leaves it; check mode is a verify, `absent` an undo ([APP_STANDARD.md](APP_STANDARD.md#the-api-ensure-verb)) |

Any step can have `when`: it runs only when one of the component's options has a value (`"backup_target=usb"`) or
hasn't (`"backup_target!=sftp"`). For a secret option it can only ask whether it's set (`"web_password=set"`,
`"web_password!=set"`).

### Probes

`tcp` (port open), `http` (page answers, not 5xx), `wyoming` (sends `describe`, expects `info`, lists the services),
`mqtt` (logs in), `ha` (HA answers and accepts the token), `ha-entry` (an integration is set up and loaded).

### Variables

Steps can use `{host}`, `{port}`, `{server_ip}`, `{tz}`, `{puid}`, `{pgid}`, `{data_dir}`, `{media_dir}`,
`{stack_dir}`, `{ha_url}`, `{ha_host}`, and in links `{provider.host}`, `{provider.port}`, `{provider.name}`, plus
anything in the config's `vars` (global or per component). Unknown names stay visible as `{name}`.

### Config

```json
{
  "server_name": "d830", "server_ip": "192.168.1.50", "tz": "America/Chicago",
  "data_dir": "/srv/hemb", "media_dir": "/srv/hemb/media", "stack_dir": "/opt/hemb/stack",
  "home_assistant": {"url": "http://homeassistant.local:8123", "token_file": "/etc/hemb/ha-token"},
  "components": [
    {"id": "home-assistant", "host": "homeassistant.local", "use": {"tts": "echo-stt"}},
    {"id": "echo-stt", "host": "192.168.1.222"},
    {"id": "jellyfin", "install": true},
    {"id": "wyoming-whisper", "host": "192.168.1.30", "ports": {"stt": 10301}}
  ]
}
```

`home` holds what setup was told: the situation (fresh, existing, reinstall, other), the network layout, the
networks HEMB may scan, and the devices present. HEMB never scans a network that isn't listed there or named on the
command line. `downloads_dir` sits beside `media_dir` so their parent can be mounted as `/data` everywhere, and the library
is `/data/media` in every program HEMB installs; `hemb check` tests that a download hardlinks into the library.
Install options answered for a component go in its `vars`; secrets never do (they live in `secrets/` beside the
config, mode 0600, and reach Docker Compose through a `.env` file).

**Server practices** (`practices`, optional): the standard ways of running Docker at home, as settings named after
the practice, each with a safe default for a home network that is trusted (the full list and their sprints:
[practices.md](practices.md)). Today: `log_rotation` caps every container's log through a generated `compose.hemb.yaml`
overlay (Docker's `json-file` driver, `max-size` 10m and `max-file` 3 by default; `false` turns it off, or
`{"max_size": "50m", "max_file": 5}`). It is only added when the Docker daemon logs to `json-file`, its default; a
daemon set to journald or local keeps its own setting. Other practice settings are refused until the feature that
uses them exists, so a typo is never silently ignored.

**Voice answers** (`voice`, optional): what the wizard's Voice step was told ([voice-setup.md](voice-setup.md)
section 4): `want` (`no`, `local`, `cloud-ok`), `devices`, `echo`, `link`, `ha_cloud` (`yes`, `no`, `unsure`; Home
Assistant Cloud is only used on an explicit `yes`), `language` and an optional `profile`. The engines come from
`catalog/voice/profiles.json`; `internal/voice` picks the profile from the hardware and the first engine in it that
runs here and speaks the language. `hemb machine` prints the pick. When Home Assistant is linked, the wizard
installs the picked engines and sets Home Assistant's `use` for `stt` and `tts` to them; apply then makes the Assist
pipeline `HEMB voice` through the websocket API and makes it preferred (a pipeline by any other name is left
alone). Home Assistant's Wyoming setup doesn't refuse a service it already has, so the `ha-integration` step for
`wyoming` checks first: HA names the entry after the service, so HEMB asks the service its name.

**Machines** (`machines`, optional): notes about the other machines apps run on, by the host written in the
components: `name` (what the family calls it) and `power_on` (how to turn it back on when it doesn't come back by
itself after a power cut). The power-cut check shows them when none of a machine's apps answer
([power-cut-recovery.md](power-cut-recovery.md)).

`install: true` means "HEMB installs it on this machine". Everything else already exists somewhere; HEMB connects
to it. `ports` moves an endpoint when the default is taken.

**Existing Compose stacks on this machine** are found from the labels Docker Compose puts on every container
(`com.docker.compose.project`, `.service`, `.project.working_dir`), and matched to the catalog by image. `hemb
stacks` lists them; `hemb stacks --adopt` asks about each program it recognizes and adds the ones the person
accepts with `stack` set (and `ports` when the stack published another port). An entry with `stack` is never
installed or changed by HEMB, only connected to and checked. Stacks named `hemb-<id>` are HEMB's own. Containers
made without Compose (docker run, Unraid's Docker page) are listed too, and so are the same programs repackaged by
linuxserver, hotio and binhex. In the web wizard this is "Some things already run". Before an app's first install HEMB
also checks that its port is free, so a second copy never fights with, or gets mistaken for, one that's there.

**A rebuild** starts from `<data_dir>/.hemb-setup`, a copy of `hemb.json`, `secrets/` and the Home Assistant token
that HEMB writes after every apply and removal (`internal/setupcopy`; root only). It sits with the apps' data because
that data is no use without it: the databases were made with those passwords. It also goes into the Backrest backup
with the rest of the data folder, encrypted. The wizard's "A rebuild" (and `hemb setup`) finds it, works out where the
data folder is now, and opens on Review with the earlier answers. A fresh start on the same data folder doesn't
overwrite an earlier setup's copy: it's renamed to `.hemb-setup.before-<date>`. Apps in Proxmox guests keep their data
there, so that setup has no copy yet unless its data folder exists on HEMB's own machine.

**Connecting to an existing program**, however it was installed (native, an LXC, a NAS app, a Home Assistant
add-on, another Compose stack): `host` is enough when it answers plain http on its usual port. Otherwise `url` gives
its full address (`https://nas.lan:8920/jellyfin`: https, another port, a base path behind a reverse proxy), and
checks use it. Programs with an API declare a `login` in the catalog (the header, an API call that needs it, and
where to find the key); `hemb login <id>` saves the key beside the config like any secret, and `hemb check` tests it.
That key is what later API set-up (Prowlarr apps, *arr root folders, Jellyfin libraries) and migrate use.

## Next steps (proof of concept)

Scheduled into milestones and sprints in [ROADMAP.md](ROADMAP.md).

- The web wizard asking the network and scan questions too (today it covers a fresh install; `hemb setup` does the rest).
- A catalog refresh: a scheduled job that checks every image and URL in the catalog and opens an issue when one moves.
- Install steps (compose files) for the connect-only components most homes want: Navidrome, Immich, Audiobookshelf,
  the *arr apps, a download client, Jellyseerr.
- Network discovery beyond port sweeps: mDNS and SSDP, so speakers, TVs and Cast devices show up as players.

## Migrate

The first part is built: `hemb migrate <from> <to>` moves libraries, users and watch history between media
servers, from data in each manifest's `transfer` block ([migrate.md](migrate.md)). The rest of this section is
still the plan for moving files between machines and folder layouts.

Moving a library from one platform to another (Plex → Jellyfin, a dead D830 → a new server, one folder layout →
another) is the same glue job as connecting programs: the pieces exist, the work is in the order and the paths.
`hemb migrate` would:

1. **Copy or move the media** to the new place, checking sizes and checksums, and never delete the source until
   the target has scanned it.
2. **Rename to the target's conventions.** Jellyfin and Plex mostly agree (`Movie (Year)/Movie (Year).ext`,
   `Show/Season 01/Show S01E01.ext`), but differ in places: Plex accepts `{tmdb-123}` and `{edition-...}` in curly
   braces, Jellyfin wants square brackets `[tmdbid-123]` and `- [Director's Cut]` suffixes. Sonarr and Radarr already
   rename by pattern, so when they're in the home HEMB sets their naming pattern and triggers their rename instead of
   renaming files itself.
3. **Rewrite paths** everywhere a path is stored: library folders in the media server, root folders in the *arr apps,
   download client categories, Docker volume mounts in HEMB's compose files, backup sources in Backrest.
4. **Carry the watch state across** with the tools that already do it (JellyPlex-Watched, Watchstate, or Trakt as a
   go-between), since metadata and artwork are re-fetched by the new server anyway.
5. **Check every route again** (`hemb check`) so nothing still points at the old paths or server.

Each catalog entry should therefore record, as it's written: where the program keeps its library paths (setting
name or API endpoint), its naming convention, and whether it can export/import watch state.
