# HEMB Server

**Home Entertainment, Media and Backup** (working name; a rename is planned). **Status: proof of concept.** HEMB doesn't replace any of your home software. It sets it up,
**connects it together**, keeps checking that the connections work, and when one breaks, it tells you
*which link* and opens *that program's own settings page*.

Speech-to-text, voices, wake words, Home Assistant, a rooted Echo, Jellyfin, Music Assistant, recipes,
calendars, backups: each is good on its own. Getting them to work *together* is the hard part, and that's
the whole job of HEMB.

```
hemb setup         start here: asks what the situation is (fresh install, existing setup, reinstall of a
                   mesh, something else), what the network looks like and which networks to look on,
                   and what devices are in the home. It never scans a network it wasn't told about.
hemb scan          find what's already running on the networks you listed
hemb add <id>      add a program and answer its install options (folders, graphics, VPN, accounts), or
                   connect to one that's already running:  hemb add jellyfin https://nas.lan:8920/jellyfin
hemb login <id>    save a program's API key (Sonarr, Jellyfin, Immich...) so HEMB can use its API; checked
                   by hemb check
hemb options <id>  see or change them later:  hemb options plex gpu=intel-amd
hemb stacks        Docker Compose projects already on this machine and the programs HEMB knows in them;
                   --adopt connects HEMB to them, one yes at a time, without changing them
hemb voice adopt   take over a voice assistant Home Assistant already runs: keeps your pipeline and its agent,
                   connects the speech programs where they run, changes nothing in HA (docs/voice-adopt.md)
hemb devices       speakers, TVs and Cast devices Home Assistant found, added as players with one command;
                   --listen also asks the networks you listed by mDNS and SSDP (docs/devices.md)
hemb plan          the routes between them (who talks to whom, in which protocol)
hemb howto <words> where to change things in your apps, for this home:  hemb howto change the voice
hemb history [words]   what was changed, by whom and how it went  [--job ID] [--csv] [--json]
sudo hemb apply    install what's marked for this machine, wire every route; each app's folders are made
                   first, owned by the media user
sudo hemb service install  run the web page at boot after Docker, and again if it stops (remove, status)
sudo hemb update   build HEMB's newest code (or --file a build from your PC), put it in place, restart the page;
                   apps and settings untouched (--rollback goes back; also the dashboard's Update HEMB button)
sudo hemb remove <id>  take an app out: undoes the links HEMB made, stops and removes its containers, and
                   keeps its data, secrets and compose folder (hemb add <id> brings it back as it was)
sudo hemb move <id> --to <host>  move an app HEMB installed to another paired machine (or local): it goes
                   down where it runs, its data is copied machine to machine (checked), then apply installs it there
sudo hemb resume   finish an apply, removal or hemb proxmox apply that a power cut, a crash or Ctrl-C cut
                   off (the dashboard offers the same); --dismiss leaves it as it is
sudo hemb migrate plex jellyfin  move libraries, users and watch history from one program to another; the
                   media files aren't touched, and --dry-run shows the move first (docs/migrate.md)
hemb check         test this machine (Docker and Compose v2, free space, graphics, downloads that hardlink
                   into the library, and Safety: secret files private, no auto-updater, not directly on
                   the internet), every program and every route; names the broken link and where to fix it.
                   For apps installed here it also reads Docker's own record: crash loops and restart counts,
                   memory kills, exit codes, failing health checks, and containers stopped that should run.
                   "After a power cut": whether Docker, HEMB, the speech bridge and VMs start at boot, every
                   container restarts, shares are mounted before the apps, and there's a battery or UPS; and
                   which other machines answer nothing (docs/power-cut-recovery.md)
hemb machine       what this machine is: CPU, Docker (rootful or rootless), graphics and the render
                   group's number, free space where your folders go, and the voice engines that fit it
hemb machine list  every machine apps run on, what HEMB knows about it and its apps; hemb machine set <host>
                   key=value tells HEMB what another machine is (docs/machines.md)
sudo hemb agent    on another Linux machine: lets this HEMB install there after hemb machine pair <host> <code>;
                   then hemb add <id> --on <host> and hemb apply; hemb machine update sends it this HEMB's build
                   after an update, so both run the same version (docs/machines.md)
hemb share add     mount a NAS folder for the apps (NFS or SMB, read-only if you like); apply writes a systemd
                   mount unit and has Docker wait for it at boot (docs/machines.md); --proxmox: Proxmox mounts it
                   on every node and passes it into HEMB's guests (docs/proxmox.md, "Shares")
hemb proxmox       a Proxmox VE host or cluster: connect with an API token, then facts reads each node (CPU,
                   RAM, storage, bridges, quorum) and says what fits where; plan proposes guests for your apps (which node,
                   LXC or VM, size, address, and why), set changes them, and apply makes them with HEMB's agent inside and
                   moves their apps there (docs/proxmox.md); the setup wizard does the same in its Where and
                   Guests steps; backup has Proxmox back the guests up every night, usb hands a
                   Zigbee or Z-Wave stick on a node to Home Assistant's guest (docs/proxmox.md)
hemb serve         the web page: setup wizard, then the dashboard  (http://<server>:8780)
hemb link          the sign-in link for the web page
```

