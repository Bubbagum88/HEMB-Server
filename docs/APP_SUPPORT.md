# App support tracker

How fully HEMB handles each program in the catalog, in five areas, so it's clear where work pays off. Each
program gets a level from 0 to 3 per area. The table, totals, per-program gaps and the computed order below are
**generated from the manifests** in `catalog/components/` by `catalog/support.go`, and `go test ./catalog`
fails when they're out of date, so this page always says what the code does today. After changing a manifest:

```bash
go test ./catalog -run TestSupportDoc -update
```

Only the part above the generated marker is written by hand. Programs are grouped by tier (the role they play:
platform, hub, service, acquisition, utility, device), and the connection templates have their own table; both
are explained in [APP_STANDARD.md](APP_STANDARD.md), the standard every app is brought up to.

## What the levels mean

| Area | 0 | 1 | 2 | 3 |
|---|---|---|---|---|
| **Setup** | HEMB doesn't install it (connects only) | installs it; the person does the first run (account, folders) | installs it with a starting config; some first-run steps are still the person's | installs it ready to use |
| **Settings** (features and interface) | nothing known | HEMB knows its settings page | HEMB changes install choices itself (`hemb options`) or walks the person through settings (help topics) | HEMB changes settings in the running program through its API |
| **API** (backend) | nothing | HEMB checks it's up | `hemb scan` recognizes it, so HEMB can find and adopt an existing one | HEMB can sign in to its API (`hemb login`), or its protocol needs no login (Wyoming, ESPHome) |
| **Removal** (takedown and cleanup) | | the person stops HEMB's Compose project `hemb-<id>` by hand | HEMB removes it and keeps the data | HEMB removes it and its links in other programs, and asks about the data |
| **Integration** (with other programs) | no connections | connections exist, all made by hand from HEMB's instructions | HEMB makes some | HEMB makes all of them |

Removal is "n/a" for programs HEMB doesn't install. A connection counts for both programs in it: Sonarr using
qBittorrent shows up under both. Score is the sum of the levels over the areas that apply.

How the levels are read from a manifest: a `manual` install step without `when` means the first run is by hand;
a `template` step is a starting config; `options` and `help` entries are settings HEMB can change or explain;
`login` is API sign-in; a need's `link` steps made only of `ha-integration`, `http`, `run` or `template` are
connections HEMB makes. Home Assistant is the one program HEMB signs in to without a manifest `login` (the
long-lived token in `hemb.json`); `signsInOtherwise` in `catalog/support.go` lists it.

## What the numbers say (November 2026)

- **Only Home Assistant reaches level 3 in Settings**: HEMB adds integrations to it through its config flows,
  but never changes a setting inside any other running program, and no manifest uses the `http` verb. Every
  connection HEMB makes today goes through Home Assistant (`ha-integration`). Everything else between apps (download clients, Prowlarr, Seerr, libraries,
  rescans) is a `manual` step.
- **Removal is level 1 everywhere**: there's no remove command. The app install and cleanup design is being
  written separately; this page will move when it lands.
- **Setup is mostly level 1**: most installs end with "open it and create the admin account, add libraries".
  Much of that has an API or environment variable already (the *arr apps take `<APP>__AUTH__APIKEY` before
  first start; Jellyfin has a startup API; libraries and download clients are API calls), researched in
  [research/app-operations-2026-11-16.md](research/app-operations-2026-11-16.md) sections 2 and 3.
- **API sign-in exists for 12 programs, but nothing uses it yet beyond checking the key.** That's the base the
  next step builds on.

Things this page can't see from the manifests, and that each app's turn should also cover: default passwords
that ship with an image (Calibre-Web, gonic, Grocy, Mealie, Owncast, Deluge say "change it right away"), update
risk (every image is `:latest`; Jellyfin, Nextcloud, Immich and Postgres have one-way upgrades), and whether the
manual instructions are still right for the current version.

## Where to focus, one app at a time

The one change that lifts the most apps is the generic `api-ensure` verb from the research (section 3.3): make
sure a named object exists in an app through its own API, described in the manifest, not a wrapper per app.
Built once while doing the first *arr app, it then turns most manual connections into automatic ones.

Suggested order, each app done fully (setup, settings, API, links, variations) before the next:

1. **Jellyfin**: the center of the media preset. Automate the startup wizard and libraries
   (`/Library/VirtualFolders`), keep GPU variations, add its API key.
2. **qBittorrent**: every *arr app uses it. First password is printed in its log; set categories and the save
   path through its API.
3. **Sonarr**: first *arr. Pre-set its API key by environment, root folder, download client and the Jellyfin
   rescan connection. This is where `api-ensure` gets built.
4. **Radarr**, then **Prowlarr** (Settings > Apps links for every *arr) and **Lidarr**: the same pattern again.
5. **Jellyseerr**: sign-in through Jellyfin, then Sonarr and Radarr.
6. **Home Assistant**: already the most automatic; add `verify` to the links that lack it and cover HAOS vs HA
   Container.
7. **Immich**, **Nextcloud**, **Backrest**: the family and backup apps, where update risk and data matter most.
8. Then down the computed order below.

Readarr was retired upstream in June 2025; HEMB only checks an existing install and it shouldn't get more work.

<!-- generated by go test ./catalog -run TestSupportDoc -update: don't edit below -->

58 programs in the catalog, 46 of them installed by HEMB. 74 connections between programs: 30 made by HEMB, 44 by hand, 0 with no link steps.

