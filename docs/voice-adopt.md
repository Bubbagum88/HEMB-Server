# Adopting a voice assistant that already runs

isaac asked on 2026-11-20 for the voice setup that already runs at home (speech-to-text, voices, an Anthropic
agent and Home Assistant, the "Awexa" setup in [awexa-setup.md](awexa-setup.md)) to be rebuilt and managed by
HEMB. This page is the plan and what's built so far.

## Rules this follows

- **Nothing changes until the person says so.** Adopting only reads; Home Assistant is changed by `hemb apply`,
  and only in the ways listed below.
- **Programs are recognized by asking them**, at addresses the person types. Nothing on the network is scanned.
- **HEMB never sits in the data path.** The Echo talks to Home Assistant, Home Assistant to the speech service and
  the agent, directly, exactly as before.
- **The agent's API key stays in Home Assistant.** HEMB records which agent the pipeline uses (for example
  `conversation.claude` from the `anthropic` integration), never its settings or key.

## The plan

| Phase | What | State |
|---|---|---|
| 1. Adopt in place | `hemb voice adopt`: read the pipeline, connect the pieces where they run, keep the person's pipeline and agent | **built (this page)** |
| 2. Rebuild piece by piece | move each piece onto a HEMB-installed one, one at a time, with the pipeline following | step 1 built; isaac chose this path 2026-11-20 |
| 3. Rebuild elsewhere | the same, onto a new server, from the snapshot | to do, after the home-network test (on hold) |

### Phase 1: adopt in place (built)

`hemb voice adopt` (run on the machine with HEMB's config, after `hemb setup` with "An existing setup" and a Home
Assistant token saved):

1. Lists Home Assistant's Assist pipelines (websocket `assist_pipeline/pipeline/list`), the entity registry and
   the integration entries. It offers the preferred pipeline, or lets the person pick another.
2. Shows the pipeline: speech-to-text, voice (and its voice name), agent (and the integration behind it), wake
   word, language.
3. For each Wyoming service the pipeline uses, asks where it runs. HEMB asks that address its Wyoming name and
   checks it's the same service Home Assistant uses (the name is the entry's title), then which catalog program
   it is (`scan.IdentifyAt`: the catalog's identify rules, on that one address). A different service is refused.
4. For each ESPHome device (the rooted Echo), optionally asks its address so `hemb check` can test it.
5. After a yes, writes to hemb.json:
   - the programs as connected, not installed (`install` off, with `host` and any moved port), so apply never
     reinstalls them;
   - `home-assistant` if it wasn't there, with its speech needs pointed at the adopted programs (`use`);
   - `voice.adopted`: the pipeline's name, its agent, the agent's integration, and whether it was preferred;
   - `voice.want`: `cloud-ok` when the agent is a cloud service (Anthropic, OpenAI, Google), else `local`.
6. Saves a snapshot of every pipeline and the engines behind them (names and ids only) to
   `state/voice-adopted.json` beside the config, for putting it back or rebuilding elsewhere.

From then on `hemb apply` **keeps the adopted pipeline instead of making `HEMB voice`**:

- it stays named as it is, and stays preferred if it was;
- its agent is put back to the adopted one if it was changed in Home Assistant (adopt again to keep a new one);
- its speech-to-text and voice follow the programs HEMB links to Home Assistant, so moving the speech service in
  phase 2 updates the pipeline by itself; when the voice engine changes, the voice name becomes the new engine's;
- if the pipeline is gone or renamed, apply asks the person (adopt again, or drop `voice.adopted` to let HEMB make
  its own) instead of creating another.

The web wizard keeps `voice.adopted` when its Voice step is saved again.

Before this, apply would have made a new `HEMB voice` pipeline with Home Assistant's built-in agent and made it
preferred, which on an existing setup like Awexa would have quietly replaced the Anthropic agent on the Echo.

### Phase 2: rebuild piece by piece (to do)

Each piece moves on its own, with the assistant working between steps. Order, easiest and safest first:

1. **Back up Home Assistant first** (built): before `hemb apply` first changes Home Assistant on a day, Home
   Assistant backs itself up to its own disk through its backup integration (websocket `backup/generate` to the
   local agent, tested against Home Assistant 2026.11.2 in a container). One a day at most, newest 3 of HEMB's
   kept, other backups never touched; if it fails, apply changes nothing in Home Assistant. On by default:
   `practices.ha_backup` ([practices.md](practices.md)). The backup isn't encrypted (Home Assistant's backups
   hold its own secrets, the agent's key included) and stays on Home Assistant's disk; copying it off the machine
   isn't covered yet. The HAOS local agent name (`hassio.local`) is still to confirm on a real HAOS.
2. **Speech service** (built; isaac chose Parakeet first, 2026-11-20, with other engines swappable): the speech
   bridge now also runs as a container, `ghcr.io/bubbagum88/echo-stt` (`voice/Dockerfile`, published by
   `.github/workflows/voice.yml` after it transcribes and speaks in CI, also on an emulated Sandy Bridge CPU).
   `echo-stt` became an installable component with options for the variations: `engine` (`parakeet110m` or
   `parakeet` 0.6B), `tts_engines` (`piper`, `kokoro,piper`, `kokoro`, `off`), `voice` and `language`. Models
   download on first start into `{data_dir}/echo-stt`, so switching engine is `hemb options echo-stt engine=...`
   and apply. Other engines stay swappable the usual way: point Home Assistant's `stt`/`tts` at another program
   (`wyoming-whisper`, `wyoming-piper`) and the adopted pipeline follows on the next apply.

   Moving the laptop's bridge into the container (by hand, when isaac wants to; HEMB never stops a running
   service itself):
   1. On the laptop, with Docker and HEMB there: `sudo systemctl disable --now echo-stt-bridge` (both use port
      10300; the old install stays in `/opt/echo-stt` to go back to with `sudo systemctl enable --now echo-stt-bridge`).
   2. In hemb.json, set `echo-stt` to `"install": true` and remove its `host`; then `sudo hemb apply`.
   3. The container calls itself `parakeet110m`, like the bridge, so Home Assistant's existing Wyoming entry and the
      adopted pipeline keep working unchanged. Say a few commands to the Echo before removing `/opt/echo-stt`.

   Not done yet: the bridge's larger voice library (the US Piper set and character voices) is opt-in in the
   container (`PIPER_VOICES`, `PIPER_EXTRA` in its environment, not yet HEMB options), and the first container
   publish needs isaac to make the `echo-stt` package public once on GitHub (Packages > echo-stt > Package
   settings > Change visibility), or Docker on the laptop can't pull it without a login.