## Installing

On a Linux server (any 64-bit PC back to the Core 2 era, or a Raspberry Pi), once a release is published:

```bash
curl -fsSL https://github.com/Bubbagum88/HEMB-Server/releases/latest/download/install.sh | sudo bash
```

It picks the build for the CPU, checks it against the release's `SHA256SUMS`, installs `/usr/local/bin/hemb` and
starts `hemb setup`. Running it again updates HEMB and keeps the settings. Windows and Mac: download `hemb-windows-amd64.exe` or `hemb-macos-arm64` from the Releases page.

Installing by hand, step by step with every command (a Debian or Ubuntu box, a Raspberry Pi, a VM, a Proxmox VE
container, building from source before a release exists, starting at boot, updating):
[docs/install-by-hand.md](docs/install-by-hand.md).

## The web page

`hemb serve` opens on a **setup wizard** the first time (what the machine is, a starting point, apps with their
memory cost, folders, backups, Home Assistant, passwords, review), then installs what you chose with the same steps
as `sudo hemb apply` and shows each one as it runs. Nothing changes on the machine until you press Install, and
the answers are kept as you go (never passwords), so a reload or a closed tab picks up on the same step. Install
waits until setup can work: a backup place, the passwords the apps need ("Make one" fills one in), and Docker
running (a stopped Docker has a Start Docker button on Review). "Where is your media?" takes a folder here (Look
inside says which of the folders the apps look for are there) or a shared folder on a NAS or a router's USB drive,
which HEMB mounts itself, like the backup folder on another computer: no /etc/fstab line to write. After
that the page is the **dashboard**: backups, apps, storage, the machine, steps that need you, the connections between
apps, and an Install button for anything else in the catalog. "Change setup" opens a summary of your answers:
edit just the one you want (or open a step directly, like `/setup#backups`), then **Apply changes**; every other step
checks that it is already in place and moves on, so nothing is set up from the start again.
The **Help** tab answers "how do I…" questions (change the assistant's voice, swap the speech engines, add a media
library) for the apps actually in your home, with links to the right settings page and a "Change it here" button for
settings HEMB controls; `hemb howto <words>` gives the same answers in a terminal ([docs/help.md](docs/help.md)).

The page can change the machine, so it is locked down:

- It answers only this machine and the home network (private addresses, and a VPN like Tailscale that this machine
  is on itself); `--allow-remote` lifts that.
  `--listen 127.0.0.1:8780` keeps it to this machine.
- Every page and API call needs the **access key**, made the first time and kept in `web-key` beside the config.
  `hemb serve` prints a sign-in link at startup and `hemb link` prints it again; the link sets a cookie and the key
  leaves the address bar. Delete `web-key` and restart to sign everyone out.
