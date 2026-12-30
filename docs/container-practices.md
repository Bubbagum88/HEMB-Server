# Container management: what's still missing

Gap analysis, not implementation. Written 2026-11-19 in answer to isaac's question: HEMB works much like a container
management system, so which best practices for **deploying, monitoring and cleaning up** containers does it still
need, and what does each application need in **configuration and resources** (CPU, RAM, disk, graphics, ports,
folders)?

This page lists only what is **not** already designed or built. It was checked against `main` on 2026-11-19 and
against what earlier pages already cover:

- [practices.md](practices.md): the `practices` settings, the Safety checks, log rotation, Diun, health checks,
  bind address, reverse proxy and VPN, 3-2-1 backups and restore tests.
- [lifecycle-and-data.md](lifecycle-and-data.md): the ledger, `remove`, `purge`, `clean`, trash, the update pipeline
  with pinned digests and roll back, folder roles and the read-only vault.
- [ROADMAP.md](ROADMAP.md): S3 power-cut recovery (mount-ready gate, UPS, boot), S4 backups, SMART, Uptime Kuma.
- [APP_STANDARD.md](APP_STANDARD.md) and [APP_SUPPORT.md](APP_SUPPORT.md): connections, reconcile, the tracker.
- PRs #55 (folders made before an app starts, with owner), #56 (`hemb remove`), #58 (voice engines installed).

The same rules hold: the home network is trusted and the stricter practices are **optional settings**; HEMB is
**never in the data path** (it configures and checks, out of band); knowledge goes in **catalog data**, with Go only
for a generic check or setting; family originals stay **read-only** to apps.

## TL;DR

- **HEMB already covers most of what a container manager does.** One Compose project per app, bind mounts, the media
  user, read-only library mounts, no privileged containers, secrets in 0600 files, restart policies, log rotation,
  port clash warnings, a RAM total against the machine, graphics detection, a free-space check, the hardlink check,
  `hemb remove`, and designs for updates, health checks, backups and cleanup.
- **The biggest gap is resources.** The catalog knows one number per app (`ram_mb`) and nothing about CPU, disk,
  graphics need or how big an app grows. Nothing stops one app from using all the memory: a photo index or a
  transcode can push Home Assistant or a database out (Linux's out-of-memory killer picks the biggest process, which
  is often a database). Two catalog numbers are also off against upstream docs (Immich, PhotoPrism; see §5.3).
- **Monitoring sees "does it answer", not "is it healthy".** `hemb check` probes each app in its own protocol, but
  never reads Docker's own view: crash loops behind `restart: unless-stopped`, containers killed for memory,
  containers running a different config than HEMB wrote, or which app is filling the disk.
- **Deployment has a few sharp edges** that hit homes with many apps: Docker runs out of private network ranges
  after about 30 Compose projects, databases get only 10 seconds to stop before they are killed, images are pulled
  while the old app is already down, and HEMB's own config and secrets are not in any backup.
- **Cleanup gaps are small** (the ledger design covers almost everything): transcode and cache folders that grow
  without limit and get backed up, and the apps' own recycle bins and retention settings, which HEMB could switch on
  through the APIs it already uses.
- **Recommended order:** (1) resource data in the catalog plus the two corrections, (2) Docker-state checks in
  `hemb check`, (3) the deployment fixes (grace period, pull-before-stop, network pools, back up HEMB itself),
  (4) one shared pool where every app takes what it needs, with per-app priority profiles HEMB can turn live (§4.1), (5) per-app housekeeping settings, one app at
  a time with the tracker. Details in §6.

---

## 1. Deployment

