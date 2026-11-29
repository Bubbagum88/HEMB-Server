# Roadmap

How HEMB grows from a proof of concept into something a family can install and forget. Written 2026-11-16.

The plan is a set of **themed milestones**, each ending in a release, broken into **sprints of about two weeks**.
Every sprint has a goal, a short list of items and a "done when" line that can be checked. Dates are targets, not
promises: when a sprint slips, the next one moves, and the sprint log at the bottom says why.

Inputs: the [design](design.md), the "Next" list in the [README](../README.md), the open items in the
[Awexa runbook](awexa-setup.md), and the 2026-11-16 [research on how people run home servers](research/deployment-setups-2026-11-16.md) (most run Docker; 80%
use two or more machines; Proxmox 45%, Home Assistant OS 29%, TrueNAS 19%, Unraid and Synology about 10% each). That
research gives the platform order used below: one Linux Docker machine done well first, then several machines with
Home Assistant OS as something HEMB connects to, then Proxmox, then the NAS systems, then Windows and Mac, native
installs and Kubernetes last.

## Rules every sprint follows

These are the project rules in [AGENTS.md](../AGENTS.md) and [CLAUDE.md](../CLAUDE.md), restated as the definition of
done for any item:

- `gofmt -l .` prints nothing, `go vet ./...` and `go test ./...` pass, CI is green on every target.
- Go 1.22, the standard library plus the few modules AGENTS.md lists (YAML, websocket, DNS). Anything else is written against the standard library.
- **Ask, don't assume:** no new feature scans a network the person didn't list, or changes a running setup without
  being asked.
- **Glue, not features:** if another program already does it (Backrest, Home Assistant, Sonarr, Watchstate), HEMB
  sets that program up and checks it.
- Secrets stay out of templates, `hemb.json`, logs, tests and commits.
- README and the docs are updated in the same change as the behavior.
- Facts about other software (images, ports, API paths) are verified, or marked "(to confirm)" in
  [protocols.md](protocols.md).

## Milestones at a glance

| Milestone | Theme | Sprints | Release |
|---|---|---|---|
| **M1** | One machine, done well | S1, S2, then the field test | v0.1.0 (after the real-world test passes) |
| **M2** | Comes back by itself | S3, S4 | v0.2.0 |
| **M3** | Many machines, one dashboard | S5, S6 | v0.3.0 |
| **M4** | Finds your speakers and talks back | S7, S8 | v0.4.0 |
| **M5** | Move house (migrate) | S9, S10 | v0.5.0 |
| **M6** | Runs where you already are | S11, S12 | v0.6.0 |
| Later | Windows and Mac, native installs, Kubernetes, going public | backlog | |

Releases are published by a person from GitHub's Releases page ([releasing.md](releasing.md)); nothing is tagged
without asking first.

### Running alongside: server practices

The standard ways people run home servers (log rotation, update notices, health checks, 3-2-1 backups, a reverse
proxy, VPN access) become optional settings in a `practices` section of the config, with safe defaults for a home
network that is trusted. The design, a security baseline checklist and the sprint for each practice are in
[practices.md](practices.md): the small pieces land in S1/S2, then S3 (health checks, bind address), S4 (backup
rule, restore tests, Docker secrets) and S5 (Caddy, Tailscale).
What a container manager still needs on top of that (resource figures per app, Docker-state checks, database
stop times, network ranges, backing up HEMB itself, per-app housekeeping) is in [container-practices.md](container-practices.md).

### Running alongside: robustness

How bugs are kept out and unfinished features get finished (power-cut-safe writes, one lock for changes, a
service unit, a supported Go, a weekly real-Docker job, fuzzing, CLI tests) is in [ROBUSTNESS.md](ROBUSTNESS.md),
with the PRs in order. R1 to R5 come before v0.1.0 is published.

### Running alongside: help and control from HEMB

A "how do I…" help for each home ([help.md](help.md)) grows with the milestones rather than in a sprint of its own:

- **Now:** the Help tab and `hemb howto`: help topics in the catalog, answered by the programs in the home with their
  real addresses; Piper's voice, Whisper's model and language, and the graphics device become options HEMB can
  change and apply from the page.
- **S2:** help entries for "connect to existing" apps and each app's first-run steps; the catalog refresh job also
  checks help links.
