# Home Assistant integrations: media, voice, casting, audiobooks and recipes

Status of how HEMB ties the home's media and kitchen apps into Home Assistant (HA), checked against the catalog on
2026-11-19. For each area: what HEMB already does by itself, what is a written manual step, what is missing, and how
it should be set up. Rules that apply throughout: HEMB is never in the data path (it only configures the programs and
checks the links), and it uses each program's native HA or Music Assistant (MA) integration, never a wrapper.

Levels used below: **Auto** (HEMB does it through the program's API), **Manual** (HEMB shows exact steps and the page
to open), **None** (not in the catalog yet).

## Summary

| Area | Auto today | Manual today | Missing |
|---|---|---|---|
| Jellyfin in HA | HA `jellyfin` integration with the admin HEMB creates; Jellyfin first run, API key, libraries | | voice phrases for video ("play X on the TV"); check that sessions show up |
| Music by voice | Wyoming STT/TTS/wake entries, the `HEMB voice` pipeline (preferred), MA in HA, Jellyfin in MA | MA's HA player provider; the MA sign-in during the HA flow | exposing MA players to Assist; spoken test; devices adopted into the pipeline |
| Casting | `hemb devices` / Devices tab adds HA's discovered Cast, DLNA, Sonos and TV cards | TVs that need a PIN or an on-screen OK | test on the real home network; enabling MA player providers ([devices.md](devices.md)) |
| Audiobooks | Audiobookshelf in MA (once HEMB has an ABS API key) | ABS first run (root user, libraries) and its API key | ABS key bootstrap; "resume my book" by voice |
| Recipes, Mealie | Mealie install, HEMB token, HA `mealie` integration | Mealie's own first-run account | voice phrases ("what's for dinner", "add milk") |
| Recipes, Tandoor | Install only | First admin user | HA link: Tandoor's own Home Assistant connector (shopping list to an HA to-do) |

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

## 6. Proposed order (one app at a time)

Each step is small and goes through the existing verbs and help topics; no new wrappers.

1. **Music Assistant + voice**: expose MA players to Assist, turn the MA→HA player provider into Auto if MA's API
   allows it, help topic for the built-in "play" phrases. This makes "play music" work end to end.
2. **Audiobookshelf**: API key and libraries by API after the person makes the root user; then test "resume my book"
   on the Echo before writing a sentence.
3. **Mealie**: help topic and optional Awexa sentences for meal plan and shopping list; expose the to-do list.
4. **Jellyfin video by voice**: help topic plus a sentence/script for "play *film* on the TV".
5. **Tandoor**: manual connector step with exact fields.
6. **Casting**: help topic now; discovery and the `cast` flow in roadmap S7.

Sources (read 2026-11-19): [MA voice control](https://www.music-assistant.io/integration/voice/),
[MA voice-support](https://github.com/music-assistant/voice-support),
[music_assistant.play_media](https://www.home-assistant.io/actions/music_assistant.play_media/),
[MA Audiobookshelf provider](https://www.music-assistant.io/music-providers/audiobookshelf/),
[Continue audiobook from MA (forum)](https://community.home-assistant.io/t/continue-audiobook-from-music-assistant/940483),
[HA Mealie](https://www.home-assistant.io/integrations/mealie), [Tandoor connectors](https://docs.tandoor.dev/features/connectors),
[hass-audiobookshelf (HACS)](https://github.com/wolffshots/hass-audiobookshelf).