- Or sign in with a **HEMB login**: a user name and password you set under the page's **Logins** tab (after signing
  in once with the key) or with `hemb password` on the server. Then any device on the home network opens the plain
  address and signs in; "Remember this device" keeps it signed in for a year. HEMB keeps only a PBKDF2 hash
  (`web-login`) and hashed session tokens (`web-sessions`), both mode 0600. Five wrong passwords lock that address out
  for a minute; changing the password signs every device out. The login is optional, and the key always still works
  (`hemb password` resets a forgotten password, `--off` turns the login off).
- The **Logins** tab also lists the apps' own logins (the ones HEMB made when it installed them): check that each
  still signs in, show a password, change one app's login or set one login for many, and HEMB changes the apps
  and every link that uses the login. A lost password or a locked account is reset there too (Jellyfin,
  Audiobookshelf), and each app's own way back in is in [docs/login-recovery.md](docs/login-recovery.md).
  `hemb logins` does the same in a terminal. See [docs/logins.md](docs/logins.md).
- **The dashboard says how old its statuses are** ("Checked 2 minutes ago"). When HEMB doesn't answer, or a check fails or
  is overdue, they turn gray with the reason on top. A change from another tab or a terminal shows within seconds, and
  saving the setup from a page that is out of date asks first instead of undoing the newer change.
- **History**: every change, who made it, what it was before and after, and how it went; searchable, and saved as a
  spreadsheet or JSON ([docs/history.md](docs/history.md)). `hemb history` shows the same in a terminal.
- Writes must come from the page itself (same origin, JSON only), so another website can't trigger them.
- `/api/mesh` stays open to the home network without the key: another HEMB asks it during a reinstall, and it holds
  no secrets.

Installing from the page needs `hemb serve` to run as root on Linux (as the service does). Otherwise the wizard saves
your answers and tells you to run `sudo hemb apply`.

## Setup asks, it doesn't assume

`hemb setup` starts with questions, and saves the answers in the config:

1. **The situation:** a fresh install, an existing setup, a reinstall of a HEMB setup (a "mesh") that existed before,
   or something else (in your words).
2. **The network:** one network or several (guest, smart-device, VLANs), and **which networks HEMB may look on**.
   The networks the machine is connected to are shown as suggestions only; nothing is scanned unless you pick it.
3. **The devices in the home:** Home Assistant, NAS, home server, smart speakers, TVs, consoles, phones, PCs, smart
   home gear, or anything else.

Then, for an existing setup or a reinstall, it scans only the networks you listed, recognizes what's running by
asking each program who it is (not by port number), and shows what it found, what moved, what's missing and what
needs reinstalling. For a reinstall it can take the old setup from the copy HEMB keeps with your apps' data, from a backup, or from another HEMB still running.

## Install options and secrets

Each program HEMB installs comes with its own questions: folders, graphics hardware for video conversion, a VPN for
the download client, logins. Answer them in `hemb setup` or `hemb add <id>`, change them with
`hemb options <id> name=value`.

- **Secrets never touch the repo, the config or the compose files.** Claim tokens, VPN keys and login passwords are
  kept in a `secrets/` folder beside the config (owner-only), and handed to Docker Compose in a `.env` file (mode 0600).
  Database passwords and signing keys are generated once and never changed.
- A program that needs a password you choose waits as a **"needs you"** step until it's set; it never starts with an
  empty or default password.
- Download clients and the *arr apps share one folder layout (`/data/media`, `/data/downloads`), so finished
  downloads move into the library instantly. HEMB warns when two programs on one machine want the same port.
- Every install, with every option, is validated by `docker compose config` in the tests.

## How it works

1. **Components are data, not code.** Each program HEMB knows is a folder in [`catalog/components/`](catalog/components):
   a `component.json` saying what it is, what it **provides** (e.g. speech-to-text over Wyoming on port 10300),
   what it **needs** (e.g. Home Assistant needs speech-to-text), how to install it, how to check it, and where its
   settings page is. Adding software to HEMB = adding a folder.
