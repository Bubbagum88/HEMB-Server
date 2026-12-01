# Voice assistant setup: paths, variations and engines

Plan for how HEMB sets up a voice assistant on an Echo or other device, how it ties into Google, Alexa and phone
assistants, and which speech engines to recommend for each kind of hardware. Written 2026-11-18. This is a design
doc: it says what to build and what the person sees. Nothing here is built yet beyond the four voice components
already in the catalog (`wyoming-whisper`, `wyoming-piper`, `wyoming-openwakeword`, `echo-stt`) and the `echo-dot`
device.

Rules this follows, from [APP_STANDARD.md](APP_STANDARD.md) and [practices.md](practices.md):

- **Home Assistant Assist is the hub.** Every path below ends in an Assist pipeline (wake word → speech-to-text →
  agent → voice). HEMB installs the services, writes the pipeline through Home Assistant's own API, adopts the
  devices, then checks. HEMB never sits in the audio path.
- **Ask first, never scan unapproved networks.** HEMB asks what devices the person has; it finds them only on the
  networks they listed.
- **Nothing exposed to the internet by default.** Paths that need a public address (manual Alexa or Google linking)
  are optional, marked, and explained.
- **Every path has a written version.** If HEMB can't do a step (rooting an Echo, signing in to Amazon), it prints the
  steps instead, and the same steps live in the Help tab.

---

## 1. The pieces, and where each one can run

| Piece | What it does | Runs on the device | Runs on the server | In the cloud |
|---|---|---|---|---|
| Wake word | hears "okay Nabu", "Alexa", "hey Jarvis" | microWakeWord (ESPHome satellites, Voice Satellite card); Amazon's own engine (Echo Dot 3 with echo-dot-assist) | openWakeWord (`wyoming-openwakeword`) | n/a |
| Speech-to-text (STT) | turns speech into words | n/a | Speech-to-Phrase, Whisper (`wyoming-whisper`), Parakeet (`echo-stt`) | Home Assistant Cloud |
| Agent | decides what to do | n/a | Home Assistant's built-in intents; a local LLM (Ollama) | Anthropic, OpenAI, Google Gemini through their HA integrations; Home Assistant Cloud |
| Voice (TTS) | speaks the answer | n/a | Piper (`wyoming-piper`), Kokoro (in `echo-stt`) | Home Assistant Cloud |
| Player | plays answers and music | the satellite's speaker | Music Assistant sends music to it | n/a |

Wake word on the device is the default whenever the device supports it: the device then sends audio only after it
hears its word, and the server does less work.

---

## 2. The setup paths (variations)

Each path gets one of three support levels, shown in the wizard and the tracker:

- **Automatic**: HEMB does every step after the person says yes.
- **Guided**: HEMB does the server side and the Home Assistant side; the person does a short device step (plug in,
  press a button, open an app) from steps HEMB shows.
- **Instructions**: HEMB can't safely do it (rooting, vendor accounts, soldering); it shows the steps and then checks
  the result.

### Path A. A ready-made voice speaker (recommended for new hardware) · Guided

Devices: Home Assistant Voice Preview Edition, FutureProofHomes Satellite1, M5Stack Atom Echo S3R, ESP32-S3-BOX-3,
ReSpeaker XVF3800 boards, and other ESPHome voice devices. These run microWakeWord on the device and have proper
microphone processing.

Person: plugs it in and joins it to Wi-Fi from its own setup page or the HA app (Bluetooth onboarding).
HEMB: adds the ESPHome entry in Home Assistant (same `ha-integration` link the `echo-dot` device uses), assigns the
pipeline HEMB built (section 4), picks the wake word, checks the device answers "what time is it".

Catalog: one `device` component per family (`voice-pe`, `satellite1`, `esp32-s3-box`), modelled on `echo-dot`.

### Path B. Repurpose an Echo · Instructions, then Guided

