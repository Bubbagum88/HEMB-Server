# Replicating the Awexa voice assistant

A complete description of the home voice assistant ("Awexa") so it can be rebuilt from nothing, by hand, without
HEMB. For running and repairing the existing one, see [awexa-setup.md](awexa-setup.md); for how HEMB will manage it,
[voice-adopt.md](voice-adopt.md). Items marked *(confirm)* weren't recorded precisely; check them on the live setup
before relying on them.

## What it is

A rooted Amazon Echo Dot that works as a Home Assistant voice assistant. You say Amazon's wake word, the Echo streams
the speech to Home Assistant, a local service on the same laptop turns it into text, Home Assistant either answers
locally (its own intents plus 42 custom "Awexa" commands) or passes it to an Anthropic Claude agent, and the answer
is spoken back through the Echo in a local Piper voice. Only the AI agent (and its optional web search) uses the
internet.

```
Echo Dot (rooted, open firmware) ──ESPHome API, TCP 6053──▶ Home Assistant OS (VM "haos")
   wake word on the Echo                                     Assist pipeline "Awexa"
                                                               ├─ speech-to-text ─┐
                                                               ├─ voice (TTS) ────┼─ Wyoming, TCP 10300 ─▶ echo-stt bridge
                                                               └─ agent: Anthropic Claude (Haiku), tools: Assist only   (on the laptop)
                                                                  + packages: awexa, awexa_memory, awexa_phones
```

## Services and versions

| Part | What's used | Where it runs |
|---|---|---|
| Host | Dell Inspiron N5050 laptop (Sandy Bridge CPU: AVX, no AVX2/FMA), Arch Linux, about 4 GB RAM *(confirm)* | the laptop |
| Hypervisor | libvirt (`libvirtd` enabled; `virtqemud` left off), managed with virt-manager or Cockpit (port 9090) | the laptop |
| Home Assistant | Home Assistant OS in a libvirt VM named `haos`, autostart on, on libvirt's default NAT network (VM address `192.168.122.93`, laptop `192.168.122.1`); HA 2026.11 | the VM |
| Speech-to-text | NVIDIA **Parakeet TDT-CTC 110M** (English) through **sherpa-onnx**, in this repo's `voice/bridge.py`, served as a Wyoming speech-to-text service | the laptop, systemd `echo-stt-bridge`, TCP 10300 |
| Voice (TTS) | **Piper** voices through sherpa-onnx in the same bridge: the US English rhasspy library (7 female, 11 male) plus two character voices (Kronk, PDA); default `piper_hfc_female`; Kokoro available but off | same service, same port |
| Agent | Home Assistant's **Anthropic** integration (Claude Haiku), "Control Home Assistant" = **Assist** only; web search optional | Home Assistant, calls Anthropic's API |
| Local commands | `home-assistant/packages/awexa.yaml`: 42 automations (greetings, jokes, timers, light-ring shows, moon phase...) answered without the AI | Home Assistant |
| Extras | `awexa_memory.yaml` (remember/forget), `awexa_phones.yaml` (find and message phones through the Companion app) | Home Assistant |
| Satellite | Echo Dot 3rd gen *(confirm)*, rooted with [echo-dot-assist](https://github.com/Gamer92000/echo-dot-assist), which keeps Amazon's mic array, wake word engine, speaker, buttons and light ring and shows up in HA as an ESPHome device; HA entity ids start `echo_dot_3_<6 hex>` | on the Wi-Fi network |

Why these choices: Parakeet 110M answers a 3-second command in well under a second on the N5050 and uses about
300-400 MB; the bridge runs in the laptop's own OS (not the VM) so the VM stays small; Piper sounds natural at a
fraction of Kokoro's CPU cost on this machine.

## Rebuilding it, in order

### 1. The laptop

1. Install Arch Linux, a user with sudo, `openssh`, and libvirt with QEMU/KVM (`libvirt qemu-base virt-manager dnsmasq`;
   Cockpit with cockpit-machines is optional). Enable libvirt: `sudo systemctl enable --now libvirtd`.
2. A firewall that lets the VM reach the bridge but not the Wi-Fi: the bridge listens on 10300, allowed from the
   libvirt bridge only (ufw: `sudo ufw allow in on virbr0 to any port 10300 proto tcp`).
3. Power: without a working battery the laptop dies in any brownout and needs its power button. Fit a battery or
   a UPS (details in awexa-setup.md).

### 2. Home Assistant OS VM

1. Download the HAOS KVM image (`haos_ova-<version>.qcow2.xz`) from home-assistant.io, unpack it, and create a VM in
   virt-manager: import existing disk, UEFI firmware, 2 vCPUs, 2 GB RAM *(confirm the live VM's sizes)*, network
   `default` (NAT), name `haos`.
2. Turn on autostart: `sudo virsh autostart haos`.
3. Finish onboarding at `http://192.168.122.93:8123` from the laptop. Set the home's location (Settings > System >
   General) so local answers and web searches use it. Reaching HA from other machines on the LAN needs a port
   forward or bridged networking *(confirm how the live laptop does it)*; the Echo itself doesn't need it, because
   HA connects out to the Echo.
4. Make a long-lived token (profile > Security) for scripts like `restart-awexa.sh`; keep it in a file, never in chat
   or the repo.

### 3. The speech bridge

Builds come from this repo's GitHub Actions (workflow "echo-stt" / "voice"; artifact `echo-stt-N`, kept one day,
re-run the workflow for a fresh one). Copy it to the laptop and install:

```bash
tar xzf echo-stt-N.tar.gz && cd echo-stt
sudo TTS_ENGINES=piper ./install.sh
```

The installer creates the `echo-stt` user, installs into `/opt/echo-stt`, downloads Parakeet 110M and the Piper
voices, checks sherpa-onnx runs on this CPU, writes `/etc/echo-stt.conf`, resets the voice to normal settings (pitch
0, speed 1.0, noise 0.667, noise width 0.8, no lisp), clears the voice cache, enables `echo-stt-bridge` at boot and
transcribes a test file. Options go in front of the command: `ENGINE=parakeet` (the bigger 0.6B model, about 1 GB),
`TTS_VOICE=...`, `PIPER_EXTRA="name=URL-of-onnx ..."` for more voices. Mishearing fixes go in
`/etc/echo-stt-fixes.txt`. Check it: `journalctl -u echo-stt-bridge -f` should end with "Listening on tcp://0.0.0.0:10300".

Container alternative (same bridge): `ghcr.io/bubbagum88/echo-stt`, see [voice/README.md](../voice/README.md).

### 4. Connect the bridge to Home Assistant

1. Settings > Devices & services > Add integration > **Wyoming Protocol**: host `192.168.122.1` (the laptop, as the VM
   sees it), port `10300`. One entry provides both speech-to-text (`parakeet110m`) and the voices.
2. Settings > Voice assistants > add an assistant named **Awexa**: language English; speech-to-text: the Wyoming
   Parakeet entity; text-to-speech: the Wyoming voice entity, voice `piper_hfc_female`; conversation agent: the
   Anthropic agent (next step), with **Prefer handling commands locally** on, so the house's own commands never go
   to the AI. Make it the preferred assistant.

### 5. The AI agent

1. Settings > Devices & services > Add integration > **Anthropic**, with an Anthropic API key (it lives only in Home
   Assistant). Model: Claude Haiku (the cheapest current one).
2. Configure the agent: **Control Home Assistant: Assist only** (the "Home Assistant" tool set is admin-only and
   fails with "Unauthorized" for voice satellites). Optional: web search on, **Include home location** on, maximum
   1–2 searches.
3. Instructions: the Awexa text and the memory/phones lines in [home-assistant/README.md](../home-assistant/README.md).
4. Settings > Voice assistants > Expose: lights and other things worth controlling, the Echo's light ring and media
   player, timers, weather, each `person.*`, and the four tool scripts (Remember something, Forget something, Find a
   phone, Message a phone). Do **not** expose the Awexa command scripts, Identify, Bluetooth pairing, Google
   Translate or the Echo's assistant entity.

### 6. The packages

1. In `configuration.yaml`: `homeassistant: packages: !include_dir_named packages`.
2. Copy `home-assistant/packages/awexa.yaml`, `awexa_memory.yaml` and `awexa_phones.yaml` into `config/packages/`.
   Point them at your Echo: `./set-echo.sh echo_dot_3_<id>` (the id is the middle of its entity names).
3. For phones: install the HA Companion app on each phone, then copy `awexa_contacts.example.yaml` to
   `config/awexa_contacts.yaml` (not in packages/) and fill in names and each phone's `notify.mobile_app_...` action.
4. Check the configuration (Settings > Tools > YAML) and restart.

### 7. The Echo

1. Root and flash it with echo-dot-assist, following that project's guide for the exact model and firmware. Keep its
   `secrets/` files (update key, Wi-Fi settings) private.
2. It joins Wi-Fi and appears in Home Assistant under Discovered as an ESPHome device: add it, then set its voice
   assistant to **Awexa** on its device page.
3. Optional: light-ring designs from `home-assistant/ring/`.
4. Test: wake word, then "what time is it" (local), "tell me a joke" (Awexa command), a general question (the agent).

## Settings worth copying exactly

| Setting | Value |
|---|---|
| Bridge port | 10300, from the VM only |
| Speech engine | `parakeet110m` |
| Default voice | `piper_hfc_female`, speed 1.0, pitch 0 |
| Pipeline | "Awexa", preferred, Prefer handling commands locally on |
| Agent tools | Assist only |
| After any voice change | Settings > Tools > Actions: `tts.clear_cache`, or HA keeps playing old recordings |
| Restart order | bridge first, then Home Assistant (`home-assistant/restart-awexa.sh`) |
| Recovery after power loss | `libvirtd` enabled, `haos` autostart, `echo-stt-bridge` enabled; laptop needs battery/UPS |

## Known problems already solved

See the table in [awexa-setup.md](awexa-setup.md#fixed-problems-so-they-arent-chased-twice): LLM "Unauthorized",
"Error preparing LLM API", Developer tools moved to Settings > Tools, broken long vowels (fixed in bridge v38), the
lisp, the installer's "File exists", and music needing Music Assistant.
