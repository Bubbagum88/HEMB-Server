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

### Routes

For each need of each component in the home, the engine finds the components in the home that provide the same
`kind` over the same `protocol`. One match: that's the route. Several: the first, unless the config picks one with
`"use": {"tts": "wyoming-piper"}`. None: a required need becomes a warning listing catalog components that would meet it.

### Verbs

| Verb | Fields | Notes |
|---|---|---|
| `install` | `file` | writes the component's compose file to `{stack_dir}/<id>/compose.yaml`, `docker compose up -d` |
| `template` | `file`, `dest` | writes a config file, `{vars}` expanded |
| `run` | `cmd` | a command (argument list, no shell) |
| `http` | `method`, `url`, `body`, `expect` | e.g. a REST settings call |
| `ha-integration` | `domain`, `data` | Home Assistant's own setup flow; "already configured" = done; anything it asks that isn't in `data` → needs you |
| `wait-for` | `probe`, `timeout` | until a probe passes |
| `test` | `probe` | one probe |
| `manual` | `text`, `url` | a "needs you" step |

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

`install: true` means "HEMB installs it on this machine". Everything else already exists somewhere; HEMB connects
to it. `ports` moves an endpoint when the default is taken.

## Next steps (proof of concept)

- The web setup wizard (the mockup) writing this config, with the catalog's hardware fit and "needs you" built in.
- `apply` from the web page, behind a login.
- A catalog refresh: a scheduled job that checks every image and URL in the catalog and opens an issue when one moves.
- More components: Kokoro, Immich, Navidrome, AdGuard, Vaultwarden, Uptime Kuma.