| Area | Level 0 | Level 1 | Level 2 | Level 3 |
|---|---|---|---|---|
| Setup | 12 | 37 | 0 | 9 |
| Settings | 0 | 26 | 30 | 2 |
| API | 1 | 0 | 39 | 18 |
| Removal | 0 | 46 | 0 | 0 |
| Integration | 17 | 11 | 14 | 16 |

## Every program, by tier

### Platform

What everything else runs on: a hypervisor, a NAS system, Home Assistant OS. None in the catalog yet.

### Hub

Ties the other programs together: Home Assistant, the MQTT broker, Music Assistant.

| Program | Category | Setup | Settings | API | Removal | Integration | Score |
|---|---|---|---|---|---|---|---|
| Home Assistant (`home-assistant`) | hub | 0 · connect only | 3 · 7 help topics, API | 3 · signs in (long-lived token in hemb.json) | n/a | 2 · 30 of 31 auto | 8/12 |
| Mosquitto (MQTT broker) (`mosquitto`) | hub | 0 · connect only; install steps written out | 1 · settings page | 2 · recognized by scan | n/a | 3 · 1 of 1 auto | 6/12 |
| Music Assistant (`music-assistant`) | media | 3 · ready to use | 1 · settings page | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 2 · 1 of 9 auto | 9/15 |
| Snapcast (`snapcast`) | music | 0 · connect only | 1 · settings page | 2 · recognized by scan | n/a | 2 · 1 of 2 auto | 5/12 |

### Service

A program people use directly: media servers, photos, files, recipes, voice services.

| Program | Category | Setup | Settings | API | Removal | Integration | Score |
|---|---|---|---|---|---|---|---|
| Audiobookshelf (`audiobookshelf`) | books | 1 · first run by hand | 2 · 2 options | 3 · signs in (Authorization) | 1 · by hand | 1 · 0 of 1 auto | 8/15 |
| Calibre-Web (`calibre-web`) | books | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 0 · none | 6/15 |
| Kavita (`kavita`) | books | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 0 · none | 6/15 |
| Komga (`komga`) | books | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 0 · none | 6/15 |
| Nextcloud (`nextcloud`) | files | 1 · first run by hand | 2 · 4 options | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 9/15 |
| Grocy (`grocy`) | home | 1 · first run by hand | 1 · settings page | 2 · recognized by scan | 1 · by hand | 0 · none | 5/15 |
| Mealie (`mealie`) | home | 1 · first run by hand | 1 · settings page | 3 · signs in (Authorization) | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 9/15 |
| Radicale (`radicale`) | home | 3 · ready to use | 2 · 2 options | 2 · recognized by scan | 1 · by hand; leaves config file, 1 HA entry | 3 · 1 of 1 auto | 11/15 |
| Syncthing (`syncthing`) | home | 3 · ready to use | 1 · settings page | 2 · recognized by scan | 1 · by hand | 0 · none | 7/15 |
| Tandoor Recipes (`tandoor`) | home | 1 · first run by hand | 2 · 2 options | 2 · recognized by scan | 1 · by hand | 0 · none | 6/15 |
| Emby (`emby`) | media | 1 · first run by hand | 2 · 1 option | 3 · signs in (X-Emby-Token) | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 10/15 |
| Gerbera (`gerbera`) | media | 1 · first run by hand | 1 · settings page | 2 · recognized by scan | 1 · by hand | 0 · none | 5/15 |
| Jellyfin (`jellyfin`) | media | 1 · first run by hand | 2 · 1 option, 3 help topics | 3 · signs in (Authorization) | 1 · by hand; leaves 1 HA entry | 2 · 1 of 6 auto | 9/15 |
| ReadyMedia (MiniDLNA) (`minidlna`) | media | 0 · connect only | 1 · settings page | 2 · recognized by scan | n/a | 0 · none | 3/12 |
| Owncast (`owncast`) | media | 1 · first run by hand | 1 · settings page | 2 · recognized by scan | 1 · by hand | 0 · none | 5/15 |
| Plex Media Server (`plex`) | media | 1 · first run by hand | 2 · 2 options, 3 help topics | 3 · signs in (X-Plex-Token) | 1 · by hand; leaves 1 HA entry | 2 · 1 of 6 auto | 9/15 |
| gonic (`gonic`) | music | 1 · first run by hand | 2 · 2 options | 2 · recognized by scan | 1 · by hand | 1 · 0 of 1 auto | 7/15 |
| Lyrion Music Server (`lyrion`) | music | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 2 · 1 of 2 auto | 8/15 |
| Navidrome (`navidrome`) | music | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 1 · 0 of 1 auto | 7/15 |
| Immich (`immich`) | photos | 1 · first run by hand | 2 · 3 options | 3 · signs in (x-api-key) | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 10/15 |
| PhotoPrism (`photoprism`) | photos | 1 · first run by hand | 2 · 4 options | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 9/15 |
| ErsatzTV (`ersatztv`) | tv | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 1 · 0 of 2 auto | 7/15 |
| Tunarr (`tunarr`) | tv | 0 · connect only | 1 · settings page | 2 · recognized by scan | n/a | 1 · 0 of 2 auto | 4/12 |
| Tvheadend (`tvheadend`) | tv | 1 · first run by hand | 2 · 2 options | 2 · recognized by scan | 1 · by hand | 0 · none | 6/15 |
| Echo speech bridge (`echo-stt`) | voice | 0 · connect only; install steps written out | 2 · 3 help topics | 3 · own protocol, no login | n/a | 3 · 2 of 2 auto | 8/12 |
| openWakeWord (`wyoming-openwakeword`) | voice | 3 · ready to use | 2 · 1 help topic | 3 · own protocol, no login | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 12/15 |
| Piper (`wyoming-piper`) | voice | 3 · ready to use | 2 · 1 option, 2 help topics | 3 · own protocol, no login | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 12/15 |
| Whisper (`wyoming-whisper`) | voice | 3 · ready to use | 2 · 2 options, 3 help topics | 3 · own protocol, no login | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 12/15 |