- **S5:** read the current settings from the programs (Home Assistant's voice assistants through its API) so help
  names what each assistant actually uses, per machine.
- **S8:** change voice assistant settings through Home Assistant's own API from the Help tab, after a confirmation.

---

## M1: One machine, done well (v0.1.0)

One Linux machine running Docker is the base case, and it is also what runs inside most Proxmox VMs and LXCs. The
goal is that a fresh install on it is right the first time: storage, permissions, graphics and existing stacks.

### S1: Finish what's in flight, harden the single host (Nov 16 – Nov 27)

Goal: close the open threads and make the install itself correct on any ordinary Linux box.

- Radicale's login as a proper secret option, so shared calendars join the wizard's Family hub (in progress).
- Backrest set up automatically (repository and backup plan), instead of a "needs you" step (in progress).
- Host detection in `sysinfo`: Docker Compose v2 present, rootful or rootless, CPU architecture, free space per
  folder, `/dev/dri` and the `render` group's GID read from the host, NVIDIA toolkit present.
- One media user and group (PUID/PGID or `user:`) applied to every manifest, so the *arr apps can move each other's files.
- One `/data` layout with `media/` and `downloads/` on the same filesystem, and a **hardlink check** in `hemb check`.
- Graphics passthrough from the detected values (`group_add` with the real render GID), not hard-coded.

Done when: on a clean Debian or Ubuntu VM, the wizard's default preset installs, `hemb check` is all green including
the hardlink check, and the Family preset includes Radicale with a generated or chosen password that never appears
in a compose file.

### S2: Existing setups and the field-test kit (Nov 30 – Dec 11)

Goal: HEMB fits into a machine that already runs things, and the real-world test is ready to run in one sitting.

- **Web wizard part two:** the situation, network and scan questions that `hemb setup` asks, in the wizard.
- **Adopt existing stacks:** find running Compose projects (from Docker's own labels), show them, and ask before
  touching any of them.
- **"Connect to existing" for every app:** a URL plus login for any program, however it was installed (native, LXC,
  a Home Assistant add-on). This is the base for multi-machine, Home Assistant OS, Proxmox and migrate later.
- **Network mode per component:** host networking for programs that need discovery (Music Assistant, DLNA, Wyoming
  satellites), bridge for the rest.
- **Field-test kit:** [`docs/field-test.md`](field-test.md), a checklist for the home network (Home Assistant VM, Echo speech bridge,
  the Echo) and for the fresh install on the rebuilt media server, with what to record when something fails.
- **Catalog refresh job:** a scheduled workflow that checks every image and URL in the catalog and opens an issue
  when one moves.
- **Take apps down cleanly** ([lifecycle design](lifecycle-and-data.md)): HEMB creates every folder an app mounts,
  owned by the media user, before the app starts (Docker would make them root-owned); `hemb remove <id>` stops and
  removes an app's containers while keeping its data; `hemb check` lists HEMB's own leftover stacks; a catalog test
  rejects named volumes.
- **Folder roles:** the family's folders (photos, home videos, documents, recipes, contacts, inbox) named once in the
  config and mounted by role, with Immich's uploads moved out of the shared photos folder.

Done when: on a VM that already runs a Jellyfin stack from another tool, the wizard finds it, leaves it alone
unless told otherwise, and connects HEMB's other apps to it; the field-test checklist exists and has been dry-run on
a VM; and on a fresh VM every app's folders are created owned by the media user, and `hemb remove` takes an app's
containers down with its data kept.

### Field test, then v0.1.0 (date chosen by isaac)

The real-world test is on hold by choice and gates the first release. When it runs, it uses the S2 checklist.

Done when: the home network passes `hemb check` (Home Assistant, the speech bridge, the Echo), the rebuilt media
server installs fresh from the release candidate, every problem found is fixed or filed, and isaac says go for
v0.1.0.

---

## M2: Comes back by itself (v0.2.0)

After a power cut, every piece should come back without anyone touching it, and the dashboard should show data that
proves the backups work.

### S3: Power-cut recovery (Dec 14 – Jan 1)

Goal: `hemb check` answers "will this come back after a power cut?" and says exactly what to fix.

First part built ([power-cut-recovery.md](power-cut-recovery.md)): the boot checks (Docker, HEMB's unit, the
speech bridge, restart policies, libvirt autostart and `libvirt-guests`), shares mounted and Docker ordered after
them, the battery/UPS check, machines that answer nothing, the restart note in the activity log and the dashboard
card. Still to do: `hemb service install` (R3), a per-app mount gate instead of ordering all of Docker, Proxmox VMs,
and the hard-reset drill.

- Services enabled at boot (Docker, HEMB's own service, the speech bridge) and a restart policy on every container.
- VMs set to autostart (libvirt today, Proxmox in M6) and shut down cleanly on low battery (`libvirt-guests`).
- **Mount-ready gate:** containers that use a network share wait until it is mounted (systemd automount or a
  health-checked dependency), so Jellyfin and Sonarr never start against an empty folder.
- **Battery or UPS warning:** read `/sys/class/power_supply` and, if present, NUT or apcupsd; warn when a server has
  neither, and suggest the power-off-at-critical settings when it has one.
- A "Recovers after a power cut" card on the dashboard with each check and its fix.

Done when: a test VM is hard-reset and every app comes back green with no one touching it, and the Awexa laptop
shows the no-battery warning with the fix from the runbook.

### S4: Backups you can trust (Jan 4 – Jan 15)

Goal: fill in the dashboard items left out of PR #1 for lack of data, using Backrest and existing tools.

- Backup history chart and last-run status from Backrest's API.
- **Back up now** and **Pause backups** buttons that call Backrest.
- **Restore tests:** a scheduled restore of a sample to a temporary folder, compared against the source, with the
  result on the dashboard.
- Drive health and temperature from SMART (smartctl or a Scrutiny component, whichever fits the glue rule better).
- Home Assistant's own backups pulled through its API rather than copied as files.
- "Update available" reported by `hemb check` (no automatic updates by default).
- From the [lifecycle design](lifecycle-and-data.md): Backrest's plan built from the precious folder roles, with
  database dumps before each backup; pinned image digests and `hemb update` with snapshot and roll back;
  `hemb purge`, the 30-day trash and `hemb clean`; the read-only family vault (`/srv/family`) with inbox folders,
  the "To file" card and the scheduled `file` step.

Done when: every backup item in the dashboard design shows real data, and a deliberately broken backup repository
turns its card red with the right fix.

---

## M3: Many machines, one dashboard (v0.3.0)

Most homes have two or more machines, and isaac's own setup is three (the Home Assistant VM, the laptop running
speech, the media server). This milestone is that setup, done properly.

### S5: Hosts as first-class data (Jan 18 – Jan 29)

Goal: every component is placed on a host, and routes work across hosts.

- A `hosts` section in the config: platform, architecture, graphics, storage roots, media user.
- Providers carry an address the consumer can reach (hostnames preferred over IPs; a DHCP reservation suggested).
- **Home Assistant OS as an appliance:** never installed into; connected with a URL and token, and HEMB offers to use
  its Whisper and Piper add-ons, or to move speech to a stronger machine.
- Warnings when two hosts are on different networks or VLANs where discovery won't cross.

Done when: isaac's three-machine setup is described in one config, `hemb plan` shows the routes between machines,
and `hemb check` tests them from one place.

Started 2026-11-26 (pulled ahead of S2 at isaac's request, as the first step toward running the media and backup
apps on several machines): the `machines` section gains what each machine is ([machines.md](machines.md)), `hemb
plan` groups apps by machine and marks routes between machines, and warnings cover routes that cross networks, a
library shared between machines with different user numbers, and entries no component uses. Kubernetes stays
connect-and-check only (backlog); multi-host Docker with the agent is how HEMB runs apps on several machines.

### S6: The HEMB agent and shared storage (Feb 1 – Feb 12)

Goal: one dashboard installs and checks apps on several machines without SSH keys.

- `hemb agent` joins over the home network with a pairing code (same model as the web key), and runs apply and
  check for the controller.
- **Where is your media?** wizard step that writes the NFS or SMB mount on the app host before any container starts,
  with the user and group matched across machines.
- App config folders kept on local disk (databases corrupt on network shares), with a check that says so.
- A firewall hint when a port between hosts is blocked.

Done when: from the media server's dashboard, an app is installed on a second machine and its route to Home
Assistant checks green; a media share mounts at boot before the apps start.

Started 2026-11-26: `hemb agent` with pairing (HTTPS, certificate pinned, code proven by HMAC and never sent),
`hemb machine pair`, `hemb add <id> --on <host>`, and apply installing through the agent ([machines.md](machines.md)).
NAS shares (`hemb share`): a systemd mount unit per share, Docker waits for them at boot, apps wait until they are
mounted, on this machine or a paired one. Still to do: remove and Docker-state checks through the agent, the
wizard's "Where is your media?" step.

---

## M4: Finds your speakers and talks back (v0.4.0)

### S7: Discover speakers, TVs and Cast devices (Feb 15 – Feb 26)

Goal: devices show up as players without a port sweep, only on the networks the person listed.

Started early (Nov 20): `hemb devices` and the Devices tab, built on HA's own Discovered list
([devices.md](devices.md)). Left: the home-network test, Music Assistant providers, the wizard.

- mDNS and SSDP discovery (standard library), plus Cast and DLNA identification by asking the device.
- A Devices list on the dashboard and in `hemb scan`.
- Offer the matching Home Assistant and Music Assistant integrations (Cast, DLNA, Sonos and so on) through the
  `ha-integration` verb.

Done when: on the home network, the TVs and speakers appear with their names, and adding one makes it a player in
Music Assistant and Home Assistant.

### S8: Voice assistant extras as components (Mar 1 – Mar 12)

Goal: what's written but not installed on the Awexa test bed becomes something HEMB installs and checks.

- Home memory, find a phone and message a phone (`home-assistant/` packages) installed by HEMB, with the contacts
  file as a "needs you" step.
- Local web search as a component, with a check that the assistant can use it.
- Music by voice: Music Assistant with the Jellyfin library and the Echo as a player.
- The open items in the [Awexa runbook](awexa-setup.md#still-open) closed or moved to the backlog.

Done when: each of "what do you remember about…", "find my phone", "message …", a web question and "play … in the
kitchen" works end to end on the test bed, and the runbook records how.

---

## M5: Move house (v0.5.0)

The migrate design is in [design.md](design.md#planned-migrate).

### S9: Migrate, the plan (Mar 15 – Mar 26)

Started early (2026-11-20): `hemb migrate` moves libraries, users and watch history between media servers, with a
dry run, from `transfer` blocks in the Plex, Jellyfin and Emby manifests ([migrate.md](migrate.md)). Still open
here: the file copy and stored-path parts below.

Goal: a dry run that shows everything a move would touch.

- Every media component's catalog entry records where it keeps library paths, its naming convention, and whether it
  can export or import watch state.
- `hemb migrate plan`: the files to copy or rename, every stored path to rewrite (media server libraries, *arr root
  folders, download client categories, compose mounts, Backrest sources), and the watch-state tool to use.

Done when: a dry run from a test Plex library to Jellyfin lists every change and makes none.

### S10: Migrate, for real (Mar 29 – Apr 9)

Goal: the move itself, safely.

- Copy with size and checksum checks; the source is never deleted before the target has scanned it.
- Renames through Sonarr and Radarr when they're in the home; HEMB renames files itself only when they aren't.
- Paths rewritten through each program's own API.
- Watch state carried across with Watchstate or JellyPlex-Watched.
- `hemb check` run at the end, so nothing still points at the old paths.

Done when: a test library moves from Plex to Jellyfin with watch history intact, and an old-server-to-new-server
move works the same way.

---

## M6: Runs where you already are (v0.6.0)

### S11: Proxmox awareness (Apr 12 – Apr 23)

- Detect running inside an LXC or VM, and guide graphics and bind mounts for each.
- VM and LXC autostart checks through the Proxmox API (extends S3).
- Later in the same track: create an LXC or the Home Assistant OS VM through the API.

Done when: HEMB inside a Proxmox LXC installs Jellyfin with hardware transcoding and reports the host's autostart
settings.

### S12: NAS presets (Apr 26 – May 7)

- Unraid, TrueNAS SCALE and Synology: folder and user presets, and writing Compose the way each platform's own UI
  expects (a custom app, a Container Manager project, a template).
- OpenMediaVault treated as plain Debian with a preset.

Done when: the default preset installs on each platform in a VM, or the gaps are written down where a VM isn't
possible.

---

## Later (backlog, not scheduled)

- Windows and Mac through Docker Desktop, with honest advice to run the media server natively there.
- Native installs: connect-only is covered by S2; native installers only where Docker can't reach the graphics card.
- Kubernetes and k3s: connect and check only.
- Going public: the rename decision (HEMB is kept for now), making the repository public so the one-line installer
  works without a token, and issue templates for catalog requests.
- The Echo's raw microphone array with its own audio front-end (beamforming, echo cancellation).
- Phone calls through a VoIP or SIP service.

## How the work is tracked

- Each milestone is a GitHub milestone named after its release (for example "v0.1.0: One machine, done well").
- Each sprint item is an issue in its milestone, labeled with its area (`engine`, `catalog`, `web`, `voice`, `docs`)
  and its sprint (`sprint-1`, `sprint-2`, ...).
- Issues are created a sprint or two ahead, not all at once, so the plan can change cheaply.
- At the end of each sprint: a line in the log below (what shipped, what slipped and why), then the next sprint's
  issues are confirmed.

## Sprint log

| Sprint | Dates | Result |
|---|---|---|
| Before S1 | to Nov 16 | Web wizard and dashboard (PR #1), release pipeline (PR #2), tests for setup, config, paths and the web page (PR #3). |
