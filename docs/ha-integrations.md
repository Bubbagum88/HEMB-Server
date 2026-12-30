# Home Assistant integrations: media, voice, casting, audiobooks and recipes

Status of how HEMB ties the home's media and kitchen apps into Home Assistant (HA), checked against the catalog on
2026-11-19. For each area: what HEMB already does by itself, what is a written manual step, what is missing, and how
it should be set up. Rules that apply throughout: HEMB is never in the data path (it only configures the programs and
checks the links), and it uses each program's native HA or Music Assistant (MA) integration, never a wrapper.

Levels used below: **Auto** (HEMB does it through the program's API), **Manual** (HEMB shows exact steps and the page
to open), **None** (not in the catalog yet).

## Summary

Built 2026-11-20 (the first five steps of the order in section 6):

| Area | Auto | Manual | Still missing |
|---|---|---|---|
| Jellyfin in HA | HA `jellyfin` integration with the admin HEMB creates; Jellyfin first run, API key, libraries | | |
| Music by voice | Wyoming entries, the voice pipeline, MA in HA, Jellyfin and Audiobookshelf in MA, **MA players shared with Assist** (`ha-expose`) | MA's HA player provider (HEMB doesn't hand its HA token to MA); the MA sign-in during the HA flow | spoken test; devices adopted into the pipeline |
| Movies and shows by voice | **"play the movie Up on the living room TV"**, "play the show Bluey season 2 episode 3", "play the next episode", **"carry on with Bluey"**, "what's playing" (`hemb_media.yaml`): turns the TV on and opens its Jellyfin app, or casts | the Jellyfin app installed and signed in on the TV; an area for each TV | a test on real TVs |
| Casting | `hemb devices` / Devices tab adds HA's discovered Cast, DLNA, Sonos and TV cards and shares the players with Assist; "cast the movie Up to the bedroom TV" | TVs that need a PIN or an on-screen OK; help topic `casting` | test on the real home network; enabling MA player providers ([devices.md](devices.md)) |
| Audiobooks | **ABS root user, `HEMB` API key, Audiobooks and Podcasts libraries**; ABS in MA; **"play the audiobook Dune in the kitchen"** | | "resume whatever I was listening to" (MA's last-played order is unreliable for ABS) |
| Recipes, Mealie | install, HEMB token, HA `mealie` integration, **lists and meal-plan calendars shared with Assist**; **"what's for dinner"** | Mealie's own first-run account | |
| Recipes, Tandoor | install | first admin user; **its Home Assistant connector, with exact steps** | |

The phrases are a Home Assistant package, [`home-assistant/packages/hemb_media.yaml`](../home-assistant/packages/hemb_media.yaml):
automations with conversation triggers that find every entity by integration (`integration_entities`), so nothing
in it names a device, and no keys or passwords are in it. It is built into hemb with the other packages:
`hemb voice phrases on`, then `hemb apply` installs it, checks Home Assistant's configuration and reloads
([voice-adopt.md](voice-adopt.md), step 4). That works for a Home Assistant HEMB installed on this machine or on a
paired one; for any other, HEMB needs its config folder shared here.

Tested against Home Assistant 2026.11 in Docker: the movie phrase with a real Jellyfin 12.4 (search and play
sent to the TV's session), the dinner phrase with a calendar, the not-set-up answers for all three. The audiobook
phrase is a single `music_assistant.play_media` call (`media_type: audiobook`) and is untested until Music Assistant
runs here (its image is on ghcr.io, which this test environment can't pull).

**How a screen is picked.** `script.hemb_play_on_screen` looks at every player Home Assistant has, so a TV added on
the Devices tab works without editing anything. It takes the screen named, else one in the room of the speaker that
heard the request, else the only one there is; otherwise it asks. Then the best way that screen offers:

1. **An open Jellyfin app** plays it itself, with subtitles, transcoding and watch history.
2. **A TV whose integration can start apps** (Android TV, LG, Samsung, Sony, Roku, Apple TV, Vizio, Philips): the
   script turns it on, opens Jellyfin and waits up to 30 seconds for the app to show up in Home Assistant. It remembers
   which Jellyfin app belongs to which TV (`sensor.hemb_screens`), because the app often has another name than the TV.
3. **A Chromecast or DLNA screen** gets the file's address from Home Assistant's Jellyfin media source and fetches it
   from Jellyfin directly. Nothing is transcoded, so a file the screen can't play won't start; the address holds
   Jellyfin's key, as with any cast from Home Assistant's Media page.

A show without numbers starts at its first episode, and Jellyfin apps carry on with the episodes after it by
themselves. A cast screen plays the one episode. The script's fields are described, so it can also be shared with an
AI agent (Settings > Voice assistants > Expose), which then uses it for requests in other words.

**Carrying on with a show.** HA's Jellyfin integration doesn't say which episode is next, and Jellyfin's own "next up"
list needs a key in HA and is kept per Jellyfin user, which HA doesn't know for a screen. So `sensor.hemb_shows` remembers
what played instead: for the last 50 shows, the episode and minute reached, looked at every 10 seconds. "Carry on with
Bluey" plays that episode from that minute, or the one after it once 90% was watched; "carry on watching" takes the
show watched last. It holds no keys and survives restarts. Its limits:

- It only knows shows played since the package was installed. For any other show it says so; start it once with its
  season and episode.
- It keeps one place per show for the whole home, not one per person. Whoever watched the show last moves it.
- An episode counts from its first minute. What was watched while Home Assistant was off isn't seen.
- On a Chromecast or DLNA screen, it follows only episodes started by voice.

Tested 2026-12-30 against Home Assistant 2026.12 and a real Jellyfin in Docker, with a stand-in for the TVs' Jellyfin
app (a Jellyfin session that takes play commands) and stand-in Roku, Android TV and DLNA players. Not tried on a real
TV yet.

## 1. Jellyfin

**Auto:** Jellyfin's first run (admin and `HEMB` API key) through its startup API, libraries by API, and HA's
`jellyfin` integration (`home-assistant` need `media-library/jellyfin`, data url/username/password), verified with
an `ha-entry` probe. MA's Jellyfin provider is made by `api-ensure`.

**What HA gives:** a media source (browse Jellyfin in HA's Media panel and send a film or song to any HA media player,
including Cast devices) and a `media_player` per active Jellyfin client session (pause, seek, what's playing).

**Missing:**
- HA's built-in voice intents don't search Jellyfin for video. "Play *film* on the TV" needs a custom sentence plus a
  script that calls `media_player.play_media` with a Jellyfin media id on the TV's player. Music by voice already works
  through MA (section 2), so this is video only.
- The integration logs in as the admin. A dedicated non-admin Jellyfin user for HA would be safer (Settings practice).

**Next step:** a help topic `jellyfin-voice-video` with the sentence and script, and a check that the TV's Jellyfin
or Cast player appears in HA. Shipping the sentence in the Awexa package is a later choice.

## 2. Voice assistants and music by voice

Covered in detail by [voice-setup.md](voice-setup.md). Built: profiles and picker, the wizard Voice step, Wyoming
engines installed and linked (`ha-integration` domain `wyoming`), and the `HEMB voice` pipeline set preferred
through HA's websocket API.

**How "play music" works:** HA 2025.6 and later has a built-in "search and play" intent made for MA: "play Rumours in
the kitchen". It needs the MA integration in HA (HEMB: Auto) and **the MA players exposed to Assist** (Settings >
Voice assistants > Expose). No LLM or blueprint is needed. Shuffle, repeat, stop and grouping are not in the built-in
intent; MA's [voice-support blueprints](https://github.com/music-assistant/voice-support) add them with custom
sentences.

**Manual today:** MA's Home Assistant player provider (so HA speakers, like the Echo, become MA players), and the MA
sign-in page the HA flow opens.

**Missing:**
- Exposing the MA players to Assist (websocket `homeassistant/expose_entity`, to confirm). Without it voice requests
  answer "I can't play that" (already in [awexa-setup.md](awexa-setup.md)).
- Voice items 4 to 6 in voice-setup.md: adopt devices, add speakers as MA players, spoken test.

## 3. Casting (Chromecast, Google/Nest speakers, Cast TVs)

**How it works natively:** HA's `cast` integration finds Cast devices on its own by mDNS and offers them on its
Integrations page; one click adds them as media players. MA plays to Cast devices with its built-in Chromecast player
provider (MA runs on the host network for this, already in its manifest). Jellyfin media reaches a Cast device
through HA's media browser or the Jellyfin app's own cast button.

**HEMB today:** `hemb devices` and the dashboard's Devices tab read HA's Discovered cards and press Configure on them
(Google Cast, DLNA, Sonos, TVs; see [devices.md](devices.md)). `hemb devices --listen` also asks the listed networks
by mDNS and SSDP, to show devices HA can't see. Cast discovery across VLANs needs an mDNS reflector; that is a
network practice, not something HEMB should change.

## 4. Audiobooks (Audiobookshelf)

**How it works natively:** there is no core HA integration for Audiobookshelf (a HACS one only adds sensors). The
supported path is **MA's Audiobookshelf provider**: audiobooks and podcasts become MA media, playable on any MA player,
with progress synced both ways with ABS. HA's `music_assistant.play_media` action takes `media_type: audiobook` and
`podcast`.

**HEMB today:** MA's `audiobooks/http` need has an `api-ensure` link (Auto), but it needs an ABS API key. ABS's first
run (root user, libraries for `/audiobooks` and `/podcasts`) is a manual step, and nothing creates the key, so in
practice the person runs `hemb login audiobookshelf` with a key from Settings > API Keys.

**Missing:**
- Key bootstrap: after the person makes the root user, HEMB could sign in once (`POST /login`) and create an API key
  named HEMB (ABS 2.26 and later), the same pattern as Jellyfin and Mealie. Libraries could be added by API too.
- "Read my book" by voice. The built-in intent isn't documented for audiobooks, and MA's voice-support blueprints
  cover only artist, track, album, playlist and radio. A forum report (Feb 2026) says MA's "last played" order is
  unreliable for ABS; the working approach reads ABS's own "in progress" list and plays that item through MA. Needs a
  test before we ship a sentence.

## 5. Recipes

### Mealie (recommended for HA)

**Auto:** install, first-start sign-in, an API token named HEMB, and HA's `mealie` integration with that token.
**Manual:** Mealie's own first-run account.

**What HA gives** (Mealie 3.2 or later): meal-plan calendars (breakfast, lunch, dinner...), one to-do list per Mealie
shopping list, sensors, and actions `mealie.get_recipe`, `get_recipes`, `get_mealplan`, `import_recipe`,
`set_random_mealplan`, `add_ingredient` and more.

**Missing:**
- Voice: HA's built-in to-do intent already handles "add milk to the shopping list" once the list is exposed to
  Assist. "What's for dinner" and "how do I make *recipe*" need custom sentences calling `mealie.get_mealplan` /
  `mealie.get_recipes`. Reading a whole recipe aloud is long; sending it to a screen is likely better.
- Version guard: the image is unpinned; the HA integration needs Mealie 3.2 or later (to note in the update policy).

### Tandoor

**HEMB today:** install and a manual first user; no connection.

**How it works natively:** no HA integration exists. Tandoor has its own (beta) **Home Assistant connector**: it pushes
shopping-list items to an HA to-do list. Setup: an HA long-lived token, a to-do list in HA (for example a Local
To-do named Shopping), then in Tandoor a Home Assistant connector with URL `http://<ha>:8123/api`, the token, and the
to-do entity id (`todo.shopping`). Meal plans and recipes are not exposed to HA.

**Missing:** a `manual` link for the connector (Tandoor has no login in the manifest yet, so `api-ensure` would need
one first). A dedicated HA user or token for Tandoor is safer than HEMB's own.

## 6. Order (one app at a time)

Each step goes through the existing verbs and help topics; no new wrappers.

1. **Music Assistant + voice**: done. `ha-expose` shares MA's players with Assist; help topic `voice-media`.
2. **Audiobookshelf**: done. First run, API key and libraries by API; audiobook phrase. Left: "resume my book"
   without naming it, after testing on the Echo.
3. **Mealie**: done. Lists and calendars shared with Assist; dinner phrase.
4. **Jellyfin video by voice**: done. Movies, shows, next episode and what's playing, carrying on
   with a show, on any screen HA has. Left: a test on real TVs.
5. **Tandoor**: done as a manual link with exact fields (HEMB has no Tandoor login to automate it with).
6. **Casting**: done. Help topic, pointing at `hemb devices add all` and the Devices tab ([devices.md](devices.md)).

Sections 1 to 5 above describe the state before this work, kept for the reasoning; the summary table is current.

Sources (read 2026-11-19): [MA voice control](https://www.music-assistant.io/integration/voice/),
[MA voice-support](https://github.com/music-assistant/voice-support),
[music_assistant.play_media](https://www.home-assistant.io/actions/music_assistant.play_media/),
[MA Audiobookshelf provider](https://www.music-assistant.io/music-providers/audiobookshelf/),
[Continue audiobook from MA (forum)](https://community.home-assistant.io/t/continue-audiobook-from-music-assistant/940483),
[HA Mealie](https://www.home-assistant.io/integrations/mealie), [Tandoor connectors](https://docs.tandoor.dev/features/connectors),
[hass-audiobookshelf (HACS)](https://github.com/wolffshots/hass-audiobookshelf).
