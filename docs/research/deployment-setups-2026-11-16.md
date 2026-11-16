# How people actually run home servers, and what HEMB needs for each

Research for HEMB's installer and setup wizard. Written 2026-11-16. Research only, with no code changes.

## TL;DR

- **Docker Compose is the near-universal unit of deployment.** 96% of self-hosters run containers, and 92% of those use Docker ([selfh.st 2025](https://selfh.st/survey/2025-results/), n=4,081). HEMB's Compose-first choice is right.
- **But "one Linux box running Docker" is not the typical *host*.** Proxmox is used by 45% of self-hosters, HAOS by 29%, TrueNAS by 19%, Unraid and Synology by about 10% each. Most people run 2–3 devices. So HEMB's real job is putting Compose stacks *inside* those platforms and connecting apps *across* machines.
- **Home Assistant is usually its own box or VM (HAOS)**, not a container next to Jellyfin. Since HA dropped Supervised and Core (support ended with 2025.12), the choice is really just HAOS or HA Container. HEMB should treat HA as something it *connects to* far more often than something it installs.
- **Kubernetes is a niche** (about 10%) and bare metal is rarer still (4%). Both should come last.
- **Recommended order:** (1) a single Linux Docker host done really well, (2) multiple hosts with HA on HAOS, (3) Proxmox (LXC/VM), (4) NAS platforms (Unraid, TrueNAS, Synology), (5) Windows/Mac via Docker Desktop with clear limits, (6) native installs, (7) k3s. Details are at the end.

## The data

Two 2025 community surveys. Both skew toward technical hobbyists (81% of selfh.st respondents work in tech), so they *overstate* advanced setups compared with a typical family.

| Question | selfh.st 2025 (n=4,081) | Deployn 2025 (n≈850–890) |
|---|---|---|
| Run containers at all | 96% | 98.3% |
| Containers vs bare metal | Containers 69%, depends 26%, bare metal 4% | — |
| Docker / Compose | Docker 92% of container users | Compose 87.6%, Docker 73.6% |
| LXC | 32% | 30.1% (and LXC 60% under "virtualization") |
| Podman | 11% | 7.3% |
| Orchestration / Kubernetes | 23% use some orchestration | Kubernetes 9.6%, Swarm 3.2% |
| Docker GUI | 51% use one: Portainer 66%, Dockge 21%, Komodo 15% | Portainer 40.8%, none 31.7%, Dockge 14.9% |
| Proxmox | 45% | 42.2% (primary host OS: 30.1%) |
| Home Assistant OS | 29% | — |
| Raspberry Pi OS | 24% | Pi is 94% of single-board computers |
| TrueNAS | 19% | TrueNAS SCALE 11.6% |
| Unraid | 10% | 8.8% |
| Synology DSM | 10% | Synology is 33% of NAS owners |
| Windows (desktop / server) | 9% / 6% | 1.0% / 2.8% |
| macOS | 5% | 3.1% (Mac mini as hardware 4.3%) |
| Has a NAS | 68% | — |
| Number of devices | — | 1: 20%, 2–3: 43%, 4–5: 22%, 6+: 15% |
| Home automation | 63% run it | — |
| Media server | Jellyfin 61%, Plex 30%, Emby 4% | Jellyfin 53.5%, Plex 24.5% |
| Remote access | VPN 71%, reverse proxy 67%, port forward 18%, LAN only 12% | Tailscale 33.6%, Cloudflare Tunnel 22.3% |
| Reverse proxy | NPM 31%, Traefik 28%, Caddy 22%, CF Tunnels 21% | NPM 36%, Traefik 29%, Caddy 23% |
| Updates | Manual 45%, mixed 40%, automatic 15% | Watchtower 21.9% |
| Databases | 84% one DB container per app | — |

Operating-system answers are multi-select, which is itself the finding: people run several platforms at once (for example Proxmox hosting HAOS plus a Debian VM).

**Home Assistant specifically** ([HA deprecation notice, May 2025](https://community.home-assistant.io/t/deprecating-core-and-supervised-installation-methods-and-32-bit-systems/893617)): Core was 2.5% of installs and Supervised 3.3%. Both lost support after 2025.12, along with 32-bit ARM and i386. HA's analytics show about 731k active installs ([analytics.home-assistant.io](https://analytics.home-assistant.io/)), and HAOS is by far the largest share (on Pi, Green/Yellow boxes, or a VM). The live breakdown is JS-only, so I couldn't quote it exactly.

Sources: [selfh.st 2025 results](https://selfh.st/survey/2025-results/) (raw JSON on [GitHub](https://github.com/selfhst/cdn/blob/main/assets/surveys/annual/2025-results.json)), [Deployn 2025 survey](https://selfhosted-survey-2025.deployn.de/), [Linuxiac summary](https://linuxiac.com/self-hosters-confirm-it-again-linux-dominates-the-homelab-os-space/). Other sources are cited inline below.

---

## The configurations

Each section covers how common the setup is, why people choose it, what HEMB would need, and the pitfalls.

### 1. Everything in Docker on one Linux machine

**How common:** This is the starting point for most people and the shape every guide assumes. Debian and Ubuntu are each about 37–38% in the Deployn survey, and about 20% of people have only one device. It is also what lives *inside* most Proxmox VMs and LXCs, so getting this right covers far more than 20%.

**Why people choose it:** It's the simplest setup with one place to back up, and a used mini PC with an Intel iGPU handles Jellyfin transcoding well.

**What HEMB needs:**
- Detect: Docker Engine and the Compose plugin (v2 `docker compose`, not v1 `docker-compose`), rootless versus rootful, whether the user is in the `docker` group, distro and architecture (amd64 vs arm64), free disk space per mount, and `/dev/dri/renderD128` or an NVIDIA GPU (`nvidia-smi`, nvidia-container-toolkit).
- Adopt existing stacks: 51% use Portainer, Dockge or Komodo. Those tools keep Compose files in known places (`/opt/stacks` for Dockge, Portainer's data volume). HEMB should find containers already running (`docker ps` with labels `com.docker.compose.project` and `.working_dir`) and *ask* before touching them. That fits the "ask, don't scan" rule.
- One consistent data layout (see the storage pitfalls).

**Pitfalls:**
- **Permissions:** linuxserver.io images use `PUID`/`PGID`, official images use `user:`, and some run as root. A mix means files the *arr apps can't move. HEMB should pick one media user and group and apply it to every manifest.
- **Hardlinks and atomic moves:** downloads and the library must sit on *one* filesystem behind *one* container mount (for example `/data/torrents` and `/data/media` under a single `/data`). Otherwise every import becomes a full copy and uses twice the disk. This is the most common *arr mistake ([TRaSH Guides](https://trash-guides.info/File-and-Folder-Structure/Hardlinks-and-Instant-Moves/), [Servarr Docker guide](https://wiki.servarr.com/docker-guide)).
- **Hardware transcoding:** pass `/dev/dri` *and* add the host's `render` group GID with `group_add`. The GID differs between distros, so read it from `getent group render`; don't hard-code it. NVIDIA needs the toolkit plus `runtime: nvidia` or `deploy.resources.devices`.
- **Discovery traffic:** DLNA, Chromecast, HomeKit, Wyoming zeroconf and HA's own discovery need `network_mode: host` or macvlan. Bridge networks drop multicast.
- **Updates:** 45% update by hand, and Watchtower is popular but breaks things silently. HEMB's `check` should report "update available" rather than auto-update by default.

### 2. Several computers (NAS + mini PC, Pi for HA, and so on)

**How common:** This is the majority. 80% use 2 or more devices, and 43% use 2–3 (Deployn). 68% have a NAS (selfh.st). The classic patterns are:
- A NAS holds the media and a mini PC runs the apps, mounting the media over NFS or SMB.
- A Pi or HA Green runs HAOS, and a main box runs media.
- A Pi runs DNS (Pi-hole or AdGuard), and the main box runs everything else.

**Why people choose it:** A NAS is good at disks and bad at CPU or GPU. HA should stay up when the media box reboots. Hardware gets added a bit at a time.

**What HEMB needs:**
- **A host inventory concept.** Each catalog component gets placed on a host, and needs↔provides matching works across hosts. The "provides" side needs an address the *consumer* can reach. `localhost` and container names don't work across machines.
- Agent or SSH: run HEMB on each box with one acting as controller, or drive the others over SSH. A small `hemb agent` that joins over the LAN (paired with a code, consistent with the web key) is friendlier than asking families for SSH keys.
- Detect and offer mounts: ask "where is your media?", then write an `/etc/fstab` or systemd automount entry for NFS or SMB on the app host *before* starting containers. Containers should start only after the mount is up (`x-systemd.automount`, or a `depends_on` health check).
- Stable addresses: recommend DHCP reservations, or use mDNS names (`nas.local`). Store hostnames rather than IPs where possible.

**Pitfalls:**
- **The mount isn't there at boot,** so Jellyfin or Sonarr starts against an empty folder. Sonarr may then mark everything missing, and Jellyfin may wipe its library metadata. This ties directly into HEMB's power-cut recovery item: after an outage the NAS often comes up *after* the mini PC.
- **SQLite on network storage:** app *config* folders (Plex, Jellyfin, *arr, HA) must stay on local disk. Only *media* goes on NFS or SMB, or the databases get corrupted and locked.
- **UID mismatches over NFS:** the media user's UID must match on the NAS and the app host, or use NFS squash options. SMB needs `uid=`, `gid=` and `file_mode` mount options.
- **Hardlinks don't work across a network mount boundary** unless downloads and media sit in the same NFS export, mounted once.
- **Different subnets or VLANs** (IoT VLANs are common) break mDNS discovery between HA and media devices. Ask, then connect by IP.
- **Firewalls:** Synology and TrueNAS firewalls, or `ufw` on Ubuntu, can block NFS or app ports between hosts.

### 3. Home Assistant OS as an appliance (Pi, HA Green/Yellow, or a VM)

**How common:** 29% of all self-hosters run HAOS (selfh.st), and 63% run home automation at all. HAOS is the main HA install, especially now that Supervised and Core are unsupported.

**Why people choose it:** Add-ons and one-click backups, and it's what HA's docs push. Hardware like HA Green and Yellow ships with it.

**What HEMB needs:**
- **Don't install into it.** HAOS is locked down: no Docker CLI, no arbitrary containers. Treat it as an external provider.
- Connect: ask for the URL and a long-lived access token (or do the OAuth flow), then configure integrations (Jellyfin, Plex, Wyoming, Music Assistant) through the HA REST and WebSocket APIs. That fits the "ask programs, not ports" rule.
- Wyoming: HAOS users often run Whisper and Piper as add-ons (now called apps) *inside* HAOS. HEMB should detect that and offer, rather than duplicate, the containers on a stronger box. On a Pi, local STT is slow, so offloading Whisper to the media box or laptop GPU is a real benefit. That's exactly the Awexa setup.
- Optional: install HAOS as a VM on Proxmox (see section 4) using the official qcow2 image.

**Pitfalls:**
- USB Zigbee and Z-Wave sticks must be passed through to the VM by ID, not by bus port.
- If HA moves IP, every integration breaks, so recommend a DHCP reservation.
- Backups live in HAOS, so HEMB's backup plan should pull the HA backup over the API rather than copying files.
- HA Container (Docker) users get no add-ons, so HEMB *can* install Whisper, Piper, Mosquitto and Z2M as sibling containers for them.

### 4. Hypervisor: Proxmox VE with VMs and LXCs

**How common:** 42–45% use Proxmox, and it's the most common *primary host OS* in Deployn (30%). LXC and KVM are each about 60% under "virtualization". Common layouts:
- HAOS in a VM, a Debian VM or LXC running Docker for media, and TrueNAS or OMV in a VM with HBA passthrough.
- One LXC per app, often installed with the [community-scripts (ex-tteck) Proxmox helper scripts](https://community-scripts.github.io/ProxmoxVE/), which install apps *natively* in LXCs and not in Docker.

**Why people choose it:** Snapshots before upgrades, isolation, HAOS beside everything else on one box, and learning value.

**What HEMB needs:**
- Detect: am I running *inside* an LXC (`systemd-detect-virt` returns `lxc`) or a VM (`kvm`), or on the Proxmox host (`pveversion`)? Each changes what's possible.
- Inside a Docker-capable VM or LXC, it's just configuration 1. That's the most common case, so most users come free once #1 works.
- Optional Proxmox mode: use the Proxmox API (token) to create an LXC or VM for HEMB's stack, create the HAOS VM, and set up GPU and bind mounts. This is a big usability win and probably the biggest one after #1 and #2.
- Recognize helper-script LXCs (one app per LXC, native systemd services) as "existing installs" to connect to, not reinstall.

**Pitfalls:**
- **Docker inside unprivileged LXC** needs `nesting=1` (and `keyctl=1` on some versions). It works but isn't officially recommended by Proxmox, which prefers Docker in a VM. Some storage drivers and AppArmor combinations break after upgrades.
- **iGPU into unprivileged LXC:** you need `dev0: /dev/dri/renderD128,gid=<render>` (newer PVE) or the old cgroup2 allow plus idmap lines, and the render GID inside the LXC differs from the host ([Proxmox forum guide](https://forum.proxmox.com/threads/guide-jellyfin-remote-network-shares-hw-transcoding-with-intels-qsv-unprivileged-lxc.142639/)). Into a *VM* it means full PCI passthrough (IOMMU, and the host loses the GPU), or SR-IOV on newer Intel.
- **Storage from the host into an unprivileged LXC:** bind mounts (`mp0:`) with UID shifting (container UID 1000 appears as host 101000), so files look owned by `nobody`. Mounting NFS *inside* an unprivileged LXC isn't allowed. Mount on the host and bind it in.
- A TrueNAS VM with passthrough plus apps that mount its share at boot is a startup-order problem (the boot order and delay settings).

### 5. NAS operating systems with built-in apps: Unraid, TrueNAS SCALE, Synology DSM (and OMV)

**How common:** TrueNAS 12–19%, Unraid 9–10%, Synology DSM 10% (Synology is a third of NAS owners), OpenMediaVault 5%. Many of these users run apps *on the NAS* and nowhere else.

**Why people choose it:** One box that "just works" for disks, with an app store GUI.

**How each platform runs apps (what HEMB has to fit into):**
- **Unraid:** Docker containers from XML templates via Community Applications. The Compose Manager plugin exists but is secondary. Shares live under `/mnt/user/...`. The convention is `nobody:users` (99:100) and appdata in `/mnt/user/appdata` ([TRaSH Unraid layout](https://trash-guides.info/File-and-Folder-Structure/How-to-set-up/Unraid/)).
- **TrueNAS SCALE:** dropped k3s for Docker in 24.10 "Electric Eel". Apps come from its catalog, and "Custom App" accepts Compose YAML. Datasets live under `/mnt/<pool>/...`. The default app user is `apps` (568:568). The host OS is read-only (no apt).
- **Synology DSM 7.2+:** Container Manager supports Compose "Projects". Volumes live under `/volume1/...`. DSM accounts have odd UIDs (1026+), and ACLs complicate permissions. x86 models with Intel CPUs have `/dev/dri`. ARM models and AMD Ryzen models (for example DS923+) have no iGPU for transcoding.
- **OMV:** Debian underneath, with its own Compose plugin. Close to configuration 1.

**What HEMB needs:**
- Detect the platform from `/etc/unraid-version`, `/etc/version` with `midclt` (TrueNAS), or `/etc.defaults/VERSION` (Synology).
- Prefer generating Compose that the platform's own UI can see and manage (TrueNAS Custom App, a Synology Project, an Unraid Compose Manager stack). Otherwise users find "mystery containers" the NAS UI can't update. At minimum, HEMB should write stacks where those UIs look.
- Path presets per platform, and PUID/PGID presets (99:100, 568:568, Synology user).
- Often the better design is to run HEMB on another box and treat the NAS as storage plus existing apps, so ask.

**Pitfalls:**
- TrueNAS and Synology updates can reset or replace things under the OS. HEMB must not edit the host OS (no apt, no systemd units, no fstab on TrueNAS). Everything goes in containers on data pools.
- Unraid's `/mnt/user` FUSE layer versus `/mnt/cache`: hardlinks only work inside one share on the same pool.
- Low-power NAS CPUs (Celeron J and ARM) can't software-transcode 4K, so check for an iGPU before suggesting Jellyfin or Plex there.
- Port conflicts: DSM uses 5000/5001 and 80/443, and TrueNAS's UI owns 80/443.

### 6. Windows and Mac hosts

**How common:** Windows desktop 9% and Windows Server 6% (selfh.st), macOS 5%, and Mac mini 4% as hardware (Deployn). Likely much higher among *non-hobbyist families*, which is HEMB's audience: "the old gaming PC" or "the Mac mini in the closet". Plex on Windows is the classic first media server.

**Why people choose it:** It's the computer they already have, and Plex and Jellyfin have native installers.

**What HEMB needs:**
- Docker Desktop (WSL2 backend on Windows) runs most catalog Compose files unchanged. HEMB must be built for Windows and macOS (Go cross-compiles easily), and paths must be translated (`C:\Media` to `/run/desktop/mnt/host/c/Media`, or the WSL path).
- Detect native installs (Plex Media Server service, Jellyfin tray app) and connect to them, not replace them.
- Honest limits in the wizard: "on Windows/Mac, these features won't work: …"

**Pitfalls:**
- **No hardware transcoding in Docker Desktop on Mac.** There's no GPU in the Linux VM, and VideoToolbox is only available to native apps. Windows/WSL2 can do NVIDIA (CUDA) but Intel QSV is unreliable. Recommend *native* Jellyfin or Plex on these hosts and containers for everything else.
- **Host networking and multicast:** Docker Desktop runs containers in a VM. `network_mode: host` is limited or opt-in, so DLNA, Chromecast and HA discovery break and LAN devices can't easily reach containers on non-published ports.
- File-sharing performance between Windows/macOS and the VM is slow, and file-watch events (Jellyfin real-time monitoring) don't cross over reliably.
- Sleep: desktops go to sleep and laptops close their lid. HEMB should warn and offer to change power settings, like the laptop-after-outage note in the status doc.
- Windows Defender and firewall prompts on first port bind. Mac needs "Full Disk Access" for external drives.

### 7. Bare-metal and native installs (apt packages, systemd)

**How common:** Only 4% "bare metal" as a preference, and 26% say "depends" (selfh.st). Native installs show up mainly as Proxmox helper-script LXCs, Plex or Jellyfin from apt repos, and Windows/Mac installers.

**Why people choose it:** Simplest GPU access (no device mapping), less overhead on a Pi, or "Docker scares me".

**What HEMB needs:** Mostly *detect and connect*. Find the service (`systemctl status jellyfin plexmediaserver`), read its port from its own config, and ask it for its version and API key. Installing natively is a second installer backend per app (apt repo setup, systemd units, user creation), which is a lot of per-app upkeep. Offer it only for the media server on hosts where Docker GPU access is the problem (Mac, some LXCs).

**Pitfalls:** Package repo drift, apps running as their own users (`jellyfin`, `plex`) needing group membership on the media folder, and uninstall and upgrade paths that HEMB would then own.

### 8. Kubernetes / k3s (and Docker Swarm)

**How common:** Kubernetes 9.6% and Swarm 3.2% (Deployn). 23% say they use "orchestration" of some kind (selfh.st), but that includes Swarm and Nomad. These are almost entirely tech-career hobbyists who use GitOps (Flux or Argo CD) and want to manage their own manifests.

**Why people choose it:** Learning for work, high availability across nodes, GitOps.

**What HEMB needs:** Helm or kustomize output instead of Compose, PVCs, an ingress, and GPU via the Intel or NVIDIA device plugin. In practice the main value HEMB offers here is the *catalog* (needs↔provides, connection setup) and the *check/monitor* side, not installation. A "connect to existing" mode (talk to apps by URL plus API key) would serve these users without HEMB generating manifests.

**Pitfalls:** Most media apps are single-instance SQLite apps that gain nothing from k8s. Host networking or multus is needed for discovery, and RWX storage for shared media. This is also the audience least likely to want a wizard.

### 9. Cross-cutting: GPU and hardware transcoding

| Platform | Intel iGPU (QSV/VAAPI) | NVIDIA | AMD | Notes |
|---|---|---|---|---|
| Linux + Docker | `/dev/dri` + render GID | toolkit + runtime | `/dev/dri` (VAAPI) | Best-supported path |
| Proxmox LXC | `dev0:` passthrough + GID mapping | driver on host *and* in LXC, same version | `/dev/dri` | Host keeps the GPU too |
| Proxmox VM | full PCI or SR-IOV passthrough | full PCI passthrough | PCI | Host loses the GPU |
| Unraid | Intel GPU TOP plugin + `/dev/dri` | Nvidia Driver plugin | limited | Plugins required |
| TrueNAS SCALE | app GPU toggle | supported (driver bundled) | limited | Set per app |
| Synology | `/dev/dri` on Intel x86 models only | no | no | Many models have no iGPU |
| Windows | unreliable in Docker | WSL2 CUDA works | poor | Native Plex/Jellyfin is better |
| macOS | n/a | n/a | n/a | Native only (VideoToolbox) |

Also: Plex HW transcoding needs Plex Pass, while Jellyfin's is free. Intel 7th gen or newer handles HEVC 10-bit, and 11th gen or newer (or Arc) handles AV1 decode. The GPU matters for local Whisper STT too (NVIDIA CUDA), which is relevant to the voice stack.

---

## What this means for HEMB's design (cross-cutting)

1. **A setup question, not a scan:** "What do you already have?" with picture choices: one computer / a NAS plus a computer / Proxmox / Unraid, TrueNAS or Synology / Windows or Mac / Home Assistant box. Then detect only on the machine HEMB runs on, and only confirm the rest.
2. **Hosts as first-class catalog data:** each host gets platform, arch, GPU, storage roots, PUID/PGID preset, and Compose target style (plain, TrueNAS custom app, Synology project, Unraid). Components get placed on hosts, and provides carry reachable URLs.
3. **"Connect to existing" for every app**, by URL plus credentials, regardless of how it was installed (native, LXC, HAOS add-on, k8s). This one feature serves configurations 3, 4, 7 and 8 without new installers, and it's also the basis of the planned migrate feature.
4. **One storage plan:** a single `/data` root (or a platform preset) with `media/` and `downloads/` on the same filesystem, config always on local disk, a hardlink check in `hemb check`, and a mount-ready gate before containers start (power-cut recovery).
5. **A GPU probe and per-platform device snippets** in the media and voice manifests, with the render GID read at install time.
6. **Network mode per component:** host networking for discovery-dependent apps (HA Container, Music Assistant, DLNA, Wyoming satellites), bridge for the rest. Warn on Docker Desktop.

## Recommended priority order

| # | Configuration | Why this rank | Effort |
|---|---|---|---|
| 1 | **Single Linux host, Docker Compose** (including inside a VM or LXC) | Covers the base case plus most Proxmox users for free. Get storage, PUID/PGID, GPU, hardlinks and adopting existing stacks right. | Low (mostly hardening what exists) |
| 2 | **Multiple hosts + HAOS as an external appliance** | 80% have 2+ devices, and 29% run HAOS. Needs the host inventory, NFS/SMB mounts with boot ordering, and the HA API connection. This is isaac's own setup (Echo/HA plus laptop STT plus media server). | Medium |
| 3 | **Proxmox awareness** (detect LXC/VM, guide GPU and bind mounts, later API-driven LXC/VM and HAOS VM creation) | 45% share, and the most common primary host. Detection is cheap; API automation can come later. | Low → Medium |
| 4 | **NAS platforms:** Unraid, TrueNAS SCALE, Synology (and OMV ≈ #1) | 10–19% each, and a big share of the less-technical audience. Mostly path and UID presets plus writing Compose where the platform UI manages it. | Medium |
| 5 | **Windows / macOS via Docker Desktop** | Small in surveys but likely larger among families. Needs cross-builds, path translation, and honest "native media server" advice. | Medium |
| 6 | **Native installs** (connect-only first, install the media server natively only where Docker can't use the GPU) | Connect-to-existing is cheap and broadly useful. A full native installer is expensive to maintain. | Low (connect) / High (install) |
| 7 | **Kubernetes / k3s** | About 10%, very technical, wants its own manifests. Serve it with connect and monitor only. | Skip installs |

Start with #1 and #2 together. The real-world home-network test (currently on hold) is exactly configuration 2, so it would also be the validation run for this work.
