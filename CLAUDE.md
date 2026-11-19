# CLAUDE.md

Guidance for Claude (and other coding agents) working in this repository. The project rules are in
[AGENTS.md](AGENTS.md) and apply in full; this file adds the working context.

@AGENTS.md

## What this is

HEMB is a **glue** program in Go: it sets up existing home media and assistant software (Home Assistant, Jellyfin,
Plex, the *arr apps, speech services, a rooted Echo...), connects the pieces through their own protocols and Home
Assistant's integrations, and keeps checking the connections. It never re-implements what those programs do.
Read [docs/design.md](docs/design.md) first, then [docs/writing-components.md](docs/writing-components.md).
Status: proof of concept; nothing is released yet.

## Two kinds of work in this repo

- **HEMB development** (the Go engine and catalog): developed in its own workspace.
- **Maintaining the running Echo / Home Assistant setup** ("Awexa"): `voice/` (the speech bridge),
  `home-assistant/` (package, ring designs, scripts) and [docs/awexa-setup.md](docs/awexa-setup.md), the runbook.
  When something is fixed or learned about the live setup, record it there (symptom, cause, fix) so it isn't
  troubleshot twice.

## Build and test

```bash
gofmt -l .            # must print nothing
go vet ./...
go test ./...          # catalog, engine, probes, scan, verbs (docker compose config when Docker is present), setup questions, config, paths, web page
go build ./cmd/hemb
```

`go.mod` says Go 1.22 and CI builds with that: don't use newer standard-library APIs (for example `t.Context()`).
No outside modules. CI (`.github/workflows/hemb.yml`) tests, then builds Linux amd64 (v1 and v3), arm64, armv7,
Windows and macOS, and runs the old-CPU builds under qemu. Releases are published from GitHub's Releases page; the
workflow tries install.sh on the builds, then attaches them with `SHA256SUMS` (pushing tags from automation is
blocked; a person publishes). Steps: [docs/releasing.md](docs/releasing.md).

## Layout

| Path | What |
|---|---|
| `cmd/hemb/` | commands: `setup`, `scan`, `add`, `options`, `plan`, `check`, `apply`, `serve`, `catalog` |
| `cmd/catalog-check/` | weekly check that every catalog image and homepage still exists (catalog refresh workflow) |
| `catalog/components/<id>/` | one program each: `component.json` plus compose files and overlays. Most changes belong here |
| `catalog/connections/<id>.json` | connection templates: one per type of connection, copied into every need they match ([docs/APP_STANDARD.md](docs/APP_STANDARD.md)) |
| `internal/engine` | builds the plan: matches needs to providers, vars (option defaults, secrets), warnings |
| `internal/verbs` | the nine step verbs (`apiensure.go`: the generic API verb); `install` writes compose files, overlays and the `.env` for secrets |
| `internal/probe`, `internal/scan` | protocol checks (http, line, wyoming, mqtt, esphome, ha) and the network scan |
| `internal/config`, `internal/paths` | `hemb.json`, the `home` answers, secrets beside the config, OS-specific locations |
| `internal/atomicfile` | every file HEMB writes goes through `atomicfile.Write` (temp file, fsync, rename), so a power cut never leaves a half-written secret, ledger or compose file |
| `internal/ops`, `internal/web` | apply/check orchestration and the web page |
| `voice/` | the Echo speech bridge (Python, its own installer); `home-assistant/`: the Awexa package |
| `docs/protocols.md` | researched ports, APIs, logins and no-login identify endpoints for every program |

## How to work here

- **Never assume anything about the user's network or home.** Setup asks: the situation (fresh, existing,
  reinstall, other), the network layout and which networks may be scanned, and the devices present. Scans only
  cover networks the person listed or named. Keep it that way in every new feature.
- **Fix the cause, not the symptom.** Don't add a workaround where a correct fix exists, and don't stop at the first
  thing that makes an error go away.
- **Verify facts about other software before writing them into a manifest:** image names, ports, environment
  variables, API paths. Note anything unconfirmed as "(to confirm)" in docs/protocols.md. Prefer official images;
  when a project has none, say so in the component's notes rather than picking an unofficial one silently.
- **Secrets:** option `type: secret` with `env`; `generate: true` for database passwords; `required: true` for
  logins the person chooses. They must never appear in templates, `hemb.json`, logs, tests or commits.
- **Keep the person's machines safe:** list folders one level at a time (no recursive searches over drives), and
  don't change a running home setup without being asked.
- Every change keeps `gofmt`, `go vet` and `go test ./...` passing; update README and docs when behavior changes.
