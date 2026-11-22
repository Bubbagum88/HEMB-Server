# Server practices in HEMB

Design, not implementation. Written 2026-11-17 in answer to isaac's question: can the standard practices people use
to run home servers be built into HEMB, as **optional, familiar settings**, so that someone who already knows server
deployment recognizes them, while HEMB stays safe and well organized for a family that doesn't.

Inputs: the [design](design.md), the [roadmap](ROADMAP.md), [lifecycle and family files](lifecycle-and-data.md)
(PR #22), the [app support tracker](APP_SUPPORT.md) and the 2026-11-16 research on
[deployment setups](research/deployment-setups-2026-11-16.md) and [running the apps](research/app-operations-2026-11-16.md).
Everything here keeps the design rule: HEMB is glue. A practice that another program already does (Caddy, Tailscale,
Diun, Backrest, Uptime Kuma) becomes a **catalog component** HEMB sets up and checks; Go only gets a new generic
check or a setting that applies to every app.

## TL;DR

- **Threat model: the home network is trusted.** HEMB treats the home as the safe space (isaac, 2026-11-17). It does
  not lock apps down against the family's own devices by default, and a reverse proxy, HTTPS inside the home or a
  traffic manager are add-ons, not requirements. What the defaults do protect against is what actually goes wrong
  in homes: **something reachable from the internet**, **data lost or corrupted** (disk full, no backup, an app
  deleting originals), **secrets leaking** into files people share, and **updates that break things** unannounced.
- **One `practices` section in `hemb.json`**, named after the practice itself (`log_rotation`, `bind`,
  `no_new_privileges`, `proxy`, `remote_access`, `update_notify`, `backup_rule`...), so a person who knows Compose
  can read and set it, and a family can ignore it and get safe defaults. A short **"Server practices"** page in the
  dashboard shows the same switches with one line each on why.
- **Most of it HEMB already does**: one Compose project per app, config and data in bind mounts outside the
  containers, one `/data` root with a hardlink check, PUID/PGID for every program that writes the library, the
  library read-only for programs that only read it, secrets in a mode-0600 `.env`, host networking only where
  discovery needs it, a restart policy on every app, and the HEMB page locked to the home network with a key.
- **The gaps**, in the order they matter for a home: container logs grow without limit (no rotation on any of 60
  compose files), there is no check of the machine's own safety (secret file modes, Watchtower updating behind
  HEMB's back, nothing published to the internet), images float on `:latest` with no update notice (43 of 55
  images), Docker health checks are absent (0 files), and there is no 3-2-1 rule check or restore test yet. Taking
  apps down and cleaning up, and the read-only vault, are designed in PR #22 and not repeated here.
- **Small, low-risk pieces first** (separate PRs, this sprint): catalog safety tests, a "Safety" group in
  `hemb check`, the `practices` section with log rotation, and Diun as a notify-only update component. The bigger
  add-ons (Caddy, Tailscale, health checks, Docker secrets files) are placed in the roadmap sprints below.

---

## 1. The safe-space threat model

What HEMB defends, and against what, decides every default below.

