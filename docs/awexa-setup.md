# Awexa: the running Echo setup (maintenance notes)

How the home's voice assistant is put together today, how to restart and recover it, what has been fixed, and what's
still open. HEMB itself is developed separately; this page is for keeping the current setup working. To build the
same setup from nothing: [awexa-replicate.md](awexa-replicate.md).

## The pieces

```
Echo Dot (rooted, ESPHome satellite)
   │ ESPHome API (26053 on the rooted Echo's firmware; its own web page is on 28931)
   ▼
Home Assistant OS ── VM "haos" in libvirt on the N5050 laptop (Arch), NAT address 192.168.122.93
   │ Wyoming (TCP 10300)                    │ conversation agent
   ▼                                        ▼
echo-stt bridge on the laptop          Anthropic (Haiku), with "Assist" as its only tool set
 (systemd: echo-stt-bridge)            Awexa package: 42 local commands answered without the AI
 speech-to-text: Parakeet 110M
 voices: Piper (US voice library + character voices), Kokoro optional
```

| Piece | Where | Settings | Logs |
|---|---|---|---|
| Speech bridge | laptop, `/opt/echo-stt` | `/etc/echo-stt.conf` (voices, speed, pitch), `/etc/echo-stt-fixes.txt` (mishearing fixes) | `journalctl -u echo-stt-bridge -f` |
| Home Assistant | libvirt VM `haos` | HA web page | Settings > System > Logs |
| Awexa commands | HA `config/packages/awexa.yaml` ([home-assistant/](../home-assistant)) | the package file | HA logs |
| The Echo | on the network | its own web page; its device page in HA | HA's ESPHome logs |

## Start order and power cuts

After the laptop boots, everything comes back by itself, in this order:
1. `libvirtd` starts (enabled), then the `haos` VM (autostart on); the speech bridge starts on its own (enabled).
2. Home Assistant boots (a few minutes; longer after a hard power cut, while it checks its disk).
3. The Echo reconnects.

**The weak link is the laptop:** it has **no working battery** (Linux sees only `AC`), so a brownout cuts it off like a
pulled plug, and it needs the power button to come back. Fix: a battery for the Inspiron N5050 (it then rides through
brownouts by itself) or a small UPS for the laptop and router. With a battery in, also set:
- UPower to power off at critical battery (`/etc/UPower/UPower.conf`: `CriticalPowerAction=PowerOff`);
- `libvirt-guests` to shut the VM down cleanly first (`ON_SHUTDOWN=shutdown` in `/etc/conf.d/libvirt-guests`, then
  `sudo systemctl enable libvirt-guests`).

`hemb check` reads all of this for you (its "After a power cut" section, [power-cut-recovery.md](power-cut-recovery.md)).
By hand:
```bash
systemctl is-enabled echo-stt-bridge libvirtd          # enabled, enabled (virtqemud stays disabled: libvirtd is used)
sudo virsh dominfo haos | grep -E "State|Autostart"     # running, enable
ls /sys/class/power_supply/                              # BAT0 appears once a working battery is in
```

## Restarting

Order matters: the bridge first, then Home Assistant, so HA reconnects to a bridge that's already up.

- Everything, with waits: [`home-assistant/restart-awexa.sh`](../home-assistant/restart-awexa.sh) (needs an HA token in
  `~/.config/awexa/ha-token`; starts the VM if it's off).
- Bridge only: `sudo systemctl restart echo-stt-bridge`
- Home Assistant only: Settings > the menu at the top right > Restart Home Assistant.
- The VM, if HA is frozen: `sudo virsh reboot haos` (or `sudo virsh destroy haos && sudo virsh start haos` as a last resort).
- The Echo: Restart on its device page in HA, or unplug it for 10 seconds.
- From the Windows PC: `ssh -t isaac@192.168.1.222 "sudo systemctl restart echo-stt-bridge"`

## Updating the speech bridge

Builds come from GitHub Actions (artifact `echo-stt-N`, kept for one day: if it's gone, **Actions > voice > Run
workflow** makes a new one). On the laptop:
```bash
tar xzf echo-stt-N.tar.gz && cd echo-stt
sudo TTS_ENGINES=piper ./install.sh
```
The installer resets voice settings to normal (pitch 0, speed 1.0, no lisp), clears the bridge's voice cache and
replaces the service file. After any voice change, also clear Home Assistant's own TTS cache (Settings > Tools >
Actions: `tts.clear_cache`), or HA keeps playing the old recordings.

## Fixed problems (so they aren't chased twice)

