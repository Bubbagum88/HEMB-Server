# Robustness plan: fewer bugs, finished features

Written 2026-11-19 from a read of the code at `b980902` (after PR #62). It answers isaac's question: how do we flesh
out the features we have, prevent bugs, and make HEMB more robust? Part 1 is what's already solid, part 2 the gaps
found (with the file each one is in), part 3 the order to fix them as small PRs, part 4 the half-finished features.

The real home-network field test stays on hold (issues #19, #20); nothing here needs it. Nothing is tagged or
published without asking (#21).

## TL;DR

1. **Power cuts and crashes (fixed in PR #63):** secrets and the web key were written in place, other files renamed
   without `fsync`, and nothing recovered from a panic. A power cut right after a database password was generated
   could leave an empty secret, and the next apply would make a *different* password than the database has.
2. **Two applies at once:** the web page and `sudo hemb apply` don't know about each other. Add one lock (R2).
3. **Nothing restarts HEMB after a power cut:** there's no service unit; the docs say `sudo hemb serve &` (R3).
4. **The Go version is out of support:** `go 1.22` in go.mod, and CI builds releases with it. Go 1.22 stopped getting
   security fixes in February 2025. Keep 1.22 as the API floor, build with a supported Go, add `govulncheck` (R4,
   needs isaac's OK because it changes what releases are built with). Update 2026-11-30: go.mod and CI moved to
   Go 1.26 (the oldest release still getting fixes) so the YAML, websocket and DNS modules can stay current;
   govulncheck is still to do.
5. **Tests that never run:** the real-Docker and real-Home-Assistant tests exist but CI never turns them on. A weekly
   job on GitHub's runners (which have Docker) would catch install bugs before the field test does (R6).
6. **Rollback breaks the config:** `hemb.json` is read with `DisallowUnknownFields` and has no version, so going back
   to an older HEMB after a bad release refuses a config the newer one saved (R5).
7. Then: fuzz the parsers that read bytes from the network (R7), CLI tests (R8), ID validation (R9).
8. Features: finish them **one app at a time**, as isaac asked. Lifecycle (purge, clean, update) and the voice wizard's
   steps 4 to 6 are the biggest unfinished pieces (part 4).

## 1. What's already solid

Worth keeping as the bar for new code:

- CI (`hemb.yml`) runs `gofmt`, `go vet`, `go test -race -count=1 ./...` and `shellcheck install.sh` on every PR,
  builds six targets, starts the old-CPU and ARM builds under qemu, and tests `install.sh` for a fresh install, an
  update and a refused bad checksum.
- Manifests are validated by `go test ./catalog` (`DisallowUnknownFields`, layout and safety tests), the support and
  resources docs fail when stale, and every compose file is checked with `docker compose config` when Docker is there.
- Reconcile is tested: `internal/ops/reconcile_test.go` applies twice and asserts one object was made, then checks
  leftovers and `--prune`.
- The web page is locked: home-network clients only, a 32-byte key, `SameSite=Strict` cookie, same-origin check on
  writes, `MaxBytesReader` on every JSON body, `ReadHeaderTimeout`, and app IDs checked against the catalog.
- HTTP clients and `docker` calls have timeouts.

Coverage today (`go test -cover ./...`):

| Package | Coverage | Notes |
|---|---|---|
| catalog, engine, config, help, voice, stacks | 85 to 99% | good |
| ops | 80% | `ensureVoicePipeline` untested |
| verbs | 77% | |
| ha | 79% | |
| web | 72% | `runApply`, `canInstallHere`, the stats readers untested |
| probe | 48% | the ESPHome protobuf reader (`esphome.go`) is 0% |
| cmd/hemb | 39% | `cmdApply`, `cmdCheck`, `cmdServe`, `cmdRemove`, `cmdStacks`, `cmdLogin` are 0% |
| scan | 31% | the sweep and ARP reading are 0% (they touch the network; needs a seam) |
| sysinfo | 27% | reads `/proc` and `/sys`; needs fixture folders |
| events | 0% | no test file |

## 2. Gaps found

### 2.1 Durability and crashes (fixed in PR #63)

- `config.SetSecret` and `web.LoadOrCreateKey` used `os.WriteFile` in place. `Config.Secret` treats an empty file as
  unset, and `ops.ensureSecrets` then generates a new one: after a power cut at the wrong moment, a database set up
  with password A gets an `.env` with password B.
- `config.Save`, `verbs.writeIfChanged`, the install and link ledgers wrote a temp file and renamed it, but never
  `fsync`ed, and used fixed temp names (`hemb.json.tmp`) that two writers would share. A leftover temp file also kept
  its old mode, because `os.WriteFile` doesn't change the mode of a file that exists.
- No `recover()` anywhere. A panic in the web page's apply goroutine (`web.startJob`) or the timed check ended
  `hemb serve`.

PR #63 adds `internal/atomicfile.Write` (temp file, `fsync`, rename, `fsync` the folder, exact mode) and moves every
writer to it, and turns a panic in a web job into a failed step.

### 2.2 Concurrency

- `web.startJob` allows one job at a time **inside** `hemb serve` (`apply.Running`). `sudo hemb apply`,
  `hemb remove` and `hemb apply --prune` in a terminal don't check it, so two `docker compose up` runs and two
  `ensureSecrets` passes can overlap.
- Config edits are read-modify-write with no lock: the dashboard's Install button (`handleAddApp`) and `hemb add`
  or `hemb options` at the same moment lose one of the two changes.

### 2.3 Power-cut recovery

- No service unit: README and `docs/field-test.md` start the page with `sudo hemb serve &`, so after a power cut
  there's no dashboard and no timed checks until someone logs in. `docs/container-practices.md` (P6) already names a
  `hemb service install` for S3.
- `events.jsonl` (`internal/events`) is appended forever, with no cap or rotation. On a small SD card that's a slow
  disk-full.
- The CLI apply has no signal handling: Ctrl-C mid-`docker compose up` is safe only because steps are idempotent.
  That deserves a test, not luck (R10).

### 2.4 Toolchain and supply chain

- `go 1.22` in go.mod and `setup-go` with `go-version-file`, so releases are built with Go 1.22.x, which has had no
  security fixes since February 2025 (Go supports the two newest releases). HEMB serves HTTP and parses JSON from
  other programs, so standard-library fixes matter.
- The fix keeps the rule "no newer standard-library APIs": leave `go 1.22` in go.mod and build with a supported Go.
  `go vet`'s `stdversion` check (Go 1.23+) then flags any API newer than the `go` line. Current Go still builds
  `GOAMD64=v1` and ARMv7; macOS builds need macOS 12 or newer from Go 1.25.
- No `govulncheck` in CI. It's a Go project tool run with `go run`, so it doesn't add a module to go.mod.

### 2.5 Tests that exist but never run

Fixed 2026-12-30 (R6): the weekly `real apps` workflow installs real apps end to end and runs the Docker test
([real-app-tests.md](real-app-tests.md)). As it was:

- `internal/ops/containers_real_test.go` (`HEMB_TEST_DOCKER=1`) and `internal/ha/real_test.go`
  (`HEMB_TEST_HA_URL`) skip in CI. GitHub's Ubuntu runners have Docker, and Home Assistant can be started as a
  container and onboarded through its API to get a token.
- Nothing installs a real component end to end: write compose, `docker compose up`, apply again and see "already
  configured", `hemb check` green, `hemb remove`, check the leftover list.

### 2.6 Config and release safety

- `config.Load` uses `DisallowUnknownFields` and `hemb.json` has no version. Good for typos, bad for rollback: a field
  added in v0.2.0 makes v0.1.0 refuse the config. There's also no place to hang a migration when a field is renamed.
- No test installs the previous release, then the new one, and checks the config, secrets and ledgers still load.

### 2.7 Input validation

- `config.Validate` checks component IDs are present and unique, not their characters. `SecretPath` builds
  `secrets/<component>.<option>` from them, so a hand-edited `"id": "../x"` writes outside the secrets folder. The
  web page is safe (IDs come from the catalog); `hemb.json` and the CLI are the paths in.

### 2.8 Parsers that read bytes from other machines

- `probe.protoStrings`/`readVarint` (ESPHome), the scan's banner and page reading, `apiensure`'s JSON matching and
  `engine.Expand` all take input HEMB doesn't control. Go's built-in fuzzing (`func FuzzX`, standard library only)
  fits the no-modules rule.

### 2.9 Voice and docs drift

- `voice.yml` runs only on push to `voice/**`, not on pull requests, and doesn't syntax-check `bridge.py` before the
  long emulated run.
- `docs/APP_SUPPORT.md` still says "Removal is level 1 everywhere: there's no remove command", but `hemb remove`
  exists. The generator in `catalog/support.go` should give installables Removal 2 now.

## 3. Proposed PRs, in order

Each is one small PR with its own tests. Sizes: S = under a day, M = a few days.

| # | PR | Size | Why first |
|---|---|---|---|
| R1 | **Atomic, fsynced writes + crash guard** (PR #63, open) | S | data loss on power cut |
| R2 | **One lock for changes** (done: `internal/changelock`, see part 6): `flock` on `<state>/hemb.lock` taken by apply, remove, prune and every config save, in CLI and web. The web page shows "a terminal apply is running" instead of starting a second one. Windows: no-op (installs are Linux-only). | S | two applies at once |
| R3 | **`hemb service install`**: systemd unit for `hemb serve` (`After=docker.service network-online.target`, `Restart=on-failure`), plus the S3 boot check "HEMB's service is enabled". Cap `events.jsonl` (rotate at 1 MB, keep 3). | M | nothing comes back after a power cut |
| R4 | **Supported Go + govulncheck**: build with Go stable, keep `go 1.22` as the floor (vet's stdversion enforces it), add `go run golang.org/x/vuln/cmd/govulncheck@latest ./...` to CI. **Needs isaac's OK.** | S | releases built without security fixes |
| R5 | **Config version + migrations**: `"version": 1` in `hemb.json`; Load reads unknown fields from a newer version with a warning instead of refusing; a `migrate` step per version with a test for each. | S | rollback after a bad release |
| R6 | Done ([real-app-tests.md](real-app-tests.md)). **Weekly real-world CI job**: `HEMB_TEST_DOCKER=1` tests, an end-to-end apply/apply/check/remove of two Docker Hub components in a temp stack folder, and a Home Assistant container onboarded by API for `internal/ha` real tests. Weekly + manual, so PR CI stays fast. | M | catches install bugs without the field test |
| R7 | **Fuzz targets**: `protoStrings`, `engine.Expand`, `config.Load`, `apiensure` matching, the scan's page reader. Seeds run with every `go test`; a weekly job fuzzes each for 60 s and opens an issue on a crash. | S | parsers fed by the network |
| R8 | **CLI tests**: run `cmdPlan`, `cmdApply --dry-run`, `cmdCheck`, `cmdRemove --dry-run` against a temp config and a fake runner, with golden output. Raises cmd/hemb from 39%. | M | the commands people type are the least tested |
| R9 | **Validate IDs and option names**: `^[a-z0-9][a-z0-9-]*$` in `config.Validate` and `SetSecret`; refuse an unknown component ID with a "did you mean". | S | path out of the secrets folder |
| R10 | **Interrupted-apply test**: cancel the context at each step of a fake apply, then apply again and assert the end state equals an uninterrupted run (no duplicate objects, no regenerated secrets). Same for a crash between `ensureSecrets` and `install`. | S | proves the idempotency rule instead of trusting it |
| R11 | **Test seams for scan and sysinfo**: read `/proc`, `/sys` and ARP through a root folder variable so tests use fixture folders (old Core 2, Pi, NVIDIA box). | M | 27 to 31% coverage, hardware-specific bugs |
| R12 | **Small CI and docs fixes**: `voice.yml` on pull requests with a `py_compile` step first; APP_SUPPORT Removal level; a test that every README command exists in `usage()`. | S | drift |

R1 to R5 make v0.1.0 safe to publish; R6 to R12 can go in any order alongside feature work.

## 4. Fleshing out the features we have

isaac's rule (2026-11-17): fill gaps **one app at a time**, covering each app's implementation and variations, using
the tracker in `docs/APP_SUPPORT.md`. Every feature below gets the same three things before it counts as done: a unit
test, an idempotency test (apply twice), and a line in the R6 real-world job where Docker allows it.

| Feature | Where it stands | Next step |
|---|---|---|
| **App lifecycle** (`docs/lifecycle-and-data.md`) | `hemb remove` and the leftover list are done; stop/start, update, purge, clean and `unlink` are designed, not built | `hemb clean` first (it only removes what the ledger says HEMB made), then `purge`, then the update pipeline |
| **Voice setup** (`docs/voice-setup.md`) | wizard steps 1 to 3 are built; 4 to 6 (device test, per-device levels, Review pictures) and the voice ledger for `--prune` are to do | the ledger first, so voice links can be pruned like other links |
| **Resource profiles** (PR #60, #62) | `profile` and the resource fields are data only; nothing applies them | static weights in `compose.hemb.yaml` behind `practices.resources.mode`, off by default, only when criteria P1 to P7 pass |
| **Docker-state checks** (PR #61) | crash loops and OOM are checked; M3 config drift and M4 sizes, `image_mb` and the D5 disk check are to do | M3 drift (compare the compose config hash HEMB wrote with the running container's) |
| **Subsonic and music** | gonic and Navidrome provide `subsonic`; Music Assistant's link is a manual step | when the per-app pass reaches Music Assistant, see whether its API can add the provider (api-ensure) |
| **Manual steps** | 56 `manual` steps across the catalog | in the per-app pass, turn each one with a documented API into api-ensure, Jellyfin, qBittorrent, Sonarr, Radarr, Prowlarr, Lidarr first (APP_SUPPORT's suggested order) |
| **Web wizard part two** (#15), **folder roles** (#40) | open issues | unchanged; each gets the web tests in `internal/web/setup_test.go` |

## 5. Habits that keep bugs out

- Every new file write goes through `atomicfile.Write`; every new background goroutine recovers.
- Every new verb or link step gets an apply-twice test (the pattern in `reconcile_test.go`).
- Anything that reads bytes from another machine gets a fuzz target with its seeds.
- A bug fixed means a test that would have caught it, in the same PR.
- Run `go test -race -count=1 ./...` locally before pushing, as CI does.

## 6. Failure recovery in every setup (2026-12-01)

After the first live Proxmox install (HEMB in a container on one node, making guests on two), isaac asked that HEMB
handle failures in **every** kind of setup (one machine, Docker, Proxmox, several machines, a NAS): bad restarts,
stopped processes, failed installs, the power going off mid-install, pauses, a node going offline, half-made
containers. The goal: every install and setup is resumable and idempotent, half-done state is found and either
finished or undone, and a test harness proves it by interrupting each step.

Found in the code at `74ed97f`:

- The web page's job (`internal/web/setup.go`, `startJob`) keeps its steps in memory only. After a restart or a power
  cut the dashboard doesn't know a job was half done, and there is nothing to resume.
- Nothing kept a terminal `hemb apply`, the web page and an agent apart (R2), and a dashboard edit during the web
  page's own cluster install could be overwritten when that install saved the config it loaded at the start.
- No service brings `hemb serve` back after a power cut (R3). The agents in guests do get one (`bootstrap.go`).
- `proxmox.Maker.Make` deletes the one-time SSH key when it returns, so a crash between creating the container and
  pairing leaves "CT exists but its agent isn't paired", fixed only by hand. Waiting for the container's address
  is bounded only by the job's two hours, and a node that's offline fails the whole run.

PRs, in merge order (each adds its cases to the harness from F2):

| # | PR | What |
|---|---|---|
| F1 | **One lock for changes** (R2) | `internal/changelock`: `flock` on `/run/lock/hemb.lock` for HEMB running as root on Linux (shared by the web page, terminal commands and the agent, whatever config they read), else `<state>/hemb.lock`. Changing commands take it without waiting and say who holds it; `--dry-run` and read-only commands don't. The web page holds it for a job's whole run and briefly for config edits (409 with the holder when busy); the agent for installs, mounts and shares. The kernel lets go when a process dies (crash, `kill -9`, power cut), so it can't stick. |
| F2 | **Fault-injection harness** | Fake Docker runner, fake agent and fake Proxmox that fail or "lose power" at a chosen step; each test interrupts there, reloads only what's on disk, resumes, and asserts the end state equals an uninterrupted run (no duplicate containers or guests, no regenerated secrets). One machine, a paired machine, Proxmox. |
| F3 | **Step journal + Resume** | Each job writes its steps to `<state>/jobs/` as they happen (`atomicfile`). On start, an unfinished job whose process is gone is shown as interrupted (power cut when the boot ID changed, otherwise HEMB restarted), with Resume and Dismiss on the dashboard and `hemb resume` in a terminal. |
| F4 | **Service units** (R3) | `hemb service install` (start at boot after Docker and the network), and a cap on `events.jsonl`. |
| F5 | **Resumable Proxmox guests** | The one-time key and the container ID are recorded before anything else, so a half-made guest is finished from where it stopped; an empty guest HEMB made can be undone (only one tagged `hemb` and named in the journal). Timeouts on every wait, retries with backoff for short failures, and an offline node's guests wait while the others go on. |
| F6 | **Half-done Docker, NAS and paired machines** | Containers created but never started, a paired machine that's offline, image pulls that failed: retried with backoff and shown with Retry on the dashboard. |

## 7. Nothing hangs, nothing looks frozen (2026-12-30)

Built after isaac asked what keeps HEMB from getting stuck during an install.

- **Live progress** (`internal/live`): the page and the terminal show the step that's running, for how long, how far a
  download is, and what its command prints. Agents send the same for apps they install on other machines.
- **Limits per step** (`ops.limitsFor`): an install is ended after 15 minutes *without any progress*, not for being
  slow; every other kind of step has a limit on its whole length. The next app then goes on. The page says when a step
  has been silent for two minutes, and when HEMB will end it.
- **Stop and Try again** (`/api/apply/stop`, `/api/apply/retry`): Stop ends the running step and everything it started
  (`docker compose` works in a second process), here and on the agent's machine, and starts nothing new. Try again runs
  the same job; every step checks first.
- **A machine that goes away mid-install** is noticed by its silence: agents send a sign of life every 10 seconds, and
  after 90 seconds without one the app waits for that machine, like one that was off from the start.
- **Why it failed**: a failed install step brings the last 30 lines of the app's own log (its passwords taken out, never
  written to disk) and, for messages HEMB knows (`ops.explain`), what they mean and what to do.