### Acquisition

Fetches media for the services: download clients, the *arr apps, request apps.

| Program | Category | Setup | Settings | API | Removal | Integration | Score |
|---|---|---|---|---|---|---|---|
| Bazarr (`bazarr`) | automation | 1 · first run by hand | 1 · settings page | 2 · recognized by scan | 1 · by hand | 1 · 0 of 2 auto | 6/15 |
| Jellyseerr / Seerr (`jellyseerr`) | automation | 1 · first run by hand | 1 · settings page | 3 · signs in (X-Api-Key) | 1 · by hand | 1 · 0 of 4 auto | 7/15 |
| Lidarr (`lidarr`) | automation | 1 · first run by hand | 1 · settings page | 3 · signs in (X-Api-Key) | 1 · by hand | 1 · 0 of 6 auto | 7/15 |
| Ombi (`ombi`) | automation | 1 · first run by hand | 1 · settings page | 2 · recognized by scan | 1 · by hand | 0 · none | 5/15 |
| Prowlarr (`prowlarr`) | automation | 1 · first run by hand | 1 · settings page | 3 · signs in (X-Api-Key) | 1 · by hand | 1 · 0 of 4 auto | 7/15 |
| Radarr (`radarr`) | automation | 1 · first run by hand | 1 · settings page | 3 · signs in (X-Api-Key) | 1 · by hand; leaves 1 HA entry | 2 · 1 of 9 auto | 8/15 |
| Readarr (`readarr`) | automation | 0 · connect only | 1 · settings page | 3 · signs in (X-Api-Key) | n/a | 1 · 0 of 6 auto | 5/12 |
| Sonarr (`sonarr`) | automation | 1 · first run by hand | 1 · settings page | 3 · signs in (X-Api-Key) | 1 · by hand; leaves 1 HA entry | 2 · 1 of 9 auto | 8/15 |
| Deluge (`deluge`) | downloads | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 1 · 0 of 4 auto | 7/15 |
| NZBGet (`nzbget`) | downloads | 1 · first run by hand | 2 · 2 options | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 2 · 1 of 5 auto | 8/15 |
| qBittorrent (`qbittorrent`) | downloads | 1 · first run by hand | 2 · 4 options | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 2 · 1 of 5 auto | 8/15 |
| SABnzbd (`sabnzbd`) | downloads | 1 · first run by hand | 1 · settings page | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 2 · 1 of 5 auto | 7/15 |
| Transmission (`transmission`) | downloads | 1 · first run by hand | 1 · settings page | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 2 · 1 of 5 auto | 7/15 |

### Utility

Helps around the others: statistics, transcoding, backups, system monitoring.

| Program | Category | Setup | Settings | API | Removal | Integration | Score |
|---|---|---|---|---|---|---|---|
| Jellystat (`jellystat`) | automation | 1 · first run by hand | 2 · 2 options | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 2 · 1 of 2 auto | 8/15 |
| Tautulli (`tautulli`) | automation | 1 · first run by hand | 1 · settings page | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 2 · 1 of 2 auto | 7/15 |
| Tdarr (`tdarr`) | automation | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 0 · none | 6/15 |
| Unmanic (`unmanic`) | automation | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 0 · none | 6/15 |
| Backrest (`backrest`) | backup | 3 · ready to use | 2 · 7 options | 2 · recognized by scan | 1 · by hand; leaves config file | 0 · none | 8/15 |
| Duplicati (`duplicati`) | backup | 1 · first run by hand | 2 · 3 options | 2 · recognized by scan | 1 · by hand | 0 · none | 6/15 |
| Diun (`diun`) | system | 3 · ready to use | 2 · 5 options | 0 | 1 · by hand | 0 · none | 6/15 |
| Glances (`glances`) | system | 3 · ready to use | 1 · settings page | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 10/15 |

### Device

A player or speaker in a room: a voice satellite, Kodi, MPD.

| Program | Category | Setup | Settings | API | Removal | Integration | Score |
|---|---|---|---|---|---|---|---|
| Rooted Echo Dot (`echo-dot`) | device | 0 · connect only | 3 · 1 help topic, API | 3 · own protocol, no login | n/a | 3 · 1 of 1 auto | 9/12 |
| Kodi (`kodi`) | media | 0 · connect only | 1 · settings page | 2 · recognized by scan | n/a | 3 · 1 of 1 auto | 6/12 |
| Mopidy (`mopidy`) | music | 0 · connect only | 1 · settings page | 2 · recognized by scan | n/a | 0 · none | 3/12 |
| MPD (`mpd`) | music | 0 · connect only | 1 · settings page | 2 · recognized by scan | n/a | 3 · 1 of 1 auto | 6/12 |
| OwnTone (`owntone`) | music | 0 · connect only | 1 · settings page | 2 · recognized by scan | n/a | 3 · 1 of 1 auto | 6/12 |

## Connection templates

One template per type of connection (catalog/connections/), covering every pair of programs it fits. Connections not listed here are written out in the consumer's own manifest.