| Echo model | Method | Difficulty | Keeps |
|---|---|---|---|
| Echo Dot 2nd gen | echo-dot-assist, micro-USB cable only | easiest | mic array, speaker (weak), light ring |
| Echo Dot 3rd gen (2018) | echo-dot-assist, case opened and wires attached | medium, can brick | mic array, Amazon's wake word engine, speaker, buttons, light ring, Music Assistant playback |
| Echo 2nd gen | echo-dot-assist, USB soldered inside | hard | as above |
| Echo Show 5/8 (2019, 2021), Echo Spot | TECHO5 (Alpine Linux), amonet / saiyaku-athena unlock | hard; Show 8 2nd gen needs a full backup first | screen, mics, speaker |
| Echo Dot 4th/5th gen and anything after 2021 | no public unlock as of Oct 2026 | not possible | use Path E instead |

Links: [echo-dot-assist](https://github.com/Gamer92000/echo-dot-assist),
[TECHO5](https://github.com/HuskerMinion/techo5),
[Dot 3 forum thread](https://community.home-assistant.io/t/echo-dot-3rd-gen-2018-as-a-fully-local-assist-satellite-keeping-amazons-mic-array-and-wake-word-engine/1025971).
The current Awexa test bed is this path ([awexa-setup.md](awexa-setup.md)).

Person: follows the project's flashing guide (HEMB shows the model's steps, the warnings, and the firmware version
it needs). HEMB never flashes a device itself.
HEMB: once the Echo appears as an ESPHome device, the rest is Path A. It also turns off the Echo's internet access
reminder (block it at the router) and adds it as a Music Assistant player.

Wizard question: "Which Echo is it?" with pictures, so the person isn't asked for a model number they don't know.

### Path C. A small Linux box as a speaker · Guided (Automatic once the `hemb agent` exists, M3)

Devices: Raspberry Pi Zero 2 W / Pi 3 / Pi 4 / old laptop or mini PC, with a USB speakerphone or a mic hat.
Software: `linux-voice-assistant` (ESPHome protocol, the current successor to `wyoming-satellite`) with
openWakeWord or microWakeWord on the box.

Person: puts Raspberry Pi OS Lite on a card (HEMB shows the Pi Imager settings) or names an existing machine.
HEMB: installs the satellite with Docker on that host (needs the multi-host work in S5/S6), then Path A.

Good for: a room with an old machine already in it, or a better microphone than an Echo has.

### Path D. Phones, tablets, watches and browsers · Guided

| Device | How | Wake word |
|---|---|---|
| Android phone | HA Companion app set as the default assistant (long-press power or "hey Google" gesture replaced by Assist) | on-device in the app (2026), or press-to-talk |
| Wear OS watch | Companion app Assist tile | press-to-talk |
| iPhone, iPad, Apple Watch, CarPlay | Companion app Assist; a Siri Shortcut "Assist" so "Hey Siri, Assist" opens it | Siri, then Assist |
| Wall tablet, old phone, any browser | [Voice Satellite card](https://github.com/jxlarrea/voice-satellite-card-integration) (HACS) makes it a real Assist satellite with microWakeWord in the browser | on-device |

Person: installs the app or opens the dashboard, allows the microphone.
HEMB: the phone steps are help entries. For the Voice Satellite card, HEMB can install HACS and the card
(both are files in HA's config folder) after a confirmation, and add a dashboard view. The card needs HTTPS to use
the microphone, so it depends on the optional reverse proxy in [practices.md](practices.md).

### Path E. Keep stock Alexa or Google speakers and link them to Home Assistant · Guided or Instructions

This path doesn't give the stock speaker HEMB's assistant; it lets "Alexa, turn on the lamp" or "Hey Google, dim the
lights" control what Home Assistant exposes. Free-form questions still go to Amazon or Google.

| Link | Easiest way | Without a subscription | Internet exposure |
|---|---|---|---|
| Alexa controls HA devices | Home Assistant Cloud (Nabu Casa): turn on Alexa, enable the skill in the Alexa app | own Alexa Smart Home skill + AWS Lambda | Cloud: outbound tunnel only. Manual: HA must be reachable over public HTTPS |
| Google / Gemini controls HA devices | Home Assistant Cloud: turn on Google Assistant, link in the Google Home app | own project in the Google Home Developer Console | same as Alexa |
| Siri controls HA devices | HomeKit Bridge integration (local, no account) | same | none |
| HA speaks on stock Echos (announcements, TTS) | Alexa Media Player (HACS, signs in to Amazon) | same | none, but stores an Amazon login |
| HA speaks on Google / Nest speakers | Google Cast media players (built in) plus a Piper voice; Music Assistant for music | same | none |
| HA sends a command to Google (broadcasts) | Google Assistant SDK integration | same | none |

Google note: Google is moving Nest speakers and phones from Google Assistant to Gemini for Home (rolling out through
2026, by device and country). Reports from Aug 2026 say device control from HA's integration keeps working under
Gemini, but voice routines that called Home Assistant scripts broke for some people. HEMB should expose devices and
scenes, not scripts, to Google, and re-check this before shipping. There is no supported way to send free-form speech
from a Google speaker into Assist (Conversational Actions were shut down in 2023).

Alexa note: Alexa+ is replacing classic Alexa on newer Echos; the Smart Home skill API is unchanged so far.

Home Assistant Cloud is **never the default** (isaac, 2026-11-18). HEMB asks whether the person already has a Home
Assistant Cloud subscription and branches on the answer:

- **Has it:** link Alexa/Google through it (Guided: HEMB turns on the Alexa or Google switch and the exposed entities
  through HA's API; the person enables the skill or links the account in the Alexa or Google Home app).
- **Doesn't have it:** HomeKit Bridge for Siri (Automatic); for Alexa/Google, the manual routes as instructions with a
  clear warning that they need HA reachable from the internet, which breaks the "nothing exposed" default. HEMB
  mentions that Home Assistant Cloud would avoid the open port, as information, not a sales pitch.
HomeKit Bridge is fully local and HEMB can set it up automatically (`ha-integration`, domain `homekit`), so it is the
default answer for "make Siri work".

### Path F. Cars and remote use · Instructions

Android Auto / CarPlay through the Companion app, outside the home through Home Assistant Cloud or the person's VPN
(Tailscale/WireGuard, from [practices.md](practices.md)). Help entries only.

---

## 3. Engines by hardware

HEMB already reads CPU, memory, x86-64-v2 support and graphics (`internal/sysinfo`). It picks a profile from that,
shows why ("4 GB, ARM: fast fixed commands"), and lets the person change it. Numbers are typical times for a 3-second
command.

| Profile | Hardware | Speech-to-text | Voice | Wake word | Agent | Expect |
|---|---|---|---|---|---|---|
| **Small** | HA Green, Raspberry Pi 4, any 4 GB ARM box | **Speech-to-Phrase** (fixed commands, under 1 s; 150 ms on a Pi 5) | Piper, `low` or `medium` voice | on the device; openWakeWord only if a satellite needs it | HA built-in; optional cloud LLM fallback | fast for home commands; can't answer open questions locally. Whisper here takes 5–8 s |
| **Old x86** | pre-AVX2 laptops/PCs like the N5050 test bed, 4–8 GB | **Parakeet 110M** (`echo-stt`, under 1 s); Whisper `tiny-int8` if the CPU is x86-64-v2 and Parakeet isn't wanted | Piper `medium` | as above | HA built-in + cloud LLM fallback | open speech, under a second |
| **Mini PC** | Intel N100/N150/N305, Pi 5 8 GB, 8–16 GB | **Whisper `base-int8`** or **`small-int8`** (about 1 s on N100-class); Parakeet as the fast option | Piper `medium`; Kokoro for a more natural voice | as above | HA built-in + cloud LLM fallback; a local LLM is too slow here | the default HEMB target |
| **Desktop CPU** | 6+ modern cores, 16 GB+ | Whisper `small-int8` / `medium-int8` | Piper or Kokoro | as above | HA built-in + cloud LLM, or a small local model (3–4B) if the person accepts a few seconds | best accuracy without a GPU |
| **GPU** | NVIDIA with 8 GB+ VRAM (render group set, toolkit installed) | Whisper `large-v3-turbo` / `distil` on the GPU, 1–2 s | Kokoro | as above | **local LLM through Ollama** (a 7–8B model that supports tool calling) | fully local, open questions included. Needs issue #17 (real-GPU check) first |
| **Cloud** | any, internet required; offered only if the person already has Home Assistant Cloud | Home Assistant Cloud | Home Assistant Cloud | as above | Home Assistant Cloud or a cloud LLM | easiest, paid, not local |

Rules that override the table:

- **Language.** Speech-to-Phrase and Parakeet 110M cover fewer languages than Whisper. If the person's language
  isn't supported, step up to Whisper (or Cloud), and say so.
- **Two engines.** On Small and Old x86, offer a second pipeline: the fast local one as the default, plus a "full"
  one using a cloud agent, so open questions still work. Assist's "prefer handling commands locally" setting keeps
  home commands local either way.
- **Memory.** Count what else is installed (`requires.ram_mb` already exists): Whisper `small` needs about 1 GB,
  `medium` about 2 GB, Parakeet 0.6B about 1 GB, a 7–8B LLM 5–8 GB of VRAM or RAM.
- **Separate box.** If the HA machine is Small but another machine on the list is bigger, put STT/TTS on the bigger
  one (Wyoming over the LAN). This is exactly the Awexa setup, and the multi-host work (S5/S6) makes it Automatic.
- **Wake words.** Device-side when possible. The Echo Dot 3 keeps Amazon's engine ("Alexa", "Echo", "Computer").
  Custom words: microWakeWord models for ESPHome devices, `.tflite` files for openWakeWord (needs the custom model
  folder noted in `wyoming-openwakeword` help).

---

## 4. What the wizard does

New wizard step, **Voice**, after Smart home (it needs Home Assistant linked; it slots into wizard part two, issue #15):

1. **Do you want a voice assistant?** No / Yes, fully local / Yes, cloud is fine.
2. **Which devices will listen?** Tick boxes with pictures: a Home Assistant Voice speaker or similar (A), an Echo (B,
   then "which one?"), a spare Raspberry Pi or old computer (C), phones and tablets (D). Plus a separate question:
   **Keep using Alexa or Google speakers too?** (E).
3. **Do you have a Home Assistant Cloud (Nabu Casa) subscription?** Yes / No / Not sure (Not sure: HEMB reads the
   cloud integration's state from HA and says which). The answer picks how Alexa/Google are linked (Path E) and whether
   the Cloud engine profile is offered. It is never assumed or pushed.
4. **What language?** Prefilled from the system.
5. **Recommendation.** "Your server is a *Mini PC* profile: Whisper small, Piper voice *hfc_female*, wake word on the
   speaker." Change link opens the table options.
   **Pick a voice** (built): a short starter list of the voice engine's voices in the person's language
   (`voices` in `catalog/voice/profiles.json`: medium Piper voices, which all run on old x86), each with a ▶ button
   that plays the Piper project's own sample in the browser (HEMB doesn't fetch it, and it needs internet). The pick
   is saved as `voice.voice` and Piper is installed with it; in a language other than English, the first voice of that
   language replaces Piper's English default. Kokoro voices join the list when the `kokoro` component exists.
6. **Review** shows each device's level (Automatic / Guided / Instructions) and the steps the person still has to do.

Then `hemb apply` (steps 1 to 3 are built; 4 to 6 are still to do):

1. installs the chosen Wyoming services (existing components, plus new ones in section 5);
2. adds the Wyoming entries in Home Assistant (already Automatic via `ha-integration`);
3. **creates or updates the Assist pipeline** through Home Assistant's websocket API
   (`assist_pipeline/pipeline/create`, `.../update`, `.../set_preferred`), check-first like every other reconcile;
4. adopts each device that's already reachable (ESPHome entry) and assigns the pipeline;
5. adds speakers to Music Assistant as players;
6. runs a spoken test through `assist_pipeline/run` with a recorded "what time is it" and shows the result.

Steps 3 and 6 need a websocket client: Home Assistant's pipeline commands are websocket-only (to confirm against the
current HA release before building). Music Assistant turned out not to need one (its `POST /api` takes the same
commands over HTTP, PR #47), so this is the first user of a stdlib websocket client in HEMB; keep it generic so other
HA websocket-only settings can use it.

Help tab: every path's steps exist as help topics (`voice-device-<path>`), so a person who skipped the wizard, or added
a device later, finds the same instructions, and Help can re-run the device test.

---

## 5. Proposed work

Fits roadmap S8 "Voice assistant extras as components" and wizard part two (#15). Suggested order:

1. **Profiles + recommendation** (built): `catalog/voice/profiles.json` holds the table above, `internal/voice`
   picks from `sysinfo` and the answers (`voice` in hemb.json), with unit tests for each tier. Engines whose
   component doesn't exist yet (Speech-to-Phrase, Kokoro, GPU Whisper) are marked `planned` and skipped with a note.
   The cloud profile is only offered when the person said they have Home Assistant Cloud and that cloud is fine.
2. **Pipeline as code**: stdlib websocket client for Home Assistant, `assist_pipeline` create/update/check,
   pipeline recorded in the links ledger so `--prune` can remove it. The client and the check-first pipeline calls
   are built (`internal/ha/ws.go`, `pipeline.go`), tested against Home Assistant 2026.11.2: confirmed that pipeline
   create/update take every field (null for "none"), engines are entity ids (`stt.*`, `tts.*`,
   `conversation.home_assistant`), and `config/entity_registry/list` maps a Wyoming entry to its entities. Wiring it
   into apply is done: the wizard installs the picked engines and points Home Assistant's stt and tts at them,
   and apply makes the pipeline `HEMB voice` (preferred) once the Wyoming entries exist. Recording it in the
   ledger for `--prune` is still to do.
3. **New components**: `speech-to-phrase` (Wyoming), `kokoro` (Wyoming, standalone), `ollama` (service, GPU profile),
   devices `voice-pe`, `satellite1`, `esp32-s3-box`, `linux-voice-assistant` (needs remote hosts), `voice-satellite-card`
   (HACS), integrations `homekit` (Automatic), `cloud` (Guided: the person signs in), `alexa-media-player` (Guided).
4. **Echo help**: per-model instructions (B table) with warnings and a "check it worked" step.
5. **Wizard Voice step + review levels.** The step is built: questions 1 to 5 above, saved as `voice` in hemb.json, with
   the recommendation from `POST /api/setup/voice`. "Not sure" about Home Assistant Cloud points to where HA shows it;
   reading it from HA comes with the websocket client. Pictures of each Echo and the per-device levels on Review are still to do.
6. **Spoken test** in `hemb check` and Help.
7. **Alexa/Google manual linking**: instructions only, behind the "expose to the internet" practice setting.
8. **Adopting an existing voice setup** (built, phase 1): `hemb voice adopt` keeps the person's own pipeline and
   agent instead of making `HEMB voice`. Plan and next phases: [voice-adopt.md](voice-adopt.md).

## 6. Open questions

- ~~Is Home Assistant Cloud an acceptable default?~~ Decided 2026-11-18: not the default; the wizard asks whether the
  person has it (section 4, question 3).
- Should `echo-stt` become an installable Docker component (Parakeet image) so the Old x86 profile is Automatic?
- Which cloud LLM is the default fallback agent? (The test bed uses Anthropic Haiku.)
- Buy a Voice PE or Satellite1 for testing Path A, or test with the Echo only?

Sources (read 2026-11-18): [HA local voice guide](https://www.home-assistant.io/voice_control/voice_remote_local_assistant/),
[Voice chapter 10](https://www.home-assistant.io/blog/2025/06/25/voice-chapter-10/),
[Speech-to-Phrase, chapter 9](https://community.home-assistant.io/t/speech-to-phrase-brings-voice-home-voice-chapter-9/846993),
[N100/N150/Green comparison](https://esp32.co.uk/home-assistant-local-voice-and-ai-green-vs-n150-n305-mini-pc/),
[Gemini for Home and the HA integration](https://community.home-assistant.io/t/gemini-for-home-update-does-it-works-with-google-assistant-integration/1014229),
[After Google Assistant is discontinued](https://community.home-assistant.io/t/will-the-google-assistant-integration-i-set-it-up-manually-without-nabu-casa-still-work-after-ga-is-discontinued/1020537),
[Echo Dot 5th gen thread](https://community.home-assistant.io/t/de-amazonizing-an-echo-dot-5th-generation-for-use-as-a-wyoming-satellite-and-multiroom-speaker-in-home-assistant/726094),
[Voice Satellite card](https://community.home-assistant.io/t/voice-satellite-turn-any-tablet-phone-or-browser-into-a-private-alexa-google-home-siri-for-home-assistant/1008350).
Some figures come from forum posts and a third-party article; they are marked as reports, not vendor statements.
