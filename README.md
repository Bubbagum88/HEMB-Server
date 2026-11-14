# HEMB Server

**Home Entertainment, Media and Backup server.** One program, `hemb`, that sets up a home media server on
almost any machine, keeps the important media backed up and *proven restorable*, watches the drives and
apps, and reports it all to Home Assistant, so a smart speaker can say "the backup failed last night"
before you lose anything.

```
curl -fsSL https://github.com/Bubbagum88/HEMB-Server/releases/latest/download/install.sh | sudo bash
```

That downloads the right build for the machine, checks it, and starts a short guided setup.

## What it does

| | |
|---|---|
| **Easy setup** | `hemb setup` asks a few plain questions (what the server is for, where backups go, Home Assistant or not), checks the answers against what the machine can actually run, and writes one config file. |
| **Ready-made server types** | Presets: *Media server* (Jellyfin), *Family hub* (+ recipes, calendars, phone photo backup), *Everything* (+ start page), or *Custom*. Same config works on a 2007 laptop, a mini PC or a Raspberry Pi. |
| **Deployment** | `hemb deploy` installs what's missing (Docker, restic, smartmontools), creates the folders, starts the apps, sets up drive self-tests and the background service. Safe to run again any time; it only changes what differs. |
| **Media backups** | Nightly [restic](https://restic.net) backups of photos, home videos, music and every app's settings to another computer, a USB drive or another Linux box. Encrypted, only changes copied, 7 daily / 4 weekly / 6 monthly kept. **Weekly restore tests** read files back out and compare them with the originals. |
| **Monitoring** | Drive health (SMART: bad sectors, failing drives, temperature), free space, apps up/down, memory, CPU, battery (laptop servers: knows when the power is out). |
| **Smart-home hookup** | Everything appears in Home Assistant on its own via MQTT discovery: about 30 sensors, plus *Back up now*, *Test a restore*, *Test drives* and *Pause backups*. The included HA package adds voice commands, Echo announcements, and a red light-ring pulse on errors. |
| **Status page** | `http://<server>:8780` shows backups, drives and apps at a glance, with the same buttons. `hemb status` shows it in a terminal. |

## Apps

| App | For | Notes |
|---|---|---|
| [Jellyfin](https://jellyfin.org) | movies, TV, music, home videos, photos | voice-playable through Music Assistant |
| [Mealie](https://mealie.io) | recipes, meal plans, shopping list | HA integration: "what's for dinner" |
| [Radicale](https://radicale.org) | shared calendars and contacts | phones sync natively; HA CalDAV |
| [Syncthing](https://syncthing.net) | phone photo/video backup into the library | |
| [Glances](https://nicolargo.github.io/glances/) | detailed system stats | HA Glances integration |
| [Homepage](https://gethomepage.dev) | one start page for everything | |

Photos with face recognition (Immich) need 6 GB+ RAM and a 2012-or-newer CPU; HEMB will offer it on
machines that can run it.

## Repository

| Folder | What |
|---|---|
| [`manager/`](manager) | `hemb` itself (Go, no outside dependencies): setup, deploy, backups, monitoring, MQTT |
| [`home-assistant/`](home-assistant) | HA packages: HEMB voice commands and alerts, the Awexa command pack, Echo light-ring designs |
| [`voice/`](voice) | The rooted Echo's local speech bridge (speech-to-text and voices for Home Assistant) |
| [`docs/`](docs) | Guides: [getting started](docs/getting-started.md), [preparing videos for old hardware](docs/video-prep.md) |

## Builds

Every push is tested (including a real backup and restore); every version tag publishes builds for:

| File | Runs on |
|---|---|
| `hemb-linux-amd64` | any 64-bit PC, including Core 2 era machines (tested on an emulated Core 2 Duo) |
| `hemb-linux-amd64-v3` | modern PCs (2015+), slightly faster |
| `hemb-linux-arm64` | Raspberry Pi 3/4/5 with a 64-bit OS, other ARM boards |
| `hemb-linux-armv7` | Raspberry Pi 2/3 with a 32-bit OS |

Deploying needs a Debian-family system: Debian, Ubuntu, OpenMediaVault, Raspberry Pi OS.

## Security

Passwords and keys never go in this repository. They live only on the server under `/etc/hemb/`
(backup password, MQTT password, share credentials), readable by root only. **Copy the backup password
(`/etc/hemb/restic-password`) to a password manager**: without it, the backups can't be restored.
The status page is meant for the home network; reach it from outside through a VPN such as Tailscale,
never by opening a router port.
