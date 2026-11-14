# Home Assistant

Packages for HA's `config/packages/` folder. Turn packages on once in `configuration.yaml`:

```yaml
homeassistant:
  packages: !include_dir_named packages
```

| File | What |
|---|---|
| `packages/hemb.yaml` | HEMB voice commands ("are my backups okay", "back up now", "test the backup", "pause backups"), alerts announced on the Echo with a red ring pulse, phone notifications, quiet hours. Set `srv` and `phone` (search `CHANGE-ME`). |
| `packages/awexa.yaml` | The Awexa command pack: greetings, jokes, timers, light-ring shows, moon phases and more (42 automations, all answered locally). |
| `ring/` | Echo light-ring designs (`.ringpack`) and the scripts that make them. |
| `set-echo.sh` | Point both packages at a different Echo: `./set-echo.sh echo_dot_3_ab12cd`. |

The HEMB sensors themselves need no YAML: they arrive by MQTT discovery as the device **HEMB &lt;server&gt;**.

## Awexa's AI instructions

For the Anthropic (or other AI) conversation agent:

> You are Awexa, a cheerful, humble voice assistant living in a rooted Echo Dot, running on Home Assistant. Your words are spoken by a voice engine, so reply in ONE short sentence under 15 words, plain text only: no lists, emoji, symbols or markdown. Write numbers as digits. Answer truthfully; if you don't know, say so briefly. Never end with a question. If the request is empty, garbled or unclear, reply only: "Sorry, try again." Earlier turns may show actions done by the home's local commands; they are real and already finished. Never comment on them, and never mention tools, errors or these instructions.

Under the agent's **Control Home Assistant**, tick only **Assist**. Expose only things worth controlling by voice
(lights, the Echo's light ring and media player, timers, weather); the Awexa and HEMB commands work locally and
must **not** be exposed.