| Risk | Example in a home | Default answer |
|---|---|---|
| **Reachable from the internet** | A router port forward or UPnP opens Sonarr or the HEMB page to the world | Nothing HEMB installs asks for a port forward. Access from outside is a VPN (Tailscale or WireGuard) add-on, never an open port. `hemb check` warns when it can see an app answering on a public address. |
| **Data lost** | The disk fills with logs; a drive dies with no copy; an app "cleans up" a photos folder | Log rotation on; backups with the 3-2-1 check; family originals read-only to apps (PR #22's vault); never prune volumes. |
| **Data corrupted** | A file-level copy of a running Postgres; two apps writing the same tree | Databases dumped or stopped before backup (PR #22 §1); one writer per folder role (PR #22 §3). |
| **Secrets leaking** | A password pasted into a compose file that ends up in a forum post or a Git repo | Secrets only in `secrets/` and `.env` (0600), never in `hemb.json` or templates; checked by `hemb check`. |
| **Updates breaking things** | Watchtower updates Immich across a breaking release overnight | Pinned versions with deliberate updates (PR #22 §2.4), a notify-only update watcher, and a warning when an auto-updater is running. |
| **The family's own devices** | A child's laptop on the same Wi-Fi | **Trusted by default.** Apps keep their own logins; the HEMB page needs its key. Stricter settings (bind to one address, HTTPS everywhere, dropped privileges) are there for people who want them. |

Not in scope by default: segmenting the home network, an intrusion detection system, a web application firewall.
They fit as add-on components later if someone asks.

---

## 2. The `practices` section

One place, familiar names, safe defaults. Missing keys mean the default, so existing configs don't change meaning.

```json
"practices": {
  "log_rotation":      {"max_size": "10m", "max_file": 3},
  "ha_backup":         true,
  "bind":              "all",
  "no_new_privileges": false,
  "proxy":             {"use": "", "domain": "home.arpa", "https": "internal"},
  "remote_access":     {"use": ""},
  "update_notify":     {"use": ""},
  "auto_update":       "never",
  "backup_rule":       "3-2-1",
  "restore_test":      "weekly",
  "secrets":           "env",
  "healthchecks":      false
}
```

| Setting | Values | Default | What it changes |
|---|---|---|---|
| `log_rotation` | `{max_size, max_file}`, or `false` | on, 10 MB × 3 | A `logging:` block (Docker's `json-file` driver with `max-size`/`max-file`) on every service HEMB installs, through a generated overlay. Never touches the Docker daemon's own settings, which would change the person's other stacks. |
| `ha_backup` | `true`/`false` | on (built) | Before `hemb apply` first changes Home Assistant on a day (a link through its integrations, the voice pipeline), Home Assistant backs itself up to its own disk (`HEMB before changes <date>`). A backup from the same day counts; HEMB keeps its newest 3 and never touches other backups. If the backup fails, apply leaves Home Assistant alone and says why. |
| `bind` | `all`, `lan`, `local` | `all` | Which address published ports listen on: every address (Docker's default), only the server's home address (`server_ip`), or only `127.0.0.1` (when everything goes through `proxy`). Docker's published ports skip host firewalls like ufw, so `lan`/`local` is the familiar way to narrow them. Host-network apps can't be narrowed and say so. |
| `no_new_privileges` | `true`/`false` | `false` | `security_opt: [no-new-privileges:true]` on every service. Off by default because a few images switch user with `su`/`sudo` at start; turned on per app it is tested with `hemb check`. |
| `proxy` | `use`: `""`, `caddy`, or `existing` (Traefik, Nginx Proxy Manager, a NAS's own) | off | Installs Caddy as a component, with one name per app (`jellyfin.home.arpa`) and HTTPS from Caddy's own local certificate authority (`internal`) or a real domain through a DNS challenge (needs a Caddy build with the DNS provider's plugin, to confirm). `existing` only records the URLs, like "connect to existing". |
| `remote_access` | `use`: `""`, `tailscale`, `wireguard` | off | Installs Tailscale (`tailscale/tailscale`, auth key as a required secret) or WireGuard as a component. Tailscale needs no port forward. WireGuard needs one UDP port forwarded on the router, which HEMB gives as a `manual` step: the only exception to SB-1, and the person's choice. |
| `update_notify` | `use`: `""`, `diun` | off | Installs Diun, which watches the images of running containers and sends a notice (Home Assistant, ntfy, email) when a new version exists. It never updates anything. |
| `auto_update` | `never`, `patch`, `per-app` | `never` | Feeds PR #22's update pipeline: `patch` lets HEMB take patch releases itself (with snapshot and roll back), `per-app` follows each manifest's `update.policy`. |
| `backup_rule` | `3-2-1`, `2-1`, `off` | `3-2-1` | What the backup check counts: copies (the original plus each Backrest repository), kinds of storage, and whether one is off-site. |
| `restore_test` | `weekly`, `monthly`, `off` | `weekly` | Roadmap S4's scheduled restore of a sample into a temporary folder, compared with the source. |
| `secrets` | `env`, `files` | `env` | `files` hands secrets to images that read `*_FILE` variables (Postgres, the linuxserver images' `FILE__` prefix) as Compose secrets instead of plain environment variables, so they don't show in `docker inspect`. Per component, only where the image supports it. |
| `healthchecks` | `true`/`false` | `false` | Adds a Docker `healthcheck:` from each component's own `check` probe, and `depends_on: condition: service_healthy` between an app and its database, so a restart after a power cut waits properly. |

A **profile** shortcut fills in the rest for people who don't want to set each one: `home` (the defaults above),
`careful` (adds `bind: lan`, `no_new_privileges: true`, `healthchecks: true`, `update_notify: diun`) and `strict`
(`careful` plus `bind: local` behind `proxy: caddy` with HTTPS, and `secrets: files`). A key set by hand always
wins over the profile.

The web wizard gets this as one optional step after the apps ("Server practices: keep the safe defaults, or choose
careful or strict"), and the dashboard as a page of switches. Both are web work for after wizard part two (#15);
the config, engine and checks come first and don't depend on the page.

---

## 3. Each practice: today, the option, the sprint

"Today" is checked against `main` on 2026-11-17.

### 3.1 Deployment and layout

| Practice | Today | As an option | Sprint |
|---|---|---|---|
| **Docker Compose, one project per app** | Yes: `hemb-<id>`, helpers in the same project (`internal/verbs`) | Always on; not a setting | done |
| **Config and data outside the container** | Yes: bind mounts under `{data_dir}/<id>`; no named volumes in the catalog | A catalog test that keeps it so (no top-level `volumes:`) | now (catalog tests PR) |
| **One `/data` root, media and downloads on one filesystem** | Yes, with the hardlink check (S1) | Folder roles generalize it (PR #22 §3.1) | done / PR #22 |
| **Hypervisor or NAS underneath** | Detected for nothing yet | Proxmox and NAS presets | S11, S12 |
| **Native packages** | Connect-only planned | "Connect to existing" | S2 |

### 3.2 Permissions

| Practice | Today | As an option | Sprint |
|---|---|---|---|
| **One non-root media user (PUID/PGID)** | Yes for every program that writes the library (`catalog/layout_test.go`). 18 of 47 base compose files set no user: most are images that drop root themselves or only write their own config | `hemb check` lists apps running as root inside the container, with a note per app whether its image supports another user | now (Safety checks PR), fixes per app in the tracker |
| **Read-only mounts where an app doesn't write** | Yes for the media library in readers and for Backrest's sources | The vault makes it the rule for family files | PR #22 |
| **No privileged containers, Docker socket read-only** | True today: no `privileged: true`; only Glances mounts the socket, read-only | Catalog test: no `privileged`, the socket only `:ro` and only in components that say why | now (catalog tests PR) |
| **Dropped privileges** | No | `no_new_privileges` (§2), opt-in | S3 with health checks, so breakage shows |

### 3.3 Secrets

| Practice | Today | As an option | Sprint |
|---|---|---|---|
| **Secrets in `.env`, never in compose or images** | Yes: `secrets/<id>.<name>` beside the config, a mode-0600 `.env` per app, `${ENV}` in compose; catalog tests reject secrets in templates | Always on | done |
| **Secret files stay private** | Written 0600, never re-checked | `hemb check` Safety: `web-key`, every `secrets/*` and every `.env` must be 0600 and not readable by others | now (Safety checks PR) |
| **Docker secrets** | No | `secrets: files` (§2) for images with `*_FILE` support | S4 |

### 3.4 Updates

| Practice | Today | As an option | Sprint |
|---|---|---|---|
| **Pinned versions** | No: 43 of 55 images on `:latest` or untagged, and `up -d` never pulls again | PR #22's image lock (tag and digest per app, written at install) | PR #22 / S4 |
| **Deliberate updates** | No update command | `hemb update`, snapshot and roll back (PR #22 §2.4); `auto_update` (§2) | S4 |
| **Update notifications** | No | `update_notify: diun` as a catalog component | now (Diun PR) |
| **No surprise auto-updaters** | Not detected | `hemb check` Safety warns when Watchtower is running and names the apps it would update | now (Safety checks PR) |

### 3.5 Networking and access

| Practice | Today | As an option | Sprint |
|---|---|---|---|
| **Host networking only for discovery** | Yes: `network.mode: host` with a `why`, checked by the catalog tests | Always on | done |
| **Nothing open to the internet** | HEMB never opens ports on the router; the HEMB page answers only loopback and private addresses | `hemb check` Safety: the HEMB page's `AllowRemote` is off; warn if the server itself has a public address on an interface | now (Safety checks PR) |
| **Narrower listening address** | Ports publish on every address | `bind: lan` / `local` (§2): compose files publish `{bind}{port}:...` | S3 |
| **Reverse proxy with names and HTTPS** | No | `proxy: caddy` component with a generated Caddyfile from the installed apps' `provides`; `existing` for Traefik or NPM | S5 (needs per-host addresses) |
| **VPN for remote access** | No | `remote_access: tailscale` / `wireguard` components | S5 |
| **HEMB's own page over HTTPS** | Plain HTTP on the home network | Through the proxy when it's on; otherwise plain HTTP is accepted on a trusted network | S5 |

### 3.6 Backups

| Practice | Today | As an option | Sprint |
|---|---|---|---|
| **restic / Borg / Backrest** | Backrest auto-configured for a drive or share (PR #4) | Always the backup component; others "connect to existing" | done |
| **Back up config and databases consistently** | Backrest copies live Postgres folders | Dump or stop first (PR #22 §1, a `backup` hook per manifest) | S4 |
| **3-2-1 rule** | Not counted | `backup_rule` (§2): the dashboard's backup card shows copies, kinds of storage and off-site, and says which is missing | S4 |
| **Test restores** | No | `restore_test` (§2) | S4 |

### 3.7 Monitoring

| Practice | Today | As an option | Sprint |
|---|---|---|---|
| **Health checks** | `hemb check` probes every app in its own protocol; no Docker `healthcheck:` | `healthchecks: true` (§2), generated from the same probe | S3 |
| **Uptime and resource dashboards** | Glances in the catalog; HEMB's dashboard | Uptime Kuma as a component (image `louislam/uptime-kuma`, tag to confirm), fed the same targets as `hemb check`; Prometheus and Grafana as "connect to existing" | S4 |
| **Alerts** | None | Failures announced through Home Assistant notifications (research §3.2 webhooks) | S4 |

### 3.8 Cleanup

All of it is PR #22: `stop`, `remove` (data kept), `purge` (to trash, after a backup), `clean` for leftovers, driven
by a ledger of what HEMB made. Consistent with the practice here: HEMB never runs `docker system prune`,
`docker volume prune` or `docker image prune -a`, because those reach the person's other stacks.

### 3.9 The machine itself

HEMB advises and checks; it does not change the operating system without being asked (CLAUDE.md: don't change a
running home setup unasked). Each of these is a Safety check with the exact fix, not an automatic change:

- Security updates for the OS are on (`unattended-upgrades` on Debian and Ubuntu).
- Docker is a supported version (already read by `sysinfo`).
- The clock is synced (TLS, backups and logs depend on it) and `tz` matches the machine.
- SSH, if running, refuses passwords for root. Advisory only on a trusted home network.

---

## 4. Security baseline checklist

The checklist HEMB holds itself to, and what `hemb check` reports in its **Safety** group. Each line says how it
is checked. "Required" lines are on for every profile; "Recommended" lines are on in `careful` and `strict`;
"Optional" lines are on in `strict` or when the person turns them on. The items follow the container-runtime
advice of the CIS Docker Benchmark and the OWASP Docker Security Cheat Sheet, scaled to a trusted home network.

| # | Item | Level | Checked by |
|---|---|---|---|
| SB-1 | No HEMB-installed app needs a router port forward; remote access only through a VPN add-on (WireGuard's one UDP port is the person's explicit choice) | Required | catalog review; `remote_access` |
| SB-2 | The HEMB page answers only this machine and private networks, and needs its key | Required | `internal/web` (exists); Safety check |
| SB-3 | Secrets never in `hemb.json`, templates, compose files, logs or the repo | Required | catalog tests (exist); `secrets` |
| SB-4 | `web-key`, `secrets/*` and every `.env` are mode 0600 | Required | Safety check |
| SB-5 | No container runs `privileged`; the Docker socket is mounted only read-only, only where a component says why | Required | catalog test |
| SB-6 | App data in bind mounts under `data_dir`; no named volumes | Required | catalog test |
| SB-7 | Every long-running service has a restart policy | Required | catalog test |
| SB-8 | Container logs are rotated | Required (can be turned off) | `log_rotation`; generated overlay |
| SB-9 | Programs that write shared folders run as the media user | Required | `catalog/layout_test.go` (exists) |
| SB-10 | Programs that only read the library mount it read-only; family originals are read-only to every app | Required | layout test (exists); vault (PR #22) |
| SB-11 | No auto-updater changes HEMB's apps behind its back | Required | Safety check (Watchtower) |
| SB-12 | Backups exist, are recent, and follow the chosen rule; a restore test passes | Required once backups are set up | S4 checks |
| SB-13 | Images are pinned to a digest; updates go through the update pipeline | Recommended | PR #22 image lock |
| SB-14 | Update notices for every app | Recommended | `update_notify` |
| SB-15 | Health checks on every app with a probe; apps wait for their databases | Recommended | `healthchecks` |
| SB-16 | Apps run as a non-root user wherever the image allows | Recommended | Safety check lists them |
| SB-17 | `no-new-privileges` on every service | Optional | `no_new_privileges` |
| SB-18 | Published ports bound to the home address or loopback | Optional | `bind` |
| SB-19 | Names and HTTPS through a reverse proxy | Optional | `proxy` |
| SB-20 | Secrets passed as files, not environment variables, where the image supports it | Optional | `secrets: files` |
| SB-21 | OS security updates on, clock synced, SSH without root passwords | Recommended (advice only) | Safety check |

---

## 5. Order of work

**Now (S1/S2, separate small PRs, none overlapping PR #22 or wizard part two):**

1. **Catalog safety tests** (SB-5, SB-6, SB-7): no `privileged`, the Docker socket only read-only and only with a
   reason, no named volumes, a restart policy on every long-running service. Data and tests only.
2. **Safety group in `hemb check`** (SB-2, SB-4, SB-11, SB-16): secret file modes, Watchtower detection, apps running
   as root, the page's network lock. Read-only checks; it changes nothing on the machine.
3. **`practices` in the config with log rotation** (SB-8): the config section, the generated overlay, docs. Other
   settings are refused until the feature that uses them exists, so a typo is never silently ignored.
4. **Diun component** (SB-14): notify-only update watcher, with its notice going to Home Assistant or ntfy.

**Later, by sprint:**

| Sprint | Practices |
|---|---|
| S3 power-cut recovery | `healthchecks`, `depends_on: service_healthy`, `bind`, `no_new_privileges` (tested by the restart drill) |
| S4 backups you can trust | `backup_rule`, `restore_test`, database dumps before backup, `secrets: files`, `auto_update` with PR #22's pipeline, Uptime Kuma, failure alerts through Home Assistant |
| S5 hosts | `proxy` (Caddy or existing) with names per host, `remote_access` (Tailscale, WireGuard), HEMB's page through the proxy |
| S11, S12 | the same settings mapped onto Proxmox and NAS presets |
| Web, after #15 | the wizard's "Server practices" step and the dashboard page |

## 6. Questions for isaac

1. **Log rotation on by default** (10 MB × 3 per container)? It's the one default that changes every app's compose
   setup on the next apply. Recommended yes: full disks are the most common way a home server stops.
2. **Profiles named `home`, `careful`, `strict`**, or would you rather people only see the individual switches?
3. **Remote access:** Tailscale first (simplest, needs a Tailscale account) or WireGuard first (no account, needs one
   router port)? Recommended Tailscale, since it needs no port forward and keeps SB-1 true.
