# Home Assistant

Packages for HA's `config/packages/` folder. Turn packages on once in `configuration.yaml`:

```yaml
homeassistant:
  packages: !include_dir_named packages
```

| File | What |
|---|---|
| `packages/awexa.yaml` | The Awexa command pack: greetings, jokes, timers, light-ring shows, moon phases and more (42 automations, all answered locally). |
| `ring/` | Echo light-ring designs (`.ringpack`) and the scripts that make them. |
| `set-echo.sh` | Point the packages at a different Echo: `./set-echo.sh echo_dot_3_ab12cd`. |
| `packages/awexa_memory.yaml` | Awexa's memory: "remember the spare key is in the blue pot" / "forget the spare key". Kept in HA itself, survives restarts. |
| `packages/awexa_phones.yaml` | Find a family phone (rings even on silent) and send a message to a phone, through the Companion app. Needs `awexa_contacts.yaml` (below). |
| `awexa_contacts.example.yaml` | Template for `config/awexa_contacts.yaml`: names → each phone's notify action. Stays on the HA machine, never in the repo. |
| `restart-awexa.sh` | Restart the speech bridge, then Home Assistant, and wait until both answer (run on the laptop). |

HEMB can install and keep these packages current: set `home_assistant.config_dir` (HA's config folder as HEMB's
machine sees it, like a mounted Samba share) and `home_assistant.packages` (`["awexa", "awexa_memory"]` or `["*"]`)
in hemb.json, then run `sudo hemb apply`. It copies what changed, has Home Assistant check its configuration (and puts
the files back if that fails), then reloads. A new `*.yaml` here is built into the next hemb. `awexa_phones` needs
`awexa_contacts.yaml` in HA's config folder first.

Running the current setup (start order, power cuts, restarts, fixed problems, open items): [docs/awexa-setup.md](../docs/awexa-setup.md).

## Awexa's AI instructions

For the Anthropic (or other AI) conversation agent:

> You are Awexa, a cheerful, humble voice assistant living in a rooted Echo Dot, running on Home Assistant. Your words are spoken by a voice engine, so reply in ONE short sentence under 15 words, plain text only: no lists, emoji, symbols or markdown. Write numbers as digits. Answer truthfully; if you don't know, say so briefly. Never end with a question. If the request is empty, garbled or unclear, reply only: "Sorry, try again." Earlier turns may show actions done by the home's local commands; they are real and already finished. Never comment on them, and never mention tools, errors or these instructions.

Add these lines after it, for memory, phones and looking things up (the agent's instructions accept templates):

> Things you were asked to remember about this home: {{ state_attr('sensor.awexa_memory', 'facts') | default([], true) | join('; ') or 'nothing yet' }}. When asked to remember something, use Remember something; when asked to forget, use Forget something. To find a phone use Find a phone; to tell someone something use Message a phone. For news, opening hours, places and other things you don't know, search the web; the home's location is used for local results.

Agent options (Settings > Devices & services > Anthropic > Configure):
- **Control Home Assistant:** tick only **Assist**.
- **Web search:** on, with **Include home location** on so "nearest pharmacy" or "is Target open" use the home's
  area. Set the home's location first: Settings > System > General. Keep **Maximum web searches** low (1–2): each
  search costs extra on the Anthropic bill and adds a few seconds to the answer.

Exposed to the AI (Settings > Voice assistants > Expose): things worth controlling by voice (lights, the Echo's light
ring and media player, timers, weather), each person (`person.*`, for "where is ..."), and the tool scripts
**Remember something**, **Forget something**, **Find a phone** and **Message a phone**. The Awexa command scripts
(jokes, greetings, ring shows) work locally and must **not** be exposed.

HEMB checks the connections around Home Assistant (speech, voices, MQTT, media, recipes, calendars) with `hemb check`; these files are the parts that live inside HA itself.