| Symptom | Cause | Fix |
|---|---|---|
| "Error getting LLM API ['assist', 'homeassistant'] ... Unauthorized" | the agent's "Home Assistant" tool set is admin-only; voice satellites aren't admins | agent settings: tick only **Assist** |
| "Error preparing LLM API" | Awexa command scripts were exposed to the AI | don't expose the command scripts (they run locally); expose only the tool scripts written for the AI (memory, phones), which have field descriptions |
| Developer tools missing | HA moved it into Settings (2026.2), renamed **Tools** (2026.8) | Settings > Tools |
| Speech sounded broken on long vowels ("I", "ow") | multi-character Piper phonemes were dropped on import | bridge v38: mapped to private characters (`joined.json`) |
| Voice had a lisp ("herro") | the lisp option was on | removed; installer forces normal settings |
| `install: cannot create ... File exists` | old service file in place | installer v37 removes it first |
| "I can't play that" when asking for music | no music source or player provider in HA | install Music Assistant and add a music library (below) |
| Replies took 20 s to 3 min after the move to Proxmox (logs: `-> 21.5 s` for speech-to-text, `starts after 176 s` for a voice) | the `hemb-voice` container (Home Assistant + echo-stt) had 960 MB, so both were pushed into swap on pve2's 5400 rpm laptop disk; installing another app pushed them out again | container raised to 1536 MB with **swap 0** (`pct set 103 -memory 1536 -swap 0`), zram swap on pve2 for the other guests; HEMB now sizes guests holding voice apps with no swap (2026-12-06) |
| The Echo lights up, "plays" announcements and answers, but makes no sound | Home Assistant's own address (Settings > System > Network, internal URL) still said `http://192.168.1.222`, the old VM; the Echo fetches every spoken reply from that address | set the internal URL to `http://192.168.1.240` (2026-12-07). After moving HA, always check it |
| Awexa: "I can't see Jellyfin" and "no calendar connected" | Jellyfin's only useful entity (Active clients) wasn't shared with Assist, and its two dead session players were named "HEMB" and "hemb-media"; Radicale had no calendar at all, so CalDAV in HA made no entities | shared the sensor (renamed "Jellyfin active clients"), un-shared the dead players, made a "Home" calendar with tasks in Radicale and shared calendar.home and todo.home (2026-12-07). HEMB now makes the calendar and shares both on install |
| Awexa sees Jellyfin's clients but can't say what's playing or pause/play anything (2026-12-10) | only the Active clients sensor was shared; the per-app players were hidden as "dead". Jellyfin's player for an app is greyed out (unavailable) while the app is closed, which looks dead but isn't; the truly useless ones are API sessions (HEMB, Home Assistant) that can't be told what to play | share the Jellyfin players whose supported features include PLAY_MEDIA (512) and keep the rest hidden; HEMB's Jellyfin link does this (`ha-expose` with `features`) |
| The Echo ignores ring and sound commands although HA shows it connected | its firmware got stuck after an encryption-key hiccup | restart it (the Echo's Restart button in HA) |
| Jellyfin restarting, log "The path `/config/data` has insufficient free space. Available: 1.2GiB, Required: 2GiB" | the Music Assistant image filled hemb-media's 8 GB disk; Jellyfin won't start with less than 2 GB free | `pct resize 102 rootfs +8G` (2026-12-06). HEMB's guest disk size doesn't count container images yet |
| Music Assistant "Unable to connect to the remote location" when adding the media share as a Filesystem (remote share) | an unprivileged container can't mount SMB | HEMB adds a local Filesystem provider on `/media/music`, the media share's Music folder it already mounts |
| The agent sees controls it shouldn't (Identify, Bluetooth pairing, the Echo's own assistant choice, Google Translate, server temperatures) | HA exposed new entities by default after the move | un-exposed; HEMB's Echo link keeps the Echo's ones from Assist (`hide`) |
| Music Assistant "Failed to connect to ... d5369777-music-assistant:8094" | Home Assistant restored from the HAOS backup still pointed at the old add-on, which a container setup doesn't have | `hemb add music-assistant --on <guest>` and apply: HEMB installs it, adds it to HA (signing in to Music Assistant itself) and removes the dead entry (2026-12-06) |

## What the assistant can do beyond the house

| Ability | How | Setup |
|---|---|---|
| Look things up | the Anthropic agent's built-in web search | agent options: Web search on, Include home location on, max searches 1–2 |
| Local results | Home Assistant's home location | Settings > System > General: set the address/location |
| Memory of the home | `awexa_memory.yaml`: a sensor holding remembered facts, two tool scripts, a line in the instructions | [home-assistant/README.md](../home-assistant/README.md) |
| Where is someone | person entities (Companion app trackers) exposed to the AI | expose `person.*` |
| Find a phone | `awexa_phones.yaml`: Android alarm-stream speech + ringing notification; iPhone critical alert | Companion app on each phone, `config/awexa_contacts.yaml` |
| Message a phone | `awexa_phones.yaml`: a notification to that phone | same |
| Phone calls | not possible from the Echo (no phone line); would need a VoIP/SIP service | not set up |

## Handing it to HEMB

`hemb voice adopt` records this setup in HEMB without changing it: the "Awexa" pipeline and its Anthropic agent
stay as they are, and the bridge and the Echo are connected where they run. Plan for rebuilding each piece:
[voice-adopt.md](voice-adopt.md).

## Still open

- Battery or UPS for the laptop (see Start order and power cuts).
- Music by voice: install Music Assistant, add the music library (Jellyfin on the rebuilt D830 once it's up), and use
  the Echo as a player.
- Exposed entities: keep the Echo's light ring and media player exposed; un-expose Assistant, Identify, Bluetooth
  pairing and Google Translate.
- Install the memory and phone packages, the Companion app on each phone, and `config/awexa_contacts.yaml`; turn on
  web search with home location; expose the four tool scripts and the people.
- Paste the plain-English Awexa instructions ([home-assistant/README.md](../home-assistant/README.md)) into the agent.
- Confirm the bridge on the laptop is v38 or newer (`journalctl -u echo-stt-bridge | head`).
- Idea: tap the Echo's raw microphone array with an own audio front-end (beamforming, echo cancellation, noise
  suppression), possibly in Rust.
