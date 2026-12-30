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
golangci-lint run      # v2, settings in .golangci.yml; CI runs it too
go test ./...          # catalog manifests, engine, probes, scan, verbs (docker compose config when Docker is present), config, paths, ops, ha, web
go build ./cmd/hemb
```

Generated docs: after changing a component's `requires`, `provides` or support data, refresh them in the same change:

```bash
go test ./catalog -run TestResourcesDoc -update   # docs/APP_RESOURCES.md
go test ./catalog -run TestSupportDoc -update     # docs/APP_SUPPORT.md
```

Tests against real software are skipped unless their variable is set: `HEMB_TEST_DOCKER=1` (real Docker,
`internal/ops`), `HEMB_TEST_HA_URL` + `HEMB_TEST_HA_TOKEN_FILE` (a real Home Assistant, `internal/ha`; also
`HEMB_TEST_HA_CONFIG_DIR`, `HEMB_TEST_HA_EXPOSE`), `HEMB_TEST_ABS_URL` (Audiobookshelf), `HEMB_TEST_APPS=1`
(installs, connects, removes and wipes whole sets of real apps, `internal/realtest`; only on a machine without HEMB
apps; the weekly `real apps` workflow runs it: [docs/real-app-tests.md](docs/real-app-tests.md)). The fake Home Assistant
for ordinary tests is `internal/ha/hatest`.

`go.mod` says Go 1.26 (the oldest Go release still getting security fixes) and CI builds with the newest 1.26.x:
don't use newer standard-library APIs. When a Go release falls out of support, move go.mod and the workflows up together.
Outside modules: only the short list in AGENTS.md. CI (`.github/workflows/hemb.yml`) tests, then builds Linux amd64 (v1 and v3), arm64, armv7,
Windows and macOS, and runs the old-CPU builds under qemu. Releases are published from GitHub's Releases page; the
workflow tries install.sh on the builds, then attaches them with `SHA256SUMS` (pushing tags from automation is
blocked; a person publishes). Steps: [docs/releasing.md](docs/releasing.md).

## Layout

| Path | What |
|---|---|
| `cmd/hemb/` | commands: `setup` (alias `init`), `add`, `options`, `scan`, `plan`, `check`, `apply`, `remove`, `resume`, `migrate`, `serve`, `update`, `link`, `password`, `login`, `logins`, `catalog`, `howto`, `history`, `stacks`, `voice`, `devices`, `machine`, `proxmox`, `version` (dispatch in `main.go`) |
| `cmd/catalog-check/` | weekly check that every catalog image and homepage still exists (catalog refresh workflow) |
| `catalog/components/<id>/` | one program each: `component.json` plus compose files and overlays. Most changes belong here |
| `catalog/connections/<id>.json` | connection templates: one per type of connection, copied into every need they match ([docs/APP_STANDARD.md](docs/APP_STANDARD.md)) |
| `internal/engine` | builds the plan: matches needs to providers, vars (option defaults, secrets), warnings |
| `internal/verbs` | the eleven step verbs (`apiensure.go`: the generic API verb); `install` writes compose files, overlays and the `.env` for secrets |
| `internal/probe`, `internal/scan` | protocol checks (http, line, wyoming, mqtt, esphome, ha) and the network scan |
| `internal/config`, `internal/paths` | `hemb.json`, the `home` answers, secrets beside the config, OS-specific locations |
| `internal/atomicfile` | every file HEMB writes goes through `atomicfile.Write` (temp file, fsync, rename), so a power cut never leaves a half-written secret, ledger or compose file |
| `internal/changelock` | one change at a time per machine: terminal commands, the web page's jobs and edits, and the agent take one `flock` (freed by the kernel if HEMB dies) |
| `internal/live` | what the running step is doing (its lines, a download's progress), carried in the context from any step or agent to the page and the terminal; each step's time limits; `live.Command` runs outside commands so Stop ends everything they started |
| `internal/ops`, `internal/web` | apply/check/remove orchestration, host and Docker-state checks, power-cut recovery; the web page (wizard, dashboard, devices, help) |
| `internal/ha` | Home Assistant REST and websocket client: config flows, Assist pipelines, exposure, backups; `hatest` is the fake HA for tests |
| `internal/adopt`, `internal/stacks` | take over an existing voice setup ([docs/voice-adopt.md](docs/voice-adopt.md)); find programs already running in this machine's Docker |
| `internal/setupcopy`, `internal/nas` | the copy of HEMB's setup kept in `<data_dir>/.hemb-setup` and bringing it back on a rebuild; folders, file owner and limits of each NAS system |
| `internal/discover` | speakers, TVs and Cast devices (mDNS, SSDP) for Home Assistant ([docs/devices.md](docs/devices.md)) |
| `internal/migrate` | move between programs of one kind, Plex to Jellyfin ([docs/migrate.md](docs/migrate.md)) |
| `internal/faulttest` | power-cut tests: runs a scenario in a child process, ends it at every file write and outside command (`os.Exit`, no cleanup), runs it again and compares with an uninterrupted run; also fails each command once. Fakes: Docker with its state on disk. Cases in `internal/ops/fault_test.go` |
| `internal/realtest` | tests with real apps in Docker, driven through the `hemb` program ([docs/real-app-tests.md](docs/real-app-tests.md)) |
| `internal/proxmox` | Proxmox VE API client (token, pinned certificate), node facts and placement rules ([docs/proxmox.md](docs/proxmox.md)) |
| `internal/help`, `internal/events`, `internal/sysinfo` | the per-home "how do I" guide; HEMB's history and event log ([docs/history.md](docs/history.md)); what this machine is (CPU, RAM, graphics, disks, Docker) |
| `voice/` | the Echo speech bridge (Python, its own installer); `home-assistant/`: the Awexa package |
| `docs/protocols.md` | researched ports, APIs, logins and no-login identify endpoints for every program |
| `docs/ROADMAP.md` | milestones and sprints; [docs/APP_STANDARD.md](docs/APP_STANDARD.md) is the per-app standard (tiers, connection templates, reconcile) |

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
- **HEMB is never in the data path:** it installs, connects and checks programs, but media, backups and speech flow
  between the programs themselves, never through HEMB.
- Every change keeps `gofmt`, `go vet` and `go test ./...` passing; update README and docs when behavior changes.
- Parallel branches often conflict in the same few files: `internal/ha/hatest/hatest.go`, the generated
  `docs/APP_SUPPORT.md` and `docs/APP_RESOURCES.md`, the catalog loader and the README. Keep changes there small,
  and update from `main` (then regenerate the docs) right before a merge.