| # | Gap | Why it matters at home | Proposed answer (glue-friendly) | Where |
|---|---|---|---|---|
| D1 | **Databases are killed after 10 seconds on stop** | Compose's default `stop_grace_period` is 10 s, then SIGKILL. Postgres and MariaDB flush on shutdown; a kill during an update, `hemb remove` or a reboot can leave a long recovery or a damaged database. No catalog file sets it today. | `stop_grace_period: 1m` on every database and on apps known to flush on stop (Immich, Nextcloud, PhotoPrism, Jellystat, Tandoor). A catalog test in `safety_test.go` requires it for Postgres, MariaDB, MySQL and Mongo images, the same list as the `owner: "image"` folder rule. | catalog data + test |
| D2 | **Images are pulled while the app is down** | `up -d` pulls a missing image as part of starting. With pinned digests (S4) an update will stop the old container, then download. A slow or failed download leaves the app off. | Pull every image of an app first (`docker compose pull`), and only then recreate. A failed pull leaves the running app untouched and becomes a "needs you" step. Fits the update pipeline in lifecycle §2.4 as its step 2. | `install` verb, S4 |
| D3 | **Docker runs out of network ranges** | Each Compose project gets its own network. Docker's built-in pools hand out a fixed number of private ranges (about 30 on a default install; to confirm on Docker 27+), after which `compose up` fails with "could not find an available, non-overlapping IPv4 address pool". 47 installable apps, one project each, can reach that. Docker's 192.168.x ranges can also shadow a second home subnet or a VPN route. | (a) `hemb check`: count Docker networks and warn before the limit; warn when a Docker network overlaps a network the person listed in setup. (b) The fix as advice, not an automatic change (HEMB doesn't edit the daemon's settings): `default-address-pools` in `/etc/docker/daemon.json` with small `/24` ranges out of a block the person doesn't use. | Safety check, S2/S3 |
| D4 | **HEMB's own config and secrets aren't backed up** (done 2026-12-30: a copy in `{data_dir}/.hemb-setup`, which Backrest backs up; the ledgers aren't in it) | Backrest backs up `{data_dir}` and media. `/etc/hemb` (`hemb.json`, `secrets/`, the web key, the Home Assistant token), `/var/lib/hemb` (the ledger, the links ledger) and `{stack_dir}` are not in the plan. After a dead disk, the apps' data can be restored but HEMB can't reconnect them: every generated key and database password is gone. | Add HEMB's own folders to Backrest's sources (read-only, secrets stay encrypted in the restic repository). `hemb check` warns when no backup covers them. Restore = reinstall HEMB, restore `/etc/hemb`, `hemb apply`. | Backrest plan, S4 (with folder roles) |
| D5 | **Nothing checks disk space before installing** | The free-space check looks at `{data_dir}` only, with a 2 GB floor. Images live in Docker's own folder (`/var/lib/docker` by default, often a small root disk or an SD card). The full catalog's images are tens of GB (to measure); one install of Immich + machine learning alone is several GB. | Before `apply` pulls: read Docker's root folder (`docker info --format {{.DockerRootDir}}`) and its free space, compare with the image sizes in the catalog (§5.1 `image_mb`) and each app's starting `disk` size. Warn, don't block. Also flag Docker's root on an SD card or a USB stick (wear). | engine `fit()` + host check |
| D6 | **The same time zone everywhere** | 11 of 47 compose files pass neither `TZ` nor `/etc/localtime` (Glances, Gerbera, Nextcloud, Radicale, Syncthing, Owncast, Unmanic, Mosquitto, the three Wyoming services). Schedules, logs and "last backup" times are then in UTC while the rest of the home isn't. | `TZ: {tz}` in every long-running service; a catalog test requires `TZ` or the localtime mount. | catalog data + test |
| D7 | **Settings that depend on an option change the resources** | Whisper's `model` (tiny to medium) changes its RAM from a few hundred MB to several GB; Immich's `machine_learning` adds a large container; a `gpu` choice moves work off the processor. `ram_mb` is one number. | Resource figures per option value (§5.1 `when`), so the plan's totals follow what was actually chosen. | catalog schema |
| D8 | **Swap and memory headroom aren't looked at** | PhotoPrism's docs ask for at least 4 GB of swap; with no swap, a memory spike kills a process instead of slowing down. Many mini PCs and Pi installs have none. | Read swap and zram from `/proc/meminfo` (already read for RAM) and warn when the plan's peak total (§5.1 `ram_peak_mb`) is above RAM and there's no swap. Advice only. | engine `fit()` |

Not proposed: rootless Docker or user-namespace remapping by default (rootless breaks host networking for
discovery, which Jellyfin, Plex, Music Assistant and the DLNA servers need; HEMB already detects and reports it),
and image vulnerability scanning (Trivy and similar). On a trusted network with official images and deliberate
updates, scanning adds noise for little gain; it fits as an optional component later.

## 2. Monitoring

What exists: protocol probes per app (`hemb check`), host checks (Docker, free space, hardlinks, graphics), the
Safety group, Glances in the catalog, and designs for Uptime Kuma, Docker health checks and Home Assistant alerts.
All of these answer "is it there". The gaps are about "is it well":

| # | Gap | Why | Proposed answer | Where |
|---|---|---|---|---|
| M1 | **Crash loops are invisible** | `restart: unless-stopped` restarts a crashing app every few seconds. It answers a probe between crashes, so `hemb check` can show green. | One `docker inspect` per HEMB container (already done for stacks in `internal/stacks`) and read `RestartCount`, `State.OOMKilled`, `State.ExitCode`, `State.Health.Status` and `StartedAt`. Report "restarted 14 times in the last hour" or "stopped for lack of memory" with the app's name. Read-only, out of band, no agent. | `hemb check`, S3 (pairs with health checks) |
| M2 | **Killed for memory** | The kernel's out-of-memory killer leaves `OOMKilled: true` and a line in the kernel log; nobody sees it. | Part of M1, plus the fix: raise that app's limit (A3), add RAM or swap, or move the app. | `hemb check` |
| M3 | **Config drift** | Someone edits a compose file or runs `docker run` by hand. HEMB rewrites its files on the next apply, but between applies the running container can differ from what HEMB wrote. | Compare each container's `com.docker.compose.config-hash` label with the hash of the files HEMB would write (`docker compose config --hash`). A difference is a warning ("changed outside HEMB"), never an automatic fix, because the change may be deliberate. | `hemb check`, S2 (adopting stacks) |
| M4 | **Which app is filling the disk** | The free-space check says the disk is full, not why. Thumbnails (Immich, PhotoPrism, Jellyfin's metadata), transcode caches, download leftovers and old images are the usual causes. | The dashboard's app card shows the size of each folder the ledger lists for that app (`folders_created` plus the app's state folder) and its images (`docker system df -v`), measured on `hemb check` with a time limit, one folder level at a time. | dashboard + check |
| M5 | **Resource use over time** | Per-app CPU and memory history shows an app outgrowing its estimate, or a stuck index. | **No new code:** Glances is already in the catalog, and Home Assistant has a Glances integration that turns it into sensors with history. A connection template `ha-glances` makes that link automatic. Prometheus, Grafana, Netdata or Beszel stay "connect to existing". `hemb check` reads `docker stats --no-stream` once to flag an app above its `ram_peak_mb`. | catalog connection template |
| M6 | **Logs for troubleshooting** | Logs are rotated (PR #27) but nobody can see them without a terminal. | The app card gets "Show recent log" (`docker compose logs --tail 200`), and `hemb report` writes a support bundle for the field test: versions, `hemb check` output, plan warnings and the last log lines, with secrets removed by value (HEMB knows every secret it holds). | dashboard + CLI, S2 (field-test kit) |
| M7 | **One alert path** | Each piece (Diun, Backrest, health) would notify on its own. | Everything goes to Home Assistant's notify service, already planned for S4 in practices.md §3.7. Listed so M1–M4 feed the same path rather than adding their own. | S4 |

**Status:** M1, M2 and C4 are built (`internal/ops/containers.go`): `hemb check` and the dashboard's app list read
`RestartCount`, `State.Restarting`, `OOMKilled` (with the container's own memory limit, when it has one),
`ExitCode`, `State.Error`, `Health` and `StartedAt` from the stack listing's `docker inspect`, and say in words
what's wrong and what to do. An app that answers its probe but keeps restarting now shows as needing attention.
Docker keeps no restart history, so "keeps restarting" means Docker is restarting it now, or it restarted at least
twice and its current run is under 10 minutes old. A test against a real daemon:
`HEMB_TEST_DOCKER=1 go test ./internal/ops -run RealDocker`. M3 (drift) and M4 (sizes per app) are still to do.

## 3. Cleanup

The ledger, `remove`, `purge`, `clean`, the 30-day trash and "never prune" (lifecycle §2) cover the container side.
What's left is inside the apps and their scratch folders:

| # | Gap | Why | Proposed answer | Where |
|---|---|---|---|---|
| C1 | **Scratch folders grow without limit and get backed up** | Plex's `transcode`, Jellyfin's `cache`, Tdarr's and Unmanic's `cache`, Immich's `thumbs` and `encoded-video`, PhotoPrism's `storage/cache`. They sit under `{data_dir}`, so Backrest copies them. Transcode scratch also wears an SSD. | A folder kind `"scratch": true` in the manifest's `folders` (or `role: cache`, matching folder roles): excluded from backups, shown with its size, and optionally on a separate disk or a `tmpfs` with a size cap (ErsatzTV already uses `tmpfs: /transcode`). A `practices.transcode_tmpfs` size (off by default; RAM is the cost). | catalog data, with folder roles (S2/S4) |
| C2 | **Deletions inside apps aren't recoverable** | Sonarr, Radarr and Lidarr delete files outright unless a recycle bin is set; Jellyfin and Immich have their own trash settings. On a family server, "deleted by mistake" is the most common loss. | Turn on each app's own safety net through `api-ensure`, as other settings are: the *arr apps' Recycling Bin path (`{media_dir}/.recycle`) with a cleanup period of 30 days, matching HEMB's trash; Immich's trash retention left at its default and shown. Done per app in the tracker. | catalog data, one app at a time |
| C3 | **Finished downloads pile up** | Download clients keep seeding or keep completed jobs forever; the *arr apps only remove them when told. | `api-ensure` the *arr apps' "Remove completed downloads" (on by default in recent versions; to confirm per app) and a seeding limit in qBittorrent and Transmission chosen at setup (`seed_ratio`, default 2.0 or off). | catalog data |
| C4 | **One-off helpers stay as exited containers** | The login helpers (`qbittorrent-login`, `deluge-login`, `radicale-login`...) run once and stay "Exited (0)". They are harmless but look broken in other tools. | `hemb check` treats an exited service with `restart: "no"` as normal. Leave them (Compose needs them to keep `depends_on` order); document it on the help page. | check + help |

## 4. Configuration of each app: practices that apply to all of them

What exists per app: options, overlays, `gpu` choices, templates, first-run steps, logins, help topics and
connection templates. Missing are settings that a container manager applies **across** apps:

| # | Gap | Proposed answer | Where |
|---|---|---|---|
| A1 | **Heavy jobs all run at once** | Library scans, Immich's machine learning jobs, PhotoPrism's index, Tdarr and Unmanic, Backrest at 3:30, and Diun's checks can overlap and starve the machine at night or, worse, during the evening. A `practices.quiet_hours` window (default `01:00-06:00`) that manifests use for their schedules (`{quiet_start}`), set through each app's own setting or API: Backrest's plan time, Jellyfin's scheduled tasks, Tdarr and Unmanic schedules, Immich's job concurrency. Apps without a schedule setting just ignore it. | `practices` + catalog data |
| A2 | **Priority between apps** (designed in §4.1) | Interactive things (Home Assistant, the voice pipeline, a stream someone is watching) should win over batch work. `cpu_shares` (relative weight, never a hard cap) per tier: hub and voice high, service normal, utility and transcoders low. `oom_score_adj` so the kernel kills a transcoder before a database. Both through the same generated overlay as log rotation. | `practices.priorities` (on in `careful`) |
| A3 | **Memory limits** | `mem_limit` from §5.1's `ram_limit_mb`, only where the app tolerates it, as an option: `practices.memory_limits: off / soft / hard` (soft = `mem_reservation`, hard = `mem_limit`). **Off by default**: PhotoPrism's docs advise against hard limits (unexpected restarts), Immich's say Postgres needs at least 2 GB when limits are used, and Mealie's upstream file already sets `mem_limit: 600m`. Requires the cgroup memory controller (missing on some Raspberry Pi OS installs until `cgroup_enable=memory` is set): `hemb check` tests it. | `practices` (`careful` = soft) |
| A4 | **Graphics for every app that can use it** | `gpu` options exist for Jellyfin, Plex, Emby, ErsatzTV, Tdarr and Unmanic. Missing: Immich (transcoding and machine learning: CUDA, OpenVINO), PhotoPrism (transcoding), Whisper (a GPU image), Tunarr. And one card shared by many apps needs a note: consumer NVIDIA cards limit concurrent encode sessions (raised by NVIDIA in 2024; to confirm the current number). | catalog data per app, in the tracker |
| A5 | **Base URL and names** | When `proxy` is on (S5), apps need their own base URL setting (`JELLYFIN_PublishedServerUrl`, Immich's external domain, Nextcloud's trusted domains). A `url` var per app (`{url.jellyfin}`) filled from the proxy or `{host}:{port}`. | S5, with `proxy` |

### 4.1 One shared pool, with priorities HEMB can turn

isaac asked (2026-11-19) whether HEMB could give the apps a more flexible allocation: services take what they need
from a central pool, set up per app and customizable. Yes. This is how it fits.

**What Go can and can't do.** HEMB's Go code manages its own memory and threads only. The apps run in separate
containers, and the Linux kernel shares the machine between them through cgroups. Go has no say over that. What HEMB
*can* do is set the kernel's sharing rules for each container, through Docker. It sets the rules and steps back: it
never sits between the apps and the processor, memory or disk (the rule in APP_STANDARD.md).

**The pool is already there.** With no limits set (today's catalog, except Mealie's upstream `mem_limit`), every
container draws from the whole machine as it needs. What's missing is a way to say who wins when two apps want the
same thing at once, and that is what this section adds. Three layers, each optional:

1. **Weights, not caps (the default when the setting is on).** Each app gets a profile. The profile sets
   `cpu_shares`, the relative weight the kernel uses only when the processor is busy (an idle machine lets any app
   use all of it). It also sets `mem_reservation`, a soft floor the kernel tries to keep for the app when memory runs
   short, and `oom_score_adj`, so a transcoder is stopped before a database. All three go into the generated overlay
   that log rotation already uses (`compose.hemb.yaml`), so they survive a restart and a power cut.

   | Profile | `cpu_shares` | Memory | Example apps (default) |
   |---|---|---|---|
   | `interactive` | 2048 | reservation = `ram_mb`; least likely to be killed | Home Assistant's helpers, Whisper, Piper, openWakeWord, Mosquitto, Music Assistant |
   | `streaming` | 1536 | reservation = `ram_mb` | Jellyfin, Plex, Emby, ErsatzTV, Navidrome, Lyrion, Audiobookshelf |
   | `normal` | 1024 (Docker's default) | none | most services and the *arr apps |
   | `background` | 256 | none; first to be killed | Tdarr, Unmanic, Backrest, Duplicati, PhotoPrism's index, Immich's machine learning |
   | `database` | 1024 | reservation = what the app needs (Immich's Postgres: 2 GB per Immich's docs); last to be killed | every Postgres, MariaDB, Redis and Valkey helper |

   The default profile per app comes from the catalog (a `profile` field next to `requires`, filled from tier and
   `cpu`). Hard caps (`mem_limit`, `cpus`) stay the separate opt-in safety net of A3.

2. **Live adjustment (adaptive mode, off by default).** Weights can change while containers run:
   `docker update --cpu-shares` (and `--memory-reservation`) applies at once, with no restart. HEMB uses that for a
   small set of rules it checks every minute or so from its own service, out of band:
   - **Someone is watching:** Jellyfin's `/Sessions` or Plex's `/status/sessions` shows a playing item (HEMB already
     holds both logins). Background apps drop to a lower weight (for example 64) until playback has stopped for 10
     minutes, then go back to their profile.
   - **Someone is talking to the assistant:** the voice services keep the top weight; nothing to do except never
     lower them.
   - **Quiet hours** (A1): background apps go up to `normal` during the window, so overnight work finishes sooner.
   - **Pausing is better than slowing where the app can do it.** Tdarr, Unmanic and Immich's job queues can be paused
     through their own APIs (to confirm per app), which frees memory as well as processor time. `docker pause` is
     not used: it freezes an app mid-write and its clients time out.

   Safety: every change is recorded, a weight is the only thing adaptive mode touches, and memory is never taken
   back from a running app (lowering a cap below what an app uses gets it killed). If HEMB stops, the containers
   keep their last weights. The next `hemb apply` or a Compose recreate puts the profile's values back, so nothing
   drifts for long. `hemb check` shows the current weight next to the profile's.

3. **Customizable per app.** The wizard's "Server practices" step and each app's card in the dashboard show the
   profile as a choice ("Gets priority", "Normal", "Runs in the background", or "Custom": your own weight and
   reservation). In `hemb.json` it is a setting like any other:

   ```json
   "practices": {
     "resources": {
       "mode": "weights",
       "adaptive": false,
       "profiles": {"tdarr": "background", "jellyfin": "streaming"},
       "custom": {"photoprism": {"cpu_shares": 512, "mem_reservation_mb": 2048}}
     }
   }
   ```

   `mode`: `off` (today), `weights` (layer 1) or `adaptive` (layers 1 and 2). Keys left out use the catalog's
   profile, so a family can ignore all of it. The `careful` profile turns on `weights`; `adaptive` is always the
   person's own choice.

**When it's offered.** isaac's rule: the shared pool is only an option when the setup meets certain criteria. HEMB
checks them in `hemb check` and in the wizard. If a check fails, the choice is greyed out with the reason in plain
words, and the apps keep today's static behaviour (no weights, no live changes). Nothing breaks.

| # | Criterion | How HEMB checks | If it fails, the person sees |
|---|---|---|---|
| P1 | **The apps are containers HEMB installed on this machine.** Connect-only apps, Home Assistant OS and its add-ons, NAS app stores (Synology, Unraid, TrueNAS) and apps on other hosts are outside the pool: HEMB doesn't control how their machine shares resources. | `Instance.Install` and the ledger; one pool per machine (with S5, each host gets its own pool) | "Priorities only apply to the apps HEMB runs on this machine. Jellyfin runs on your NAS, so its NAS decides." The rest of the pool still works. |
| P2 | **Docker can set CPU weights and memory reservations here.** | `docker info --format {{json .}}`: `CgroupVersion` (2 preferred), `CpuShares` and `MemoryLimit` true, no "No memory limit support" warning | "This machine's Docker can't share memory by priority. On Raspberry Pi OS, add `cgroup_enable=memory` to `/boot/firmware/cmdline.txt` and restart." (The path is to confirm per Pi OS version.) |
| P3 | **Rootful Docker, or rootless with the cpu and memory controllers delegated.** Rootless Docker only gets controllers that systemd hands it. | `docker info` `Rootless`; with rootless, read `cgroup.controllers` for the user's systemd slice | "Docker runs rootless here without CPU and memory control. See Docker's rootless guide on delegating cgroup controllers, or keep the static setup." |
| P4 | **At least 2 processor cores and enough memory for the apps' typical use.** Priorities share a pool. They can't make a pool that is too small big enough. | `sysinfo` cores, and RAM against the plan's total (`ram_mb` + 600 MB, as `fit()` adds it today) | "These apps need about 9 GB at normal use and this machine has 8 GB. Priorities can't fix that: remove an app or add memory." |
| P5 | **Swap or zram for adaptive mode** (recommended for weights). Without it, a memory spike kills a process instead of slowing it, and memory reservations have nothing to give way to. | `/proc/meminfo` `SwapTotal` (D8) | "Adaptive mode needs swap. Add a swap file (the help page shows how) or keep fixed priorities." |
| P6 | **For adaptive mode, HEMB's service runs all the time** (`hemb serve` as a system service). Live changes need something awake to make them and to undo them. | systemd unit enabled and active (S3's boot check) | "Adaptive mode needs HEMB's service running at boot. `sudo hemb service install` sets it up." (Command to be added in S3.) |
| P7 | **For the "someone is watching" rule, HEMB can see playback.** | Jellyfin, Plex or Emby installed or connected, with a working login (`hemb check` login status) | That rule is left out and the others still run: "HEMB can't see what's playing, so background jobs won't slow down during a film." |

P1 to P4 gate `weights`; `adaptive` also needs P5 and P6. P7 only switches its own rule. Every result is a line in
`hemb check`'s host group, so a machine that later passes (swap added, Pi fixed) offers the option on the next check.

Disk is the one resource not in the first version. Docker can weight disk access (`blkio_config.weight`), but on
cgroup v2 hosts it only works with the BFQ I/O scheduler, which most installs don't use (to confirm on Debian 12
and Ubuntu 24.04). Pausing a background app's queue (layer 2) frees the disk more reliably.

## 5. Resources for each app

### 5.1 What the catalog should know (proposed schema)

`requires` today: `ram_mb` (one typical number), `x86_v2`, `arch`, `docker`. The engine adds `ram_mb` over all
installed apps plus 600 MB for the system and warns when the total is above the machine's RAM; the wizard warns
when one app wants more than half. Proposed additions, all optional, all data:

```json
"requires": {
  "ram_mb": 450,           // typical, idle to light use (unchanged meaning)
  "ram_peak_mb": 2000,     // during a scan, index, transcode or model load
  "ram_limit_mb": 3000,    // safe hard limit if memory limits are on; 0 = never limit this app
  "cpu": "burst",          // idle | light | burst | heavy: how much processor it uses while working
  "disk_mb": 500,          // app state at first start, beside {data_dir}/<id>
  "grows": "metadata and images per film; cache = largest file x streams",
  "image_mb": 800,         // download size of its images (filled by cmd/catalog-check from the registry)
  "gpu": "recommended",    // none | optional | recommended | required
  "when": [                // figures that depend on an option
    {"if": "model=medium-int8", "ram_mb": 2500, "ram_peak_mb": 3500}
  ]
}
```

- `image_mb` is the one figure HEMB can measure itself: the weekly catalog refresh already asks each registry for
  every image's manifest, which lists layer sizes.
- The rest are estimates and say where they came from in a `source` note (upstream docs, or measured on the test
  VM). `ram_peak_mb` totals feed D8 (swap), `disk_mb` and `image_mb` feed D5, `ram_limit_mb` feeds A3, `cpu` feeds
  A2 and the wizard's "this machine will be busy" note.
- A catalog test requires `ram_peak_mb`, `cpu`, `disk_mb` and `gpu` for every installable component, so new apps
  can't skip them; the tracker gets a Resources column.

### 5.2 Per-app table

> **Now in the catalog (2026-11-19).** These figures moved into each app's `requires` (step 1 of section 6), with
> the Immich and PhotoPrism corrections from 5.3. The live table is [APP_RESOURCES.md](APP_RESOURCES.md), generated
> from the catalog; change figures there, in the manifests, not here. This table stays as the original analysis.

From the catalog on `main` (containers, typical RAM, ports, writable and read-only mounts) plus estimates for the
new fields. **Estimates are marked "est."**; figures quoted from upstream docs are marked with ★ and listed in §5.3.
Writable mounts are under `{data_dir}/<id>` unless named; `library` is `{library_root}` mounted at `/data`, `media`
is `{media_dir}`. "Grows with" is what makes the app's state folder bigger over time.

**Hubs and platform**

| App | Containers | RAM typical / peak (est.) | CPU | State at start / grows with | GPU | Ports | Writes | Reads only |
|---|---|---|---|---|---|---|---|---|
| Home Assistant | (connect-only: HAOS) | 2 GB machine minimum (to confirm) | light | 32 GB disk for HAOS (to confirm) / history database, backups | none | 8123 | | |
| Music Assistant | 1, host network | 500 / 1000 MB | light | 200 MB / library cache | none | 8095 | own state | |
| Mosquitto | 2 (login helper + broker) | 30 / 50 MB | idle | 1 MB / retained messages | none | 1883 | config, data | |

**Services: video**

| App | Containers | RAM typical / peak (est.) | CPU | State at start / grows with | GPU | Ports | Writes | Reads only |
|---|---|---|---|---|---|---|---|---|
| Jellyfin | 1, host network | 450 / 2000 MB; ★ machine 4 GB (Linux, no desktop), 8 GB recommended | burst; heavy when transcoding without a GPU | 300 MB / metadata and images (1–5 GB per few thousand titles), ★ cache = largest file × streams | ★ recommended | 8096 | config, cache | media |
| Plex | 1, host network | 600 / 2000 MB | burst; heavy without a GPU | 500 MB / metadata (often 10+ GB on large libraries), transcode scratch | recommended (Plex Pass for hardware) | 32400 | config, transcode | media |
| Emby | 1 | 500 / 2000 MB | burst; heavy without a GPU | 300 MB / metadata, cache | recommended | 8096 | own state | media |
| ErsatzTV | 1 (+ `tmpfs` transcode) | 500 / 1500 MB | heavy while a channel plays | 200 MB / channel guide data | recommended | 8409 | own state | media |
| Tunarr | (connect-only) | n/a | heavy while a channel plays | n/a | recommended | 8000 | | |
| Tdarr | 1 | 500 / 2000 MB | heavy (that's its job) | 500 MB / cache = files in flight | recommended | 8265 | configs, server, logs, cache, **media (rw)** | |
| Unmanic | 1 | 400 / 1500 MB | heavy | 200 MB / cache = files in flight | recommended | 8888 | own state, cache, **media (rw)** | |
| Tvheadend | 1 (+ tuner overlay) | 300 / 600 MB | light; burst when recording several | 100 MB / recordings in `recordings_dir` | none | 9981 | own state, recordings | |
| Owncast | 1 | 300 / 1500 MB | heavy while streaming | 100 MB / stream segments | optional | 8080 | own state | |

**Services: photos, files, music, books, home**

| App | Containers | RAM typical / peak (est.) | CPU | State at start / grows with | GPU | Ports | Writes | Reads only |
|---|---|---|---|---|---|---|---|---|
| Immich | 3 (+1 with machine learning): server, Valkey, Postgres, ML | 2500 / 6000 MB; ★ machine minimum 6 GB, 8 GB recommended; ★ 4 GB only with ML off | ★ 2 cores min, 4 recommended; heavy during import | 1 GB + ML models (~1–2 GB, est.) / ★ thumbnails and transcodes add 10–20 % of the library | optional (CUDA, OpenVINO; no `gpu` option yet) | 2283 | photos_dir (its upload store), postgres, model-cache | |
| PhotoPrism | 2: app, MariaDB | 2000 / 4000 MB; ★ 3 GB min, RAM ≈ cores | ★ 2 cores min; heavy during index | 500 MB / sidecars, thumbnails, cache (often 10–30 % of the library, est.) | optional | 2342 | storage, database | photos_dir (:ro, `READONLY`) |
| Nextcloud | 3: app, Postgres, Redis | 1000 / 2000 MB; ★ 512 MB per PHP process recommended | light; burst on sync and previews | 1 GB / files in `files_dir`, previews | none | 80 | html, files_dir, postgres | |
| Syncthing | 1 | 80 / 500 MB | burst while scanning | 50 MB / index database per synced folder | none | 8384 | own state, photos, home videos | |
| Navidrome | 1 | 150 / 400 MB | light; burst on scan and transcode | 50 MB / cover cache | none | 4533 | own state | music_dir |
| Gonic | 1 | 100 / 300 MB | light | 50 MB / cache, podcasts | none | 4747 | data, cache, playlists, podcasts_dir | music_dir |
| Lyrion | 1, host network | 400 / 800 MB | light; burst on scan | 200 MB / artwork cache | none | 9000, 3483 | own state, playlists | music_dir |
| Audiobookshelf | 1 | 200 / 600 MB | light | 100 MB / metadata, podcast downloads | none | 13378 | config, metadata, audiobooks_dir, podcasts_dir | |
| Kavita | 1 | 200 / 800 MB | burst on scan | 100 MB / cover cache | none | 5000 | own state, books_dir | |
| Komga | 1 | 500 / 1500 MB (Java) | burst on scan | 200 MB / thumbnails, database | none | 25600 | own state, comics_dir | |
| Calibre-Web | 1 | 200 / 400 MB | light | 50 MB / calibre_library | none | 8083 | own state, calibre_library | |
| Mealie | 1 (upstream `mem_limit: 600m`) | 350 / 600 MB | light | 100 MB / recipe images | none | 9000 | own state | |
| Tandoor | 2: app, Postgres | 500 / 1000 MB | light | 200 MB / recipe images, static files | none | 8080 | mediafiles, staticfiles, postgres | |
| Grocy | 1 | 150 / 300 MB | idle | 50 MB / product images | none | 9283 | own state | |
| Radicale | 2: login helper, server | 30 / 60 MB | idle | 1 MB / calendars and contacts | none | 5232 | own state, its login file | |
| Gerbera | 1, host network | 150 / 400 MB | burst on scan | 50 MB / database | none | 49152 | own state | media |

**Services: voice**

| App | Containers | RAM typical / peak (est.) | CPU | State at start / grows with | GPU | Ports | Writes | Reads only |
|---|---|---|---|---|---|---|---|---|
| Whisper (speech to text) | 1 | 1000 MB at the default tiny model; small ≈ 1.5 GB, medium ≈ 3 GB (est., per `model`) | heavy for a second per request; needs x86-64-v2 | model files 75 MB (tiny) to 1.5 GB (medium) (est.) / nothing | optional (a GPU image, not in the catalog yet) | 10300 | own state | |
| Piper (text to speech) | 1 | 300 / 500 MB | burst per sentence | voice files 20–100 MB per voice (est.) | none | 10200 | own state | |
| openWakeWord | 1 | 200 / 300 MB | light, continuous | 10 MB / nothing | none | 10400 | own state | |

**Acquisition**

| App | Containers | RAM typical / peak (est.) | CPU | State at start / grows with | GPU | Ports | Writes | Reads only |
|---|---|---|---|---|---|---|---|---|
| Sonarr, Radarr, Lidarr | 1 each | 250 / 600 MB each | light; burst on import and RSS sync | 100 MB / database, logs, backups (Lidarr's metadata is larger) | none | 8989, 7878, 8686 | own state, library | |
| Prowlarr | 1 | 250 / 400 MB | light | 50 MB / history | none | 9696 | own state, library | |
| Bazarr | 1 | 250 / 500 MB | light; burst on subtitle sync | 50 MB / database | none | 6767 | own state, library | |
| qBittorrent | 2 (+ VPN overlay: Gluetun) | 300 / 1000 MB (grows with torrents) | burst; disk I/O heavy | 20 MB / downloads in library | none | 8080 | own state, library | |
| Transmission | 1 | 150 / 500 MB | burst | 10 MB / downloads | none | 9091 | own state, library | |
| Deluge | 2: login helper, server | 200 / 600 MB | burst | 10 MB / downloads | none | 8112 | own state, library | |
| SABnzbd | 2: key helper, server | 250 / 800 MB | burst on unpack and repair | 20 MB / downloads, temp | none | 8080 | own state, library | |
| NZBGet | 1 | 150 / 500 MB | burst on unpack and repair | 20 MB / downloads, temp | none | 6789 | own state, library | |
| Seerr (Jellyseerr) | 1 | 300 / 500 MB | light | 50 MB / cache | none | 5055 | own state | |
| Ombi | 1 | 300 / 500 MB | light | 50 MB / database | none | 3579 | own state | |

**Utilities**

| App | Containers | RAM typical / peak (est.) | CPU | State at start / grows with | GPU | Ports | Writes | Reads only |
|---|---|---|---|---|---|---|---|---|
| Backrest | 1 | 80 / 1000 MB (restic during a backup or check) | burst nightly | 50 MB / restic cache; the repository grows on the backup target | none | 9898 | config, data, cache, ssh, backup_dir, /mnt | data_dir, media |
| Duplicati | 1 | 400 / 1000 MB | burst nightly | 100 MB / local database | none | 8200 | own state, backups | backup_source |
| Diun | 1 | 30 / 60 MB | idle | 5 MB | none | (none) | own state | Docker socket |
| Glances | 1, host network | 60 / 100 MB | light | 0 | none | 61208 | | Docker socket |
| Tautulli | 1 | 150 / 300 MB | light | 50 MB / play history | none | 8181 | own state | |
| Jellystat | 2: app, Postgres | 400 / 800 MB | light | 100 MB / play history, its own backups | none | 3000 | postgres, backup-data | |

**Devices and connect-only programs** (Echo Dot, Kodi, MPD, Mopidy, OwnTone, Snapcast, MiniDLNA, Readarr, the
native Mosquitto and the Echo speech bridge) use the resources of the machine they already run on. HEMB records
their address and port, nothing else. Readarr is connect-only because its project was retired; the speech bridge
runs on the Awexa laptop (amd64 only, ~400 MB).

### 5.3 What upstream docs say, and two corrections

| App | Upstream figure | Catalog today | Correction |
|---|---|---|---|
| Immich | ★ machine RAM minimum 6 GB, 8 GB recommended; 4 GB only with machine learning off; 2 cores minimum, 4 recommended; Postgres needs at least 2 GB if Docker resource limits are used; thumbnails and transcodes add 10–20 % to the library; the ML container on amd64 needs x86-64-v2 ([requirements](https://docs.immich.app/install/requirements)) | `ram_mb: 2500`, no `x86_v2` (although `sysinfo` names Immich's ML as the reason x86-64-v2 is checked) | `ram_peak_mb` 6000 so the plan's peak total reflects the docs; `x86_v2: true` under `when: machine_learning=true` |
| PhotoPrism | ★ at least 2 cores and 3 GB of RAM, RAM should match the number of cores, at least 4 GB of swap, avoid hard memory limits, local SSD for the database and cache ([getting started](https://docs.photoprism.app/getting-started/)) | `ram_mb: 2000` | `ram_peak_mb` 3000+, `ram_limit_mb: 0` (never limit), and the swap warning (D8) |
| Jellyfin | ★ 4 GB may be enough for a Linux server without a desktop, 8 GB recommended; transcoding cache = largest file × concurrent streams; "Not having a GPU is NOT recommended" ([hardware selection](https://jellyfin.org/docs/general/administration/hardware-selection)) | `ram_mb: 450` (the app's own use, which is fine) | `gpu: recommended`; the cache rule in `grows` |
| Nextcloud | ★ 128 MB per PHP process minimum, 512 MB recommended; 256 MB for the built-in updater ([system requirements](https://docs.nextcloud.com/server/latest/admin_manual/installation/system_requirements.html)) | `ram_mb: 1000` | none needed |
| Home Assistant OS | 2 GB RAM and 32 GB disk (HA's install pages; to confirm the current figures) | connect-only | none; shown in the wizard when HAOS is the plan |

One meaning to settle: upstream pages give a **whole-machine minimum**, while `ram_mb` is **the app's own share**,
added to the others. The proposed `ram_peak_mb` keeps that meaning (the app's own peak), and a `machine_min_mb`
note in `source` keeps the upstream figure for the wizard's "this machine is too small for Immich" message.

---

## 6. Recommended priority

| Order | What | Size | Sprint | Why first |
|---|---|---|---|---|
| 1 | **Resource data in the catalog** (§5.1 schema, §5.2 figures, §5.3 corrections, `image_mb` from the refresh job), a catalog test, and a Resources column in the tracker | medium, data + one struct | S2 | Everything else (disk check, swap warning, limits, priorities) reads it. The two corrections stop the wizard from offering Immich and PhotoPrism on machines too small for them. |
| 2 | **Docker-state checks** (M1 crash loops and memory kills, M3 drift, M4 sizes per app) | small, read-only | S2/S3 | The field test needs them: "it's green but it keeps restarting" is the failure nobody sees today. |
| 3 | **Deployment fixes**: D1 grace period (catalog test), D6 time zone (catalog test), D3 network pool check, D5 Docker-root free space, D4 HEMB's own folders in the backup | small each | S2–S4 | Cheap, and D1 and D4 prevent the two ways a home loses data during normal use. |
| 4 | **One shared pool with priorities** (§4.1): per-app profiles as weights in the overlay (`practices.resources.mode: weights`, on in `careful`), customizable in the wizard and on each app card; then adaptive mode (live `docker update` while someone is watching, quiet hours, pausing queues), off by default. Hard memory limits (A3) stay a separate opt-in | medium, then medium | S3 (weights), S4 (adaptive) | Needs item 1's figures; the power-cut drill tests the weights, and adaptive mode needs the Jellyfin and Plex logins HEMB already holds. |
| 5 | **Per-app housekeeping** (C2 recycle bins, C3 completed downloads, A4 graphics for Immich, PhotoPrism and Whisper, A1 quiet hours) | small per app | tracker order | Follows isaac's one-app-at-a-time rule; each app's row in the tracker gains its housekeeping and resource items. |
| 6 | **C1 scratch folders** out of backups and optionally on `tmpfs`; M6 logs and `hemb report` | small | S2 (report), S4 (with folder roles) | `hemb report` helps the field test; scratch folders come with the backup plan built from folder roles. |
| 7 | **M5 Glances → Home Assistant** connection template | small | any | Resource history with no new code. |

## 7. Questions for isaac

1. **Memory limits off by default** (only priorities and soft reservations in `careful`)? Recommended yes: hard limits
   cause restarts that look like bugs, and two upstream projects warn against them.
2. **Recycle bins on by default** for the *arr apps (30 days, like HEMB's trash)? Recommended yes: it uses disk but
   makes "deleted by mistake" recoverable.
3. **Quiet hours**: is 1 AM to 6 AM right for heavy jobs in your home?