| Template | Consumer → provider | Routes | Made by |
|---|---|---|---|
| Download client in an *arr app (`arr-download-client`) | acquisition → acquisition | 20 | hand |
| *arr app in Prowlarr (`prowlarr-arr-app`) | acquisition → acquisition | 4 | hand |

## Worklist order

Programs that most others depend on come first (connections, either side), then the lowest score. This is the computed order; the hand-written order above it wins where they differ.

1. [Home Assistant](#home-assistant): 8/12, 31 connections
2. [Radarr](#radarr): 8/15, 9 connections
3. [Sonarr](#sonarr): 8/15, 9 connections
4. [Music Assistant](#music-assistant): 9/15, 9 connections
5. [Readarr](#readarr): 5/12, 6 connections
6. [Lidarr](#lidarr): 7/15, 6 connections
7. [Jellyfin](#jellyfin): 9/15, 6 connections
8. [Plex Media Server](#plex): 9/15, 6 connections
9. [SABnzbd](#sabnzbd): 7/15, 5 connections
10. [Transmission](#transmission): 7/15, 5 connections
11. [NZBGet](#nzbget): 8/15, 5 connections
12. [qBittorrent](#qbittorrent): 8/15, 5 connections
13. [Jellyseerr / Seerr](#jellyseerr): 7/15, 4 connections
14. [Prowlarr](#prowlarr): 7/15, 4 connections
15. [Deluge](#deluge): 7/15, 4 connections
16. [Tunarr](#tunarr): 4/12, 2 connections
17. [Bazarr](#bazarr): 6/15, 2 connections
18. [Snapcast](#snapcast): 5/12, 2 connections
19. [ErsatzTV](#ersatztv): 7/15, 2 connections
20. [Tautulli](#tautulli): 7/15, 2 connections
21. [Lyrion Music Server](#lyrion): 8/15, 2 connections
22. [Jellystat](#jellystat): 8/15, 2 connections
23. [Echo speech bridge](#echo-stt): 8/12, 2 connections
24. [gonic](#gonic): 7/15, 1 connection
25. [Navidrome](#navidrome): 7/15, 1 connection
26. [Mosquitto (MQTT broker)](#mosquitto): 6/12, 1 connection
27. [Kodi](#kodi): 6/12, 1 connection
28. [MPD](#mpd): 6/12, 1 connection
29. [OwnTone](#owntone): 6/12, 1 connection
30. [Audiobookshelf](#audiobookshelf): 8/15, 1 connection
31. [Nextcloud](#nextcloud): 9/15, 1 connection
32. [Mealie](#mealie): 9/15, 1 connection
33. [PhotoPrism](#photoprism): 9/15, 1 connection
34. [Emby](#emby): 10/15, 1 connection
35. [Immich](#immich): 10/15, 1 connection
36. [Glances](#glances): 10/15, 1 connection
37. [Radicale](#radicale): 11/15, 1 connection
38. [Rooted Echo Dot](#echo-dot): 9/12, 1 connection
39. [openWakeWord](#wyoming-openwakeword): 12/15, 1 connection
40. [Piper](#wyoming-piper): 12/15, 1 connection
41. [Whisper](#wyoming-whisper): 12/15, 1 connection
42. [ReadyMedia (MiniDLNA)](#minidlna): 3/12, 0 connections
43. [Mopidy](#mopidy): 3/12, 0 connections
44. [Grocy](#grocy): 5/15, 0 connections
45. [Gerbera](#gerbera): 5/15, 0 connections
46. [Owncast](#owncast): 5/15, 0 connections
47. [Ombi](#ombi): 5/15, 0 connections
48. [Calibre-Web](#calibre-web): 6/15, 0 connections
49. [Kavita](#kavita): 6/15, 0 connections
50. [Komga](#komga): 6/15, 0 connections
51. [Tandoor Recipes](#tandoor): 6/15, 0 connections
52. [Tvheadend](#tvheadend): 6/15, 0 connections
53. [Tdarr](#tdarr): 6/15, 0 connections
54. [Unmanic](#unmanic): 6/15, 0 connections
55. [Duplicati](#duplicati): 6/15, 0 connections
56. [Diun](#diun): 6/15, 0 connections
57. [Syncthing](#syncthing): 7/15, 0 connections
58. [Backrest](#backrest): 8/15, 0 connections

## Per program: gaps and variations

Each program's gaps (what stands between it and level 3 in each area) and the ways it can be set up. Variations are the same four for every program: installed by HEMB in Docker (with its hardware and add-on choices), an existing Compose stack HEMB adopts, an existing install somewhere else (another machine, a NAS, a native install) that HEMB connects to by address, and a native install by HEMB, which no program has yet.

### Home Assistant

<a id="home-assistant"></a>`home-assistant` · hub · hub · The hub everything connects to: voice assistant pipelines, devices, automations, dashboards

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.
- Integration: used by `music-assistant` (voice-hub/http): connection made by hand.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; HEMB signs in with its token.
- Native install by HEMB: no.

### Mosquitto (MQTT broker)

<a id="mosquitto"></a>`mosquitto` · hub · hub · The message broker devices and add-ons use to talk to Home Assistant

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.
- Settings: no install options or help topics yet.
- API: HEMB checks it but can't sign in.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Music Assistant

<a id="music-assistant"></a>`music-assistant` · hub · media · Play music, radio and podcasts by voice on any speaker, including the Echo

Gaps:
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: uses `jellyfin` (media-library/jellyfin): connection made by hand.
- Integration: uses `home-assistant` (voice-hub/http): connection made by hand.
- Integration: uses `gonic` (music-library/subsonic): connection made by hand.
- Integration: uses `navidrome` (music-library/subsonic): connection made by hand.
- Integration: uses `plex` (media-library/plex): connection made by hand.
- Integration: uses `lyrion` (music-library/lms): connection made by hand.
- Integration: uses `snapcast` (player-hub/snapcast): connection made by hand.
- Integration: uses `audiobookshelf` (audiobooks/http): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Snapcast

<a id="snapcast"></a>`snapcast` · hub · music · Plays the same audio in sync on speakers all over the house

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Integration: used by `music-assistant` (player-hub/snapcast): connection made by hand.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Audiobookshelf

<a id="audiobookshelf"></a>`audiobookshelf` · service · books · Audiobook and podcast server with phone apps that remember your place

Gaps:
- Setup: first run by hand: "Open Audiobookshelf, create the root user, and add libraries for /audiobooks and /podcasts."
- Settings: HEMB doesn't change settings in the running program yet.
- Removal: by hand (no remove command yet).
- Integration: used by `music-assistant` (audiobooks/http): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Calibre-Web

<a id="calibre-web"></a>`calibre-web` · service · books · Web reader and library for an existing Calibre e-book collection

Gaps:
- Setup: first run by hand: "Open Calibre-Web, log in as admin / admin123 and change that password right away."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Kavita

<a id="kavita"></a>`kavita` · service · books · Reading server for books, comics and manga, with OPDS for e-reader apps

Gaps:
- Setup: first run by hand: "Open Kavita, create the admin account, and add a library for /books."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Komga

<a id="komga"></a>`komga` · service · books · Comics and manga server with OPDS and Tachiyomi/Mihon support

Gaps:
- Setup: first run by hand: "Open Komga, create the admin account, and add a library for /data."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Nextcloud

<a id="nextcloud"></a>`nextcloud` · service · files · Files, photos, calendar and contacts in one self-hosted cloud

Gaps:
- Setup: first run by hand: "Open Nextcloud and log in as {admin_user}."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves 1 HA entry (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Grocy

<a id="grocy"></a>`grocy` · service · home · Groceries, pantry stock, chores and meal plans

Gaps:
- Setup: first run by hand: "Open Grocy and log in as admin / admin, then change the password right away (top right > user settings)."
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Mealie

<a id="mealie"></a>`mealie` · service · home · Recipes (import from any website), meal plans and a shopping list

Gaps:
- Setup: first run by hand: "Open Mealie and sign in with changeme@example.com / MyPassword, then change that password right away."
- Settings: no install options or help topics yet.
- Removal: by hand; leaves 1 HA entry (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Radicale

<a id="radicale"></a>`radicale` · service · home · Shared calendars and contacts for phones, computers and Home Assistant (CalDAV)

Gaps:
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves config file, 1 HA entry (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Syncthing

<a id="syncthing"></a>`syncthing` · service · home · Keeps phone photos and videos copied into the media library automatically

Gaps:
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Tandoor Recipes

<a id="tandoor"></a>`tandoor` · service · home · Recipe manager, meal planner and shopping list

Gaps:
- Setup: first run by hand: "Open Tandoor and create the first (admin) user."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Emby

<a id="emby"></a>`emby` · service · media · Media server for movies, TV, music and photos (Jellyfin's commercial ancestor)

Gaps:
- Setup: first run by hand: "Open Emby, create your account, and add libraries from /data/media (movies, tv, music)."
- Settings: HEMB doesn't change settings in the running program yet.
- Removal: by hand; leaves 1 HA entry (no remove command yet).

Variations:
- Docker, installed by HEMB: yes; extra compose files for gpu (intel-amd, nvidia).
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Gerbera

<a id="gerbera"></a>`gerbera` · service · media · Full-featured UPnP/DLNA media server

Gaps:
- Setup: first run by hand: "Open Gerbera's page; TVs and consoles on the network should now list it as a media server."
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Jellyfin

<a id="jellyfin"></a>`jellyfin` · service · media · Your movies, TV, music, home videos and photos, streamed to any device

Gaps:
- Setup: first run by hand: "Open Jellyfin, create your admin account, and add libraries for /data/media/movies, /data/media/tv, /data/media/music and /data/media/photos (your {media_dir}; every program HEMB installs sees it at /data/media, so Sonarr and Radarr can ask Jellyfin to rescan a folder by its path)."
- Settings: HEMB doesn't change settings in the running program yet.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: used by `ersatztv` (media-library/jellyfin): connection made by hand.
- Integration: used by `jellyseerr` (media-library/jellyfin): connection made by hand.
- Integration: used by `jellystat` (media-library/jellyfin): connection made by hand.
- Integration: used by `music-assistant` (media-library/jellyfin): connection made by hand.
- Integration: used by `tunarr` (media-library/jellyfin): connection made by hand.

Variations:
- Docker, installed by HEMB: yes; extra compose files for gpu (intel-amd, nvidia).
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### ReadyMedia (MiniDLNA)

<a id="minidlna"></a>`minidlna` · service · media · Simple DLNA server so TVs and consoles can play files over the network

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Owncast

<a id="owncast"></a>`owncast` · service · media · Your own live-streaming server (self-hosted Twitch)

Gaps:
- Setup: first run by hand: "Open the admin page and log in as admin / abc123."
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Plex Media Server

<a id="plex"></a>`plex` · service · media · Media server for movies, TV, music and photos, with apps on every TV

Gaps:
- Setup: first run by hand: "Open Plex, sign in, name the server, and add libraries from /data/media (movies, tv, music)."
- Settings: HEMB doesn't change settings in the running program yet.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: used by `ersatztv` (media-library/plex): connection made by hand.
- Integration: used by `jellyseerr` (media-library/plex): connection made by hand.
- Integration: used by `music-assistant` (media-library/plex): connection made by hand.
- Integration: used by `tautulli` (media-library/plex): connection made by hand.
- Integration: used by `tunarr` (media-library/plex): connection made by hand.

Variations:
- Docker, installed by HEMB: yes; extra compose files for gpu (intel-amd, nvidia).
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### gonic

<a id="gonic"></a>`gonic` · service · music · Lightweight Subsonic-compatible music server

Gaps:
- Setup: first run by hand: "Open gonic and log in as admin / admin, then change that password right away."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).
- Integration: used by `music-assistant` (music-library/subsonic): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Lyrion Music Server

<a id="lyrion"></a>`lyrion` · service · music · Squeezebox music server (formerly Logitech Media Server) for multi-room players

Gaps:
- Setup: first run by hand: "Open Lyrion's setup wizard: music folder /music, playlists /playlist."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: used by `music-assistant` (music-library/lms): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Navidrome

<a id="navidrome"></a>`navidrome` · service · music · Music server with the Subsonic API, so dozens of phone and desktop apps can play your library

Gaps:
- Setup: first run by hand: "Open Navidrome and create the admin account."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).
- Integration: used by `music-assistant` (music-library/subsonic): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Immich

<a id="immich"></a>`immich` · service · photos · Photo and video backup from phones, with face and search features (self-hosted Google Photos)

Gaps:
- Setup: first run by hand: "Open Immich and create the admin account, then install the Immich app on your phones and turn on backup."
- Settings: HEMB doesn't change settings in the running program yet.
- Removal: by hand; leaves 1 HA entry (no remove command yet).

Variations:
- Docker, installed by HEMB: yes; extra compose files for machine_learning (true).
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### PhotoPrism

<a id="photoprism"></a>`photoprism` · service · photos · Photo library with automatic tagging, places and faces

Gaps:
- Setup: first run by hand: "Open PhotoPrism, log in as admin with the password you set, and start indexing under Library > Index."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves 1 HA entry (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### ErsatzTV

<a id="ersatztv"></a>`ersatztv` · service · tv · Turns your library into scheduled 24/7 live TV channels

Gaps:
- Setup: first run by hand: "Open ErsatzTV, add a media source (Jellyfin, Plex, or local folders under /data/media), then build channels."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).
- Integration: uses `jellyfin` (media-library/jellyfin): connection made by hand.
- Integration: uses `plex` (media-library/plex): connection made by hand.

Variations:
- Docker, installed by HEMB: yes; extra compose files for gpu (intel-amd, nvidia).
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Tunarr

<a id="tunarr"></a>`tunarr` · service · tv · Live TV channels from your Jellyfin, Plex or Emby library (successor to dizqueTV)

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Integration: uses `jellyfin` (media-library/jellyfin): connection made by hand.
- Integration: uses `plex` (media-library/plex): connection made by hand.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Tvheadend

<a id="tvheadend"></a>`tvheadend` · service · tv · TV tuner server and DVR for antenna, cable, satellite and IPTV

Gaps:
- Setup: first run by hand: "Open Tvheadend's setup wizard: pick your tuner or IPTV network, scan for channels, and map them."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).

Variations:
- Docker, installed by HEMB: yes; extra compose files for tuner (true).
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Echo speech bridge

<a id="echo-stt"></a>`echo-stt` · service · voice · Local speech-to-text (Parakeet) and voices (Piper, Kokoro) in one Wyoming service, tuned for old CPUs

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.
- Settings: HEMB doesn't change settings in the running program yet.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### openWakeWord

<a id="wyoming-openwakeword"></a>`wyoming-openwakeword` · service · voice · Local wake word detection ("okay nabu", "hey jarvis" and custom words)

Gaps:
- Settings: HEMB doesn't change settings in the running program yet.
- Removal: by hand; leaves 1 HA entry (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Piper

<a id="wyoming-piper"></a>`wyoming-piper` · service · voice · Fast local voices (text-to-speech), many languages and voices

Gaps:
- Settings: HEMB doesn't change settings in the running program yet.
- Removal: by hand; leaves 1 HA entry (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Whisper

<a id="wyoming-whisper"></a>`wyoming-whisper` · service · voice · Accurate local speech-to-text (faster-whisper)

Gaps:
- Settings: HEMB doesn't change settings in the running program yet.
- Removal: by hand; leaves 1 HA entry (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Bazarr

<a id="bazarr"></a>`bazarr` · acquisition · automation · Downloads subtitles for what Sonarr and Radarr manage

Gaps:
- Setup: first run by hand: "Open Bazarr, set a login (Settings > General > Authentication), then Settings > Sonarr and Settings > Radarr: connect them, then pick subtitle languages and providers."
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).
- Integration: uses `sonarr` (tv-manager/arr): connection made by hand.
- Integration: uses `radarr` (movie-manager/arr): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Jellyseerr / Seerr

<a id="jellyseerr"></a>`jellyseerr` · acquisition · automation · Lets the household request movies and shows; sends them to Sonarr and Radarr

Gaps:
- Setup: first run by hand: "Open Seerr, sign in with your Jellyfin or Plex admin account, then add Sonarr and Radarr under Settings > Services."
- Settings: no install options or help topics yet.
- Removal: by hand (no remove command yet).
- Integration: uses `jellyfin` (media-library/jellyfin): connection made by hand.
- Integration: uses `plex` (media-library/plex): connection made by hand.
- Integration: uses `sonarr` (tv-manager/arr): connection made by hand.
- Integration: uses `radarr` (movie-manager/arr): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Lidarr

<a id="lidarr"></a>`lidarr` · acquisition · automation · Finds, downloads and sorts music

Gaps:
- Setup: first run by hand: "Open Lidarr, set a login (Settings > General > Authentication), then Settings > Media Management > Root Folders: add /data/media/music."
- Settings: no install options or help topics yet.
- Removal: by hand (no remove command yet).
- Integration: uses `qbittorrent` (download-client/qbittorrent): connection made by hand.
- Integration: uses `transmission` (download-client/transmission): connection made by hand.
- Integration: uses `deluge` (download-client/deluge): connection made by hand.
- Integration: uses `sabnzbd` (download-client/sabnzbd): connection made by hand.
- Integration: uses `nzbget` (download-client/nzbget): connection made by hand.
- Integration: uses `prowlarr` (indexers/arr): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Ombi

<a id="ombi"></a>`ombi` · acquisition · automation · Media requests for Plex, Emby and Jellyfin households

Gaps:
- Setup: first run by hand: "Open Ombi's wizard and connect your media server, then Sonarr and Radarr."
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Prowlarr

<a id="prowlarr"></a>`prowlarr` · acquisition · automation · One place to manage indexers for Sonarr, Radarr, Lidarr and Readarr

Gaps:
- Setup: first run by hand: "Open Prowlarr, set a login (Settings > General > Authentication), then Settings > Apps: add Sonarr, Radarr and Lidarr (their API keys are under Settings > General in each)."
- Settings: no install options or help topics yet.
- Removal: by hand (no remove command yet).
- Integration: used by `lidarr` (indexers/arr): connection made by hand.
- Integration: used by `radarr` (indexers/arr): connection made by hand.
- Integration: used by `readarr` (indexers/arr): connection made by hand.
- Integration: used by `sonarr` (indexers/arr): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Radarr

<a id="radarr"></a>`radarr` · acquisition · automation · Finds, downloads, renames and sorts movies

Gaps:
- Setup: first run by hand: "Open Radarr, set a login (Settings > General > Authentication), then Settings > Media Management > Root Folders: add /data/media/movies."
- Settings: no install options or help topics yet.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: used by `bazarr` (movie-manager/arr): connection made by hand.
- Integration: used by `jellyseerr` (movie-manager/arr): connection made by hand.
- Integration: uses `qbittorrent` (download-client/qbittorrent): connection made by hand.
- Integration: uses `transmission` (download-client/transmission): connection made by hand.
- Integration: uses `deluge` (download-client/deluge): connection made by hand.
- Integration: uses `sabnzbd` (download-client/sabnzbd): connection made by hand.
- Integration: uses `nzbget` (download-client/nzbget): connection made by hand.
- Integration: uses `prowlarr` (indexers/arr): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Readarr

<a id="readarr"></a>`readarr` · acquisition · automation · Finds, downloads and sorts books and audiobooks (retired by its developers in June 2025)

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.
- Settings: no install options or help topics yet.
- Integration: uses `qbittorrent` (download-client/qbittorrent): connection made by hand.
- Integration: uses `transmission` (download-client/transmission): connection made by hand.
- Integration: uses `deluge` (download-client/deluge): connection made by hand.
- Integration: uses `sabnzbd` (download-client/sabnzbd): connection made by hand.
- Integration: uses `nzbget` (download-client/nzbget): connection made by hand.
- Integration: uses `prowlarr` (indexers/arr): connection made by hand.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Sonarr

<a id="sonarr"></a>`sonarr` · acquisition · automation · Finds, downloads, renames and sorts TV shows

Gaps:
- Setup: first run by hand: "Open Sonarr, set a login (Settings > General > Authentication), then Settings > Media Management > Root Folders: add /data/media/tv."
- Settings: no install options or help topics yet.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: used by `bazarr` (tv-manager/arr): connection made by hand.
- Integration: used by `jellyseerr` (tv-manager/arr): connection made by hand.
- Integration: uses `qbittorrent` (download-client/qbittorrent): connection made by hand.
- Integration: uses `transmission` (download-client/transmission): connection made by hand.
- Integration: uses `deluge` (download-client/deluge): connection made by hand.
- Integration: uses `sabnzbd` (download-client/sabnzbd): connection made by hand.
- Integration: uses `nzbget` (download-client/nzbget): connection made by hand.
- Integration: uses `prowlarr` (indexers/arr): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Deluge

<a id="deluge"></a>`deluge` · acquisition · downloads · Torrent client with a web interface

Gaps:
- Setup: first run by hand: "Open Deluge; the first password is deluge, so change it (Preferences > Interface)."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).
- Integration: used by `lidarr` (download-client/deluge): connection made by hand.
- Integration: used by `radarr` (download-client/deluge): connection made by hand.
- Integration: used by `readarr` (download-client/deluge): connection made by hand.
- Integration: used by `sonarr` (download-client/deluge): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### NZBGet

<a id="nzbget"></a>`nzbget` · acquisition · downloads · Fast, light Usenet downloader

Gaps:
- Setup: first run by hand: "Open NZBGet, add your Usenet server under Settings > News-Servers, and set MainDir to /data/downloads/usenet."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: used by `lidarr` (download-client/nzbget): connection made by hand.
- Integration: used by `radarr` (download-client/nzbget): connection made by hand.
- Integration: used by `readarr` (download-client/nzbget): connection made by hand.
- Integration: used by `sonarr` (download-client/nzbget): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### qBittorrent

<a id="qbittorrent"></a>`qbittorrent` · acquisition · downloads · Torrent client with a web interface

Gaps:
- Setup: first run by hand: "Open qBittorrent."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: used by `lidarr` (download-client/qbittorrent): connection made by hand.
- Integration: used by `radarr` (download-client/qbittorrent): connection made by hand.
- Integration: used by `readarr` (download-client/qbittorrent): connection made by hand.
- Integration: used by `sonarr` (download-client/qbittorrent): connection made by hand.

Variations:
- Docker, installed by HEMB: yes; extra compose files for vpn (true).
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### SABnzbd

<a id="sabnzbd"></a>`sabnzbd` · acquisition · downloads · Usenet downloader

Gaps:
- Setup: first run by hand: "Open SABnzbd and run its wizard with your Usenet provider's server details."
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: used by `lidarr` (download-client/sabnzbd): connection made by hand.
- Integration: used by `radarr` (download-client/sabnzbd): connection made by hand.
- Integration: used by `readarr` (download-client/sabnzbd): connection made by hand.
- Integration: used by `sonarr` (download-client/sabnzbd): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Transmission

<a id="transmission"></a>`transmission` · acquisition · downloads · Light torrent client

Gaps:
- Setup: first run by hand: "Open Transmission and set the download folder to /data/downloads (Edit preferences > Torrents)."
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: used by `lidarr` (download-client/transmission): connection made by hand.
- Integration: used by `radarr` (download-client/transmission): connection made by hand.
- Integration: used by `readarr` (download-client/transmission): connection made by hand.
- Integration: used by `sonarr` (download-client/transmission): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Jellystat

<a id="jellystat"></a>`jellystat` · utility · automation · Watch statistics and history for Jellyfin

Gaps:
- Setup: first run by hand: "Open Jellystat, create its login, then give it your Jellyfin address and an API key (Jellyfin: Dashboard > API Keys > +)."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: uses `jellyfin` (media-library/jellyfin): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Tautulli

<a id="tautulli"></a>`tautulli` · utility · automation · Watch statistics, history and notifications for Plex

Gaps:
- Setup: first run by hand: "Open Tautulli and sign in with your Plex account in its setup wizard."
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: uses `plex` (media-library/plex): connection made by hand.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Tdarr

<a id="tdarr"></a>`tdarr` · utility · automation · Transcodes and remuxes the library automatically, across several machines if you like

Gaps:
- Setup: first run by hand: "Open Tdarr, add a library for /data/media (your {media_dir}) with a transcode cache of /temp, and pick a flow (for example: convert to H.264/AAC for old players)."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).

Variations:
- Docker, installed by HEMB: yes; extra compose files for gpu (intel-amd, nvidia).
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Unmanic

<a id="unmanic"></a>`unmanic` · utility · automation · Simple automatic library transcoder

Gaps:
- Setup: first run by hand: "Open Unmanic, set the library to /data/media (your {media_dir}), and pick plugins (for example: convert to H.264/AAC for old players)."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).

Variations:
- Docker, installed by HEMB: yes; extra compose files for gpu (intel-amd, nvidia).
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Backrest

<a id="backrest"></a>`backrest` · utility · backup · Backups with a web page: scheduled, encrypted restic backups of your media to another computer or drive, with browsing and restores

Gaps:
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves config file (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Duplicati

<a id="duplicati"></a>`duplicati` · utility · backup · Encrypted backups to cloud storage or another disk, with a web interface

Gaps:
- Setup: first run by hand: "Open Duplicati, log in with the password you set, and add a backup of /source to a cloud service or another disk."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Diun

<a id="diun"></a>`diun` · utility · system · Tells you when a new version of an app is out (in Home Assistant or on your phone through ntfy). It only sends a notice: it never updates anything, so updates stay your choice

Gaps:
- Settings: HEMB doesn't change settings in the running program yet.
- API: HEMB checks it but can't sign in.
- Removal: by hand (no remove command yet).

Variations:
- Docker, installed by HEMB: yes; extra compose files for notify (home-assistant, ntfy).
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it.
- Native install by HEMB: no.

### Glances

<a id="glances"></a>`glances` · utility · system · CPU, memory, disk, temperature and container stats, as Home Assistant sensors

Gaps:
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves 1 HA entry (no remove command yet).

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Rooted Echo Dot

<a id="echo-dot"></a>`echo-dot` · device · device · An Echo Dot running open firmware: microphone, speaker and light ring for the voice assistant

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Kodi

<a id="kodi"></a>`kodi` · device · media · Media center and player for TVs; plays from Jellyfin, Plex or files

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Mopidy

<a id="mopidy"></a>`mopidy` · device · music · Extensible music server: local files, radio, podcasts; controlled over HTTP or MPD

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### MPD

<a id="mpd"></a>`mpd` · device · music · Music Player Daemon: plays your library on the machine's speakers, controlled from many apps

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### OwnTone

<a id="owntone"></a>`owntone` · device · music · Music server for AirPlay and Chromecast speakers, iTunes/Music sharing (DAAP) and MPD apps

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

<!-- end of generated part -->
