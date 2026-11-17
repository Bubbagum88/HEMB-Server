# Help: where to change things

The dashboard's **Help** tab and `hemb howto` answer "how do I…" questions ("change the assistant's voice", "swap
the speech-to-text engine", "use the graphics chip for video") for the programs in *this* home: which program holds
the setting, on which machine, the page to open with its real address, what to do there, and, when HEMB installed
the program, a **Change it here** button for the settings HEMB itself controls.

It follows the project's design rule: the knowledge is catalog data, not Go, and HEMB never wraps a program's
settings in an API of its own. It points at the program's own settings page, or changes one of HEMB's install
options and re-applies (the same thing `hemb options` does).

## How it's put together

| Piece | Where | What |
|---|---|---|
| Topics | [`catalog/help/topics.json`](../catalog/help/topics.json) | the questions: id, title (a task), area, search words, the `kinds` it's about, one line of context |
| Answers | each component's `help` list | where that program keeps the setting, the page, the steps, and optionally an `option` HEMB can change |
| Building the guide | [`internal/help`](../internal/help) | picks the answers from the programs in the home, fills in `{host}`, `{ha_url}` and option values, lists what provides each kind and what could be added, and searches |
| Showing it | `GET /api/help?q=…` (Help tab), `hemb howto [words]` | the same guide on the page and in a terminal |
| Changing it | `POST /api/help/option` | sets one option a help entry names, then applies (restarts that program with it) |

So the same question gets different answers in different homes. With Piper installed by HEMB, "change the voice"
shows Piper's default voice with a box to change it; with the Echo speech bridge, it shows `/etc/echo-stt.conf` on
the laptop and the restart command; with neither, it says nothing in the home makes voices yet and names the apps
that could.

## Writing a help entry

1. Pick the topic in `catalog/help/topics.json`, or add one: a lowercase-with-dashes `id`, a `title` written as the
   task ("Change the wake word"), an `area` (voice, media, backup, home, system), `words` people might type instead,
   and `kinds` if the topic is about something programs provide (`tts`, `stt`, `wake`, `media-library`...).
2. In the component that holds the setting, add to `help`:
   ```json
   {
     "topic": "assistant-voice",
     "where": "Settings > Voice assistants > your assistant > Text-to-speech",
     "url": "{ha_url}/config/voice-assistants/assistants",
     "steps": ["Open the assistant your speakers use.", "Under Text-to-speech, pick the voice."]
   }
   ```
   - `where`: the place, in the program's own words and menu names.
   - `url`: the deepest page that exists. Empty means the component's settings page. `{vars}` work as in install
     steps; a link whose `{var}` can't be filled (no Home Assistant address yet) is left out rather than shown broken.
   - `steps`: one action each, in the program's words. Facts about other software are checked first, like manifests.
   - `option`: the name of one of the component's install options, when HEMB itself controls the setting (Piper's
     default voice, Whisper's model, the graphics device for Jellyfin). Not secrets or folders. The Help tab offers to
     change it only when HEMB installed that program on this machine; otherwise it shows the `hemb options` command.
3. `go test ./catalog` checks it: known topic, something to say, a real non-secret option, every topic answered by
   some component. `go test ./internal/help` checks that no answer is left with an unfilled `{var}`.

A component can answer a topic more than once (Whisper's model and its language are two entries).

## What it can't do yet, and the plan

The steps toward controlling apps from HEMB, each using the programs' own interfaces:

1. **Point** (this version): the right page, with the real address, for the programs in the home.
2. **Change HEMB's own options** (this version): settings that live in the compose file HEMB wrote, changed and
   applied from the Help tab.
3. **Read the current setting from the program** (planned with multi-host, roadmap S5): with the Home Assistant
   token, read the voice assistants HA has (its `assist_pipeline` websocket commands, to confirm) so help can say
   "your Kitchen assistant uses Piper, voice Lessac" instead of "your assistant".
4. **Change it through the program's API** (planned with voice extras, S8): the same commands HA's own page uses,
   behind a confirmation, and only where the program has an API for it.

Help entries for apps HEMB doesn't install today, and per-app "first run" topics, grow with the catalog; the catalog
refresh job (S2) should also check that help links still open.
