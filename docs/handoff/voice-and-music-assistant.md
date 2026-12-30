# Handoff: slow voice, silent Echo, Music Assistant (closed 2026-12-08)

Thread: "Fix slow voice and Music Assistant". All its PRs are merged: #116, #118, #119.
Fixes and their causes are in the runbook, [docs/awexa-setup.md](../awexa-setup.md) (fixed-problems table).

## Where things stand

- Voice works end to end on the Echo Dot (192.168.1.217, ESPHome API port 26053). Most replies start 2-4 s after
  you stop talking: speech-to-text 0.3-0.5 s, the Claude agent 1.2-3 s, the voice 0.6-1.7 s.
- What fixed it: hemb-voice (CT103) has 1536 MB and **no swap**, and pve2 has zram. Home Assistant's internal URL
  is http://192.168.1.240; it still named the old VM, which left the Echo silent. The Echo was restarted once
  because it was stuck.
- The speech bridge container offers 20 Piper voices: the US library (7 women, 11 men) plus Kronk and PDA. The
  `echo-stt` option is `voices=all`.
- Music Assistant (hemb-media, :8095) is linked to Home Assistant. It has Jellyfin and a local Filesystem provider
  on `/media/music`. That folder on the media share is empty.
- Jellyfin is back after hemb-media's disk was grown by 8 GB.
- The agent can see Jellyfin's active-clients sensor, the Music Assistant players, and Radicale's "Home"
  calendar and to-do list. Dead players are hidden from it.
- HEMB now does the same itself: `ha-address` (HA's own URL, in the Echo link), reconfiguring broken
  integrations, `ha-expose` hide patterns, the Radicale calendar, and the Jellyfin and CalDAV exposure.

## Open items (each waits on isaac)

1. **Three voices are missing.** The original setup had 23 and their names weren't recorded. Add them with
   `PIPER_EXTRA` in `catalog/components/echo-stt/compose.voices-all.yaml` once known (LibriTTS-R speakers are a
   guess).
2. **Mealie** needs its first-run setup and an API token, then the HA mealie integration (`hemb login mealie`,
   then apply).
3. **Audiobookshelf** needs an API key for Music Assistant (`hemb login audiobookshelf`, then apply).
4. **Music:** where isaac's music lives. The share's Music folder is empty.
5. isaac asked that voice fixes be made directly, not through HEMB, for now.

## Worth doing later

- HEMB fails an HA login every 5 minutes from CT200 (`/api/` with a bad or missing token; seen since 2026-12-07).
  It could get HEMB IP-banned if HA's ban is on.
- HEMB can't rename an entity (e.g. "hemb-media Active clients" to "Jellyfin active clients", done by hand).
- Guest disk sizing ignores container image sizes and Jellyfin's 2 GiB free-space rule.
- The bridge's warm-up fix (#118) reaches the live container only when the image is rebuilt from main and pulled.
- HEMB can't write HA packages to a Home Assistant on another machine.
- Diagnostics: per-stage timings come from HA's websocket `assist_pipeline/pipeline_debug/list|get` (run a script
  inside the HA container, ws at 127.0.0.1:80). Test the speaker with `assist_satellite.announce`.