2. **Routes are found, not hand-written.** HEMB matches every *need* to a *provider* that speaks the same protocol.
   Describe each program once; every combination falls out of the matching. Swap Piper for the Echo bridge and the
   routes rewire themselves. A connection many pairs share (an *arr app's download client) is one **connection
   template** in [`catalog/connections/`](catalog/connections), not one set of steps per pair.
3. **Eleven verbs do all the work:** `install` (compose up), `template` (write a config file), `run`, `http`,
   `ha-integration` (add an integration through Home Assistant's own setup flow), `ha-expose` (share an
   integration's players or lists with Home Assistant's voice assistant), `ha-address` (keep Home Assistant's
   own address right, so voice satellites can fetch their spoken replies), `api-ensure` (make sure a named
   setting exists in a program, through its own API), `wait-for`, `test`, and `manual`. Each looks before it acts,
   so apply only changes what differs.
4. **"Needs you" instead of guessing.** When a step can't be automated (a login, a personal choice, a device button),
   HEMB shows plain instructions, a button that opens the right settings page, and a **Check again** button.
5. **Testing connections is the main feature.** Every route has a chain of checks, for example *the speech bridge answers
   Wyoming* → *Home Assistant has it set up*. When one fails, later links aren't tested, and the page points at the
   broken side.

Standards and Home Assistant do the heavy lifting: Wyoming (speech), MQTT, HTTP, CalDAV, and HA's thousands of
integrations. Beyond Home Assistant's setup flow, HEMB uses a program's own API only to write a setting a person
would otherwise type in (one generic verb, no per-program code), and never sits between programs. More in
[docs/design.md](docs/design.md) and [docs/APP_STANDARD.md](docs/APP_STANDARD.md).

## What's in the catalog

| Area | Components |
|---|---|
| Hub | Home Assistant, Mosquitto (MQTT) |
| Devices | Rooted Echo Dot |
| Voice | Echo speech bridge (Parakeet + Piper/Kokoro), Piper, Whisper, openWakeWord |
| Media | Jellyfin, Emby, Plex, Kodi, Music Assistant, ReadyMedia (MiniDLNA), Gerbera, Owncast |
| Music | Navidrome, gonic, Lyrion (Squeezebox), Mopidy, MPD, Snapcast, OwnTone |
| Photos | Immich, PhotoPrism |
| Books | Audiobookshelf, Kavita, Komga, Calibre-Web |
| Live TV | Tvheadend, ErsatzTV, Tunarr |
| Automation | Sonarr, Radarr, Lidarr, Readarr, Prowlarr, Bazarr, Jellyseerr/Seerr, Ombi, Tautulli, Jellystat, Tdarr, Unmanic |
| Downloads | qBittorrent, Transmission, Deluge, SABnzbd, NZBGet |
| Home | Mealie, Tandoor, Grocy, Radicale (calendars), Syncthing |
| Files | Nextcloud |
| Backup | Backrest (restic), Duplicati |
| System | Glances, Diun (update notices only) |

Every one can be **found** on the network by `hemb scan` and checked by `hemb check`, except Diun, which has no
network port (Docker's health check covers it). **46 can be installed** with
their options, most popular first: Jellyfin, Plex, Immich, Sonarr, Radarr, Prowlarr, qBittorrent (optionally behind a
WireGuard VPN), Seerr, Navidrome, Audiobookshelf, Bazarr, Lidarr, SABnzbd, Tautulli, Kavita, Calibre-Web, Tdarr; then
Emby, Nextcloud, PhotoPrism, Transmission, Deluge, NZBGet, Komga, Lyrion, Jellystat, Tandoor, ErsatzTV, Tvheadend,
Unmanic, Ombi, gonic, Owncast, Duplicati, Grocy, Gerbera; plus the voice pieces, Music Assistant, Mealie, Radicale,
Syncthing, Backrest, Glances and Diun. Connect-only (HEMB finds and checks them but doesn't install them): Home Assistant,
Mosquitto (a Home Assistant add-on), the Echo and its bridge, Kodi (a player app), Snapcast, Mopidy, MPD, OwnTone and
MiniDLNA (no official container image), Tunarr, and Readarr (retired in 2025).

How each one speaks
(ports, APIs, logins): [docs/protocols.md](docs/protocols.md).

Adding one: [docs/APP_STANDARD.md](docs/APP_STANDARD.md) (the standard every app follows: tiers, connection
templates, reconcile, and HEMB never sitting between programs), then [docs/writing-components.md](docs/writing-components.md).

How fully HEMB handles each one (setup, settings, API, removal, connections), with each app's gaps: [docs/APP_SUPPORT.md](docs/APP_SUPPORT.md). Memory, processor, disk, graphics, ports and folders per app: [docs/APP_RESOURCES.md](docs/APP_RESOURCES.md).

## Repository

| Folder | What |
|---|---|
| [`cmd/hemb`](cmd/hemb), [`internal/`](internal) | the engine (Go: the standard library plus three small modules, see AGENTS.md): setup, scan, plan, verbs, probes, Home Assistant client, web page |
| [`catalog/components/`](catalog/components) | one folder per program: the part of the project that grows |
| [`voice/`](voice) | the Echo speech bridge, a component HEMB connects (its own installer and build) |
| [`home-assistant/`](home-assistant) | the Awexa command pack and Echo light-ring designs |
| [`docs/`](docs) | [design](docs/design.md), [protocols and APIs](docs/protocols.md), [app standard](docs/APP_STANDARD.md), [writing components](docs/writing-components.md), [help topics](docs/help.md), [preparing videos for old hardware](docs/video-prep.md), [roadmap](docs/ROADMAP.md), [app support tracker](docs/APP_SUPPORT.md), [what each app needs from the machine](docs/APP_RESOURCES.md), [server practices and security baseline](docs/practices.md), [voice assistant setup plan](docs/voice-setup.md), [Home Assistant media, voice and recipe integrations](docs/ha-integrations.md), [research notes](docs/research/README.md) |

Every push builds and tests HEMB for old x86 (Core 2 era), modern x86, Raspberry Pi 64-bit and 32-bit, Windows and
Apple Silicon Macs. Linux machines install and run programs; Windows and Mac builds do setup, scan, check and the web
page. Releases are made from GitHub's Releases page ([docs/releasing.md](docs/releasing.md)).

## Status and what's next

Proof of concept. Working and tested: setup questions, network scan and identification, the route engine, checks,
install options and secrets, 45 installs validated against Docker Compose, the web setup wizard and dashboard. Not yet tested on the real
home setup.

Next:
- **Real-world test** on the home network (Home Assistant VM, Echo speech bridge, the Echo) and a fresh install on
  the rebuilt media server.
- **Web wizard, part two:** finding what already runs on the network (the scan questions `hemb setup` asks).
- **Backups to a shared folder or over SSH without a manual step:** Backrest is set up automatically for a USB drive
  or a shared folder once it is mounted; HEMB could also mount the share (with its login kept as a secret) and make
  the SSH key for an SFTP backup.
- **Recovery after a power cut:** check that every piece comes back by itself: services enabled at boot, VMs set to
  autostart, and a warning for a server with no battery or UPS.
- **Discovery beyond port scans** (mDNS, SSDP) so speakers, TVs and Cast devices show up as players.
- **Migrate, part two:** `hemb migrate` already moves libraries, users and watch history between media servers
  ([docs/migrate.md](docs/migrate.md)); still to come: copying media to a new machine with checksums, renaming to
  the target's conventions through Sonarr and Radarr, and rewriting stored paths in the *arr apps and Backrest.

## Security

Passwords, tokens and keys never go in this repository. On a machine they live beside HEMB's config: `/etc/hemb/` on a
Linux server (root-only), `%APPDATA%\hemb\` on Windows, `~/.config/hemb/` otherwise; the Home Assistant token in
`ha-token`, everything else in `secrets/`. The web page is for the home network only; reach it from outside through a
VPN such as Tailscale, never by opening a router port.

Found a security problem? Please report it privately: see [SECURITY.md](SECURITY.md).

## Contributing

HEMB is a proof of concept with one maintainer. Issues (bugs, programs you'd like added, setups that didn't work)
are welcome; see [CONTRIBUTING.md](CONTRIBUTING.md) before opening a pull request.

## License

HEMB is free software under the [GNU General Public License v3.0](LICENSE): you may use, change and share it, and
changed versions you distribute must be shared under the same license, with their source.
