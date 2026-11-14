# Writing a component

A component is a folder `catalog/components/<id>/` with a `component.json` and any files its steps use.
No Go code. `go test ./catalog` validates every component (unknown fields, verbs and probes, missing files,
needs nobody can meet), and CI runs it on every push.

## Checklist

1. **id** = the folder name, lowercase with dashes.
2. **name, category, what**: what a person sees. `category`: hub, device, voice, media, music, photos, books,
   tv, automation, downloads, home, files, backup or system.
3. **provides**: every endpoint others can use: `kind` (what it is), `protocol` (how to talk to it), `port`.
   Reuse existing kinds and protocols so it matches what's already in the catalog: `stt`, `tts`, `wake` over
   `wyoming`; `mqtt`; `media-library` over `jellyfin`; `music` over `music-assistant`; `calendar` over `caldav`;
   `voice-hub` over `http`.
4. **needs**: what it uses from others, each with a `why`, and `link` steps that connect it (prefer
   `ha-integration` when Home Assistant has an integration for it, otherwise `manual` with the exact settings page).
   Add `verify` when the consumer side can be checked.
5. **install** (only if HEMB can install it): an `install` step with a `compose.yaml` next to the manifest, then
   `wait-for`, then any `manual` first-run step (create an account, pick folders).
6. **check**: a probe that proves it's up, in its real protocol when possible (`wyoming`, `mqtt`), else `http`.
7. **settings**: its settings page `url`, or a `note` saying where settings live when there's no page.
8. **requires**: typical RAM, `x86_v2` if it needs a 2012+ x86 CPU, `arch` if not every architecture has a build.
9. **identify**: how `hemb scan` recognizes it on the network without a login. Ports are shared (8080, 8096,
   9000...), so it asks and looks for words only this program says:
   - `"probe": "http"` with a `path` and `contains` words. The text searched is the `Server` and
     `WWW-Authenticate` headers plus the page, so a login challenge (`realm="NZBGet"`) counts.
     For JSON-RPC programs add `"method": "POST"` and a `body` (Kodi: `JSONRPC.Ping` → `pong`).
   - `"probe": "line"` for text protocols: reads the first line, optionally after sending `body`
     (MPD greets with `OK MPD`; Lyrion's CLI answers `version ?`).
   - `wyoming`, `mqtt`, `esphome`: the protocol answering is the proof; `contains` narrows it (Wyoming service names).
   - `excludes` rules out a look-alike (Emby excludes "Jellyfin").
   Ports, endpoints and auth for common programs are researched in [protocols.md](protocols.md).

## Rules

- Official images and sources only; no mirrors.
- Compose files use `{data_dir}/<id>` for the program's data and `{media_dir}` (read-only where possible) for media.
- `manual` text says exactly what to click, in that program's own words.
- No secrets in the manifest; ask for them through config `vars` (the web setup will prompt).