3. **Agent as a catalog piece** (built): a new `anthropic` component and a Home Assistant need `agent`
   (protocol `anthropic`) linked through Home Assistant's own Anthropic integration, with the API key as a
   `type: secret` option (`hemb options anthropic`), so a rebuilt Home Assistant gets the same agent without hand
   setup. Home Assistant's setup makes the agent with only the Assist tools, which is what voice satellites need.
   - `hemb voice adopt` connects it when the adopted agent comes from that integration. HEMB doesn't need the key
     while Home Assistant already has the integration: an `ha-integration` link whose key HEMB was never given
     counts as done when Home Assistant has an entry for that integration.
   - When Home Assistant is set up again, the agent's entity id can change (`conversation.claude_conversation`).
     Apply then puts the same integration's current agent in the adopted pipeline; with no agent at all it leaves
     the pipeline alone and says how to get it back.
   - The config flow's form was checked on Home Assistant 2026.11.2; adding it with a real key wasn't tried here
     (no key, and the test container can't reach Anthropic). Agent options (instructions, model, web search) stay
     the person's, in Home Assistant.
4. **Home Assistant packages** (built; isaac chose "write to a folder you point it at", 2026-11-20): the packages
   in `home-assistant/packages/` are built into hemb. HEMB knows the config folder of a Home Assistant it installed:
   on this machine it writes there itself, on a paired one that machine's agent does ([machines.md](machines.md)).
   For any other, `home_assistant.config_dir` in hemb.json is Home Assistant's config folder as HEMB's machine sees
   it (on Home Assistant OS: the Samba share add-on's `config` share, mounted there); when set, it is used first.
   `hemb voice phrases on <name>` turns a package on: `home_assistant.packages` names the packages to keep current (`["awexa", "awexa_memory",
   "awexa_phones"]`, or `["*"]` for all, including the media thread's `hemb_media`). Apply copies only files that
   differ (after the step 1 backup), asks Home Assistant to check its configuration, and reloads its YAML
   (`homeassistant.reload_all`, no restart). If the check fails, every file is put back as it was and Home
   Assistant's error is shown. HEMB never edits `configuration.yaml`: if it doesn't include the packages folder,
   apply shows the two lines to add.
   - Tested against Home Assistant 2026.11.2 in a container: all three Awexa packages loaded by reload alone (42
     automations). The first try failed the check because `awexa_phones` needs the home's own
     `awexa_contacts.yaml` beside `configuration.yaml`; the files were put back and the error named that file.
   - The agent's plain-English instructions stay a by-hand paste into the agent's settings (Home Assistant keeps
     them in the integration's options, which have no stable API to set them yet).
5. **The Echo**: already connected through ESPHome; a rebuild re-links it from the snapshot's device list.
6. **Home Assistant itself**: stays a HAOS VM (HEMB doesn't install Home Assistant). On a new server, restore the
   phase-2 backup into a new HAOS install, then run apply.

### Phase 3: rebuild on another server (to do)

The same steps onto the rebuilt media server once the home-network test resumes: restore Home Assistant from its
backup, install the speech engines there, and re-point the Echo. The snapshot shows what the old setup was.

## Open questions

- Should the rebuilt speech service stay Parakeet (an `echo-stt` image), or move to Whisper on the new server?
- Where should the rebuilt pieces run: stay on the laptop, or move to the rebuilt media server?
