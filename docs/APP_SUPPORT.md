# App support tracker

How fully HEMB handles each program in the catalog, in eight areas, so it's clear where work pays off. Each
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
| **Modify** (changing it later) | nothing HEMB can change | install options, applied by recreating the app | the options say how each change lands (`change`), or HEMB changes the login by API | `configure` steps keep settings right inside the running app on every apply |
| **Update** (new versions) | no update policy | a policy (`auto`, `ask`, `manual`) | and what to do first (`before`), or a manual policy with its release notes | and its `data` described, so the backup before an update knows what to keep |
| **Reinstall** (same machine, a rebuilt one, or another node) | | a first-run call would run twice | safe to run again, but its data isn't described | safe to run again and its `data` described, so it can be moved and restored |

Removal, Modify, Update and Reinstall are "n/a" for programs HEMB doesn't install. The last three are the module
blueprint's ([APP_MODULE.md](APP_MODULE.md)); each program's "Module:" gaps below list what its module still owes. A connection counts for both programs in it: Sonarr using
qBittorrent shows up under both. Score is the sum of the levels over the areas that apply.

How the levels are read from a manifest: a `manual` install step without `when` means the first run is by hand;
a `template` step is a starting config; `options` and `help` entries are settings HEMB can change or explain;
`login` is API sign-in; a need's `link` steps made only of `ha-integration`, `http`, `run` or `template` are
connections HEMB makes. Home Assistant is the one program HEMB signs in to without a manifest `login` (the
long-lived token in `hemb.json`); `signsInOtherwise` in `catalog/support.go` lists it.

## What the numbers say (November 2026)

- **Connections between apps are starting to be automatic.** The `api-ensure` verb and connection templates
  ([APP_STANDARD.md](APP_STANDARD.md)) made 12 more connections automatic: every *arr app to qBittorrent and
  Transmission, and every *arr app to Prowlarr (42 of 74 automatic now, up from 30). Deluge, SABnzbd and NZBGet
  stay by hand until HEMB sets their logins at install. Seerr, Jellystat, Music Assistant and Bazarr links are
  still `manual` steps.
- **Removal is level 1 everywhere**: there's no remove command. The app install and cleanup design is being
  written separately; this page will move when it lands.
- **Setup is mostly level 1**: most installs end with "open it and create the admin account". The *arr apps now
  get their API key before first start (`<APP>__AUTH__APIKEY`) and their root folder by API, and qBittorrent gets
  its login, so those first runs are shorter; Jellyfin adds its libraries itself once it has an API key. Jellyfin's
  startup API and the other first-admin APIs are researched in
  [research/app-operations-2026-11-16.md](research/app-operations-2026-11-16.md) section 2.
- **HEMB changes settings inside eight programs through their own APIs** (Settings level 3): Home Assistant and
  the Echo through Home Assistant's config flows, and Jellyfin, Sonarr, Radarr, Lidarr, Readarr and Prowlarr with
  `api-ensure`, all with the same verb and no code for any one program.

Things this page can't see from the manifests, and that each app's turn should also cover: default passwords
that ship with an image (Calibre-Web, gonic, Grocy, Mealie, Owncast, Deluge say "change it right away"), update
risk (every image is `:latest`; Jellyfin, Nextcloud, Immich and Postgres have one-way upgrades), and whether the
manual instructions are still right for the current version.

## Where to focus, one app at a time

The one change that lifts the most apps is the generic `api-ensure` verb from the research (section 3.3): make
sure a named object exists in an app through its own API, described in the manifest, not a wrapper per app.
Built once while doing the first *arr app, it then turns most manual connections into automatic ones.

Suggested order, each app done fully (setup, settings, API, links, variations) before the next:

1. **Jellyfin**: the center of the media preset. Done: first run (admin and API key) by its startup API, libraries
   by API, Home Assistant's integration with the admin HEMB made, and rescans from Sonarr and Radarr. Next:
   Jellyseerr, Jellystat and Music Assistant links (their apps' turns).
2. **qBittorrent**: every *arr app uses it. Its login is set before first start and its save path is
   `/data/downloads/torrents` (done); it's connected to every *arr app automatically (done).
3. **Sonarr**: first *arr. API key by environment, root folder, download client and Prowlarr link (done, with
   `api-ensure` built). Next: the Jellyfin rescan connection (a new `arr-media-server` template).
4. **Radarr**, then **Prowlarr** (Settings > Apps links for every *arr) and **Lidarr**: the same pattern again.
5. **Jellyseerr**: sign-in through Jellyfin, then Sonarr and Radarr.
6. **Home Assistant**: already the most automatic; add `verify` to the links that lack it and cover HAOS vs HA
   Container.
7. **Immich**, **Nextcloud**, **Backrest**: the family and backup apps, where update risk and data matter most.
8. Then down the computed order below.

Readarr was retired upstream in June 2025; HEMB only checks an existing install and it shouldn't get more work.

<!-- generated by go test ./catalog -run TestSupportDoc -update: don't edit below -->

60 programs in the catalog, 48 of them installed by HEMB. 81 connections between programs: 62 made by HEMB, 19 by hand, 0 with no link steps.

| Area | Level 0 | Level 1 | Level 2 | Level 3 |
|---|---|---|---|---|
| Setup | 12 | 32 | 1 | 15 |
| Settings | 0 | 17 | 31 | 12 |
| API | 1 | 1 | 39 | 19 |
| Removal | 0 | 48 | 0 | 0 |
| Integration | 16 | 7 | 10 | 27 |
| Modify | 11 | 31 | 6 | 0 |
| Update | 48 | 0 | 0 | 0 |
| Reinstall | 0 | 0 | 48 | 0 |

## Every program, by tier

### Platform

What everything else runs on: a hypervisor, a NAS system, Home Assistant OS. None in the catalog yet.

### Hub

Ties the other programs together: Home Assistant, the MQTT broker, Music Assistant.

| Program | Category | Setup | Settings | API | Removal | Integration | Modify | Update | Reinstall | Score |
|---|---|---|---|---|---|---|---|---|---|---|
| Home Assistant (`home-assistant`) | hub | 0 · connect only | 3 · 10 help topics, API | 3 · signs in (long-lived token in hemb.json) | n/a | 2 · 32 of 34 auto | n/a | n/a | n/a | 8/12 |
| Mosquitto (Home Assistant add-on) (`mosquitto`) | hub | 0 · connect only; install steps written out | 1 · settings page | 2 · recognized by scan | n/a | 3 · 1 of 1 auto | n/a | n/a | n/a | 6/12 |
| Mosquitto (container) (`mosquitto-docker`) | hub | 3 · ready to use | 2 · 2 options | 2 · recognized by scan | 1 · by hand; leaves config file, 1 HA entry | 3 · 1 of 1 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 14/24 |
| Music Assistant (`music-assistant`) | media | 1 · first run by hand | 3 · 2 options, 2 help topics, API | 3 · signs in (Authorization) | 1 · by hand; leaves 1 HA entry | 2 · 3 of 9 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 13/24 |
| Snapcast (`snapcast`) | music | 0 · connect only | 1 · settings page | 2 · recognized by scan | n/a | 2 · 1 of 2 auto | n/a | n/a | n/a | 5/12 |

### Service

A program people use directly: media servers, photos, files, recipes, voice services.

| Program | Category | Setup | Settings | API | Removal | Integration | Modify | Update | Reinstall | Score |
|---|---|---|---|---|---|---|---|---|---|---|
| Audiobookshelf (`audiobookshelf`) | books | 3 · ready to use | 3 · 5 options, API | 3 · signs in (Authorization) | 1 · by hand; leaves config file | 3 · 1 of 1 auto | 2 · how changes land | 0 · no policy | 2 · data not described | 17/24 |
| Calibre-Web (`calibre-web`) | books | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 0 · none | 1 · options re-applied | 0 · no policy | 2 · data not described | 9/24 |
| Kavita (`kavita`) | books | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 0 · none | 1 · options re-applied | 0 · no policy | 2 · data not described | 9/24 |
| Komga (`komga`) | books | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 0 · none | 1 · options re-applied | 0 · no policy | 2 · data not described | 9/24 |
| Nextcloud (`nextcloud`) | files | 1 · first run by hand | 2 · 4 options | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 12/24 |
| Grocy (`grocy`) | home | 1 · first run by hand | 1 · settings page | 2 · recognized by scan | 1 · by hand | 0 · none | 0 · nothing to change | 0 · no policy | 2 · data not described | 7/24 |
| Mealie (`mealie`) | home | 1 · first run by hand | 3 · API | 3 · signs in (Authorization) | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 0 · nothing to change | 0 · no policy | 2 · data not described | 13/24 |
| Radicale (`radicale`) | home | 3 · ready to use | 2 · 2 options | 2 · recognized by scan | 1 · by hand; leaves config file, 1 HA entry | 3 · 1 of 1 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 14/24 |
| Syncthing (`syncthing`) | home | 3 · ready to use | 1 · settings page | 2 · recognized by scan | 1 · by hand | 0 · none | 0 · nothing to change | 0 · no policy | 2 · data not described | 9/24 |
| Tandoor Recipes (`tandoor`) | home | 1 · first run by hand | 2 · 2 options | 2 · recognized by scan | 1 · by hand | 1 · 0 of 1 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 10/24 |
| Emby (`emby`) | media | 1 · first run by hand | 2 · 1 option | 3 · signs in (X-Emby-Token) | 1 · by hand; leaves 1 HA entry | 3 · 3 of 3 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 13/24 |
| Gerbera (`gerbera`) | media | 1 · first run by hand | 1 · settings page | 2 · recognized by scan | 1 · by hand | 0 · none | 0 · nothing to change | 0 · no policy | 2 · data not described | 7/24 |
| Jellyfin (`jellyfin`) | media | 3 · ready to use | 3 · 4 options, 3 help topics, API | 3 · signs in (Authorization) | 1 · by hand; leaves config file, 1 HA entry | 2 · 4 of 8 auto | 2 · how changes land | 0 · no policy | 2 · data not described | 16/24 |
| ReadyMedia (MiniDLNA) (`minidlna`) | media | 0 · connect only | 1 · settings page | 2 · recognized by scan | n/a | 0 · none | n/a | n/a | n/a | 3/12 |
| Owncast (`owncast`) | media | 1 · first run by hand | 1 · settings page | 2 · recognized by scan | 1 · by hand | 0 · none | 0 · nothing to change | 0 · no policy | 2 · data not described | 7/24 |
| Plex Media Server (`plex`) | media | 1 · first run by hand | 2 · 2 options, 3 help topics | 3 · signs in (X-Plex-Token) | 1 · by hand; leaves 1 HA entry | 2 · 1 of 6 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 12/24 |
| gonic (`gonic`) | music | 1 · first run by hand | 2 · 2 options | 2 · recognized by scan | 1 · by hand | 1 · 0 of 1 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 10/24 |
| Lyrion Music Server (`lyrion`) | music | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 2 · 1 of 2 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 11/24 |
| Navidrome (`navidrome`) | music | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 1 · 0 of 1 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 10/24 |
| Immich (`immich`) | photos | 1 · first run by hand | 3 · 5 options, API | 3 · signs in (x-api-key) | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 14/24 |
| PhotoPrism (`photoprism`) | photos | 1 · first run by hand | 2 · 5 options | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 12/24 |
| ErsatzTV (`ersatztv`) | tv | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 1 · 0 of 2 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 10/24 |
| Tunarr (`tunarr`) | tv | 0 · connect only | 1 · settings page | 2 · recognized by scan | n/a | 1 · 0 of 2 auto | n/a | n/a | n/a | 4/12 |
| Tvheadend (`tvheadend`) | tv | 1 · first run by hand | 2 · 2 options | 2 · recognized by scan | 1 · by hand | 0 · none | 1 · options re-applied | 0 · no policy | 2 · data not described | 9/24 |
| Claude (Anthropic) (`anthropic`) | voice | 0 · connect only | 2 · 1 option, 1 help topic | 1 · up check | n/a | 3 · 1 of 1 auto | n/a | n/a | n/a | 6/12 |
| Echo speech bridge (`echo-stt`) | voice | 3 · ready to use | 2 · 4 options, 3 help topics | 3 · own protocol, no login | 1 · by hand; leaves 2 HA entries | 3 · 2 of 2 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 15/24 |
| openWakeWord (`wyoming-openwakeword`) | voice | 3 · ready to use | 2 · 1 help topic | 3 · own protocol, no login | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 0 · nothing to change | 0 · no policy | 2 · data not described | 14/24 |
| Piper (`wyoming-piper`) | voice | 3 · ready to use | 2 · 1 option, 2 help topics | 3 · own protocol, no login | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 15/24 |
| Whisper (`wyoming-whisper`) | voice | 3 · ready to use | 2 · 2 options, 3 help topics | 3 · own protocol, no login | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 15/24 |

### Acquisition

Fetches media for the services: download clients, the *arr apps, request apps.

| Program | Category | Setup | Settings | API | Removal | Integration | Modify | Update | Reinstall | Score |
|---|---|---|---|---|---|---|---|---|---|---|
| Bazarr (`bazarr`) | automation | 1 · first run by hand | 1 · settings page | 2 · recognized by scan | 1 · by hand | 1 · 0 of 2 auto | 0 · nothing to change | 0 · no policy | 2 · data not described | 8/24 |
| Jellyseerr / Seerr (`jellyseerr`) | automation | 1 · first run by hand | 1 · settings page | 3 · signs in (X-Api-Key) | 1 · by hand | 1 · 0 of 4 auto | 0 · nothing to change | 0 · no policy | 2 · data not described | 9/24 |
| Lidarr (`lidarr`) | automation | 1 · first run by hand | 3 · 3 options, API | 3 · signs in (X-Api-Key) | 1 · by hand | 3 · 6 of 6 auto | 2 · how changes land | 0 · no policy | 2 · data not described | 15/24 |
| Ombi (`ombi`) | automation | 1 · first run by hand | 1 · settings page | 2 · recognized by scan | 1 · by hand | 0 · none | 0 · nothing to change | 0 · no policy | 2 · data not described | 7/24 |
| Prowlarr (`prowlarr`) | automation | 1 · first run by hand | 3 · 3 options, API | 3 · signs in (X-Api-Key) | 1 · by hand | 3 · 4 of 4 auto | 2 · how changes land | 0 · no policy | 2 · data not described | 15/24 |
| Radarr (`radarr`) | automation | 1 · first run by hand | 3 · 3 options, API | 3 · signs in (X-Api-Key) | 1 · by hand; leaves 1 HA entry | 2 · 9 of 11 auto | 2 · how changes land | 0 · no policy | 2 · data not described | 14/24 |
| Readarr (`readarr`) | automation | 0 · connect only | 3 · 2 options, API | 3 · signs in (X-Api-Key) | n/a | 3 · 6 of 6 auto | n/a | n/a | n/a | 9/12 |
| Sonarr (`sonarr`) | automation | 1 · first run by hand | 3 · 3 options, API | 3 · signs in (X-Api-Key) | 1 · by hand; leaves 1 HA entry | 2 · 9 of 11 auto | 2 · how changes land | 0 · no policy | 2 · data not described | 14/24 |
| Deluge (`deluge`) | downloads | 3 · ready to use | 2 · 2 options | 2 · recognized by scan | 1 · by hand; leaves config file | 3 · 4 of 4 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 14/24 |
| NZBGet (`nzbget`) | downloads | 1 · first run by hand | 2 · 2 options | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 3 · 5 of 5 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 12/24 |
| qBittorrent (`qbittorrent`) | downloads | 3 · ready to use | 2 · 6 options | 2 · recognized by scan | 1 · by hand; leaves config file, 1 HA entry | 3 · 5 of 5 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 14/24 |
| SABnzbd (`sabnzbd`) | downloads | 2 · starting config; first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand; leaves config file, 1 HA entry | 3 · 5 of 5 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 13/24 |
| Transmission (`transmission`) | downloads | 3 · ready to use | 1 · settings page | 2 · recognized by scan | 1 · by hand; leaves config file, 1 HA entry | 3 · 5 of 5 auto | 0 · nothing to change | 0 · no policy | 2 · data not described | 12/24 |

### Utility

Helps around the others: statistics, transcoding, backups, system monitoring.

| Program | Category | Setup | Settings | API | Removal | Integration | Modify | Update | Reinstall | Score |
|---|---|---|---|---|---|---|---|---|---|---|
| Jellystat (`jellystat`) | automation | 1 · first run by hand | 2 · 2 options | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 2 · 1 of 2 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 11/24 |
| Tautulli (`tautulli`) | automation | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 2 · 1 of 2 auto | 1 · options re-applied | 0 · no policy | 2 · data not described | 11/24 |
| Tdarr (`tdarr`) | automation | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 0 · none | 1 · options re-applied | 0 · no policy | 2 · data not described | 9/24 |
| Unmanic (`unmanic`) | automation | 1 · first run by hand | 2 · 1 option | 2 · recognized by scan | 1 · by hand | 0 · none | 1 · options re-applied | 0 · no policy | 2 · data not described | 9/24 |
| Backrest (`backrest`) | backup | 3 · ready to use | 2 · 7 options | 2 · recognized by scan | 1 · by hand; leaves config file | 0 · none | 1 · options re-applied | 0 · no policy | 2 · data not described | 11/24 |
| Duplicati (`duplicati`) | backup | 1 · first run by hand | 2 · 3 options | 2 · recognized by scan | 1 · by hand | 0 · none | 1 · options re-applied | 0 · no policy | 2 · data not described | 9/24 |
| Diun (`diun`) | system | 3 · ready to use | 2 · 5 options | 0 | 1 · by hand | 0 · none | 1 · options re-applied | 0 · no policy | 2 · data not described | 9/24 |
| Glances (`glances`) | system | 3 · ready to use | 1 · settings page | 2 · recognized by scan | 1 · by hand; leaves 1 HA entry | 3 · 1 of 1 auto | 0 · nothing to change | 0 · no policy | 2 · data not described | 12/24 |

### Device

A player or speaker in a room: a voice satellite, Kodi, MPD.

| Program | Category | Setup | Settings | API | Removal | Integration | Modify | Update | Reinstall | Score |
|---|---|---|---|---|---|---|---|---|---|---|
| Rooted Echo Dot (`echo-dot`) | device | 0 · connect only | 3 · 1 help topic, API | 3 · own protocol, no login | n/a | 3 · 1 of 1 auto | n/a | n/a | n/a | 9/12 |
| Kodi (`kodi`) | media | 0 · connect only | 1 · settings page | 2 · recognized by scan | n/a | 3 · 1 of 1 auto | n/a | n/a | n/a | 6/12 |
| Mopidy (`mopidy`) | music | 0 · connect only | 1 · settings page | 2 · recognized by scan | n/a | 0 · none | n/a | n/a | n/a | 3/12 |
| MPD (`mpd`) | music | 0 · connect only | 1 · settings page | 2 · recognized by scan | n/a | 3 · 1 of 1 auto | n/a | n/a | n/a | 6/12 |
| OwnTone (`owntone`) | music | 0 · connect only | 1 · settings page | 2 · recognized by scan | n/a | 3 · 1 of 1 auto | n/a | n/a | n/a | 6/12 |

## Connection templates

One template per type of connection (catalog/connections/), covering every pair of programs it fits. Connections not listed here are written out in the consumer's own manifest.

| Template | Consumer → provider | Routes | Made by |
|---|---|---|---|
| Download client in an *arr app (`arr-download-client`) | acquisition → acquisition | 20 | HEMB |
| Media server rescan from an *arr app (`arr-media-server-rescan`) | acquisition → service | 4 | HEMB |
| *arr app in Prowlarr (`prowlarr-arr-app`) | acquisition → acquisition | 4 | HEMB |

## Worklist order

Programs that most others depend on come first (connections, either side), then the lowest score. This is the computed order; the hand-written order above it wins where they differ.

1. [Home Assistant](#home-assistant): 8/12, 34 connections
2. [Radarr](#radarr): 14/24, 11 connections
3. [Sonarr](#sonarr): 14/24, 11 connections
4. [Music Assistant](#music-assistant): 13/24, 9 connections
5. [Jellyfin](#jellyfin): 16/24, 8 connections
6. [Plex Media Server](#plex): 12/24, 6 connections
7. [Lidarr](#lidarr): 15/24, 6 connections
8. [Readarr](#readarr): 9/12, 6 connections
9. [NZBGet](#nzbget): 12/24, 5 connections
10. [Transmission](#transmission): 12/24, 5 connections
11. [SABnzbd](#sabnzbd): 13/24, 5 connections
12. [qBittorrent](#qbittorrent): 14/24, 5 connections
13. [Jellyseerr / Seerr](#jellyseerr): 9/24, 4 connections
14. [Deluge](#deluge): 14/24, 4 connections
15. [Prowlarr](#prowlarr): 15/24, 4 connections
16. [Emby](#emby): 13/24, 3 connections
17. [Tunarr](#tunarr): 4/12, 2 connections
18. [Bazarr](#bazarr): 8/24, 2 connections
19. [Snapcast](#snapcast): 5/12, 2 connections
20. [ErsatzTV](#ersatztv): 10/24, 2 connections
21. [Lyrion Music Server](#lyrion): 11/24, 2 connections
22. [Jellystat](#jellystat): 11/24, 2 connections
23. [Tautulli](#tautulli): 11/24, 2 connections
24. [Echo speech bridge](#echo-stt): 15/24, 2 connections
25. [Tandoor Recipes](#tandoor): 10/24, 1 connection
26. [gonic](#gonic): 10/24, 1 connection
27. [Navidrome](#navidrome): 10/24, 1 connection
28. [Mosquitto (Home Assistant add-on)](#mosquitto): 6/12, 1 connection
29. [Nextcloud](#nextcloud): 12/24, 1 connection
30. [PhotoPrism](#photoprism): 12/24, 1 connection
31. [Claude (Anthropic)](#anthropic): 6/12, 1 connection
32. [Glances](#glances): 12/24, 1 connection
33. [Kodi](#kodi): 6/12, 1 connection
34. [MPD](#mpd): 6/12, 1 connection
35. [OwnTone](#owntone): 6/12, 1 connection
36. [Mealie](#mealie): 13/24, 1 connection
37. [Mosquitto (container)](#mosquitto-docker): 14/24, 1 connection
38. [Radicale](#radicale): 14/24, 1 connection
39. [Immich](#immich): 14/24, 1 connection
40. [openWakeWord](#wyoming-openwakeword): 14/24, 1 connection
41. [Piper](#wyoming-piper): 15/24, 1 connection
42. [Whisper](#wyoming-whisper): 15/24, 1 connection
43. [Audiobookshelf](#audiobookshelf): 17/24, 1 connection
44. [Rooted Echo Dot](#echo-dot): 9/12, 1 connection
45. [ReadyMedia (MiniDLNA)](#minidlna): 3/12, 0 connections
46. [Mopidy](#mopidy): 3/12, 0 connections
47. [Grocy](#grocy): 7/24, 0 connections
48. [Gerbera](#gerbera): 7/24, 0 connections
49. [Owncast](#owncast): 7/24, 0 connections
50. [Ombi](#ombi): 7/24, 0 connections
51. [Calibre-Web](#calibre-web): 9/24, 0 connections
52. [Kavita](#kavita): 9/24, 0 connections
53. [Komga](#komga): 9/24, 0 connections
54. [Syncthing](#syncthing): 9/24, 0 connections
55. [Tvheadend](#tvheadend): 9/24, 0 connections
56. [Tdarr](#tdarr): 9/24, 0 connections
57. [Unmanic](#unmanic): 9/24, 0 connections
58. [Duplicati](#duplicati): 9/24, 0 connections
59. [Diun](#diun): 9/24, 0 connections
60. [Backrest](#backrest): 11/24, 0 connections

## Per program: gaps and variations

Each program's gaps (what stands between it and level 3 in each area) and the ways it can be set up. Variations are the same four for every program: installed by HEMB in Docker (with its hardware and add-on choices), an existing Compose stack HEMB adopts, an existing install somewhere else (another machine, a NAS, a native install) that HEMB connects to by address, and a native install by HEMB, which no program has yet.

### Home Assistant

<a id="home-assistant"></a>`home-assistant` · hub · hub · The hub everything connects to: voice assistant pipelines, devices, automations, dashboards

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.
- Integration: used by `music-assistant` (voice-hub/http): connection made by hand.
- Integration: used by `tandoor` (voice-hub/http): connection made by hand.
- Module: integrations: its Rooted Echo Dot link (voice-hub/http) is still written in echo-dot's module.
- Module: integrations: its Music Assistant link (voice-hub/http) is still written in music-assistant's module.
- Module: integrations: its Tandoor Recipes link (voice-hub/http) is still written in tandoor's module.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; HEMB signs in with its token.
- Native install by HEMB: no.

### Mosquitto (Home Assistant add-on)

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

### Mosquitto (container)

<a id="mosquitto-docker"></a>`mosquitto-docker` · hub · hub · The MQTT message broker devices use to talk to Home Assistant, as its own container (for Home Assistant installs without add-ons)

Gaps:
- Settings: HEMB doesn't change settings in the running program yet.
- API: HEMB checks it but can't sign in.
- Removal: by hand; leaves config file, 1 HA entry (no remove command yet).
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Music Assistant

<a id="music-assistant"></a>`music-assistant` · hub · media · Play music, radio and podcasts by voice on any speaker, including the Echo

Gaps:
- Setup: first run by hand: "Sign in to Music Assistant as {admin_user} with the password in secrets/music-assistant.admin_password beside hemb.json, and finish its welcome steps."
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: uses `home-assistant` (voice-hub/http): connection made by hand.
- Integration: uses `gonic` (music-library/subsonic): connection made by hand.
- Integration: uses `navidrome` (music-library/subsonic): connection made by hand.
- Integration: uses `plex` (media-library/plex): connection made by hand.
- Integration: uses `lyrion` (music-library/lms): connection made by hand.
- Integration: uses `snapcast` (player-hub/snapcast): connection made by hand.
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its Home Assistant link (music/music-assistant) is still written in home-assistant's module.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Snapcast

<a id="snapcast"></a>`snapcast` · hub · music · Plays the same audio in sync on speakers all over the house

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Integration: used by `music-assistant` (player-hub/snapcast): connection made by hand.
- Module: integrations: its Home Assistant link (player-hub/snapcast) is still written in home-assistant's module.
- Module: integrations: its Music Assistant link (player-hub/snapcast) is still written in music-assistant's module.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Audiobookshelf

<a id="audiobookshelf"></a>`audiobookshelf` · service · books · Audiobook and podcast server with phone apps that remember your place

Gaps:
- Removal: by hand; leaves config file (no remove command yet).
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its Music Assistant link (audiobooks/http) is still written in music-assistant's module.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Mealie

<a id="mealie"></a>`mealie` · service · home · Recipes (import from any website), meal plans and a shopping list

Gaps:
- Setup: first run by hand: "Open Mealie and sign in with changeme@example.com / MyPassword."
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its Home Assistant link (recipes/http) is still written in home-assistant's module.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Tandoor Recipes

<a id="tandoor"></a>`tandoor` · service · home · Recipe manager, meal planner and shopping list

Gaps:
- Setup: first run by hand: "Open Tandoor: its setup page asks you to create the first (admin) user."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand (no remove command yet).
- Integration: uses `home-assistant` (voice-hub/http): connection made by hand.
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its Home Assistant link (media-library/emby) is still written in home-assistant's module.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Jellyfin

<a id="jellyfin"></a>`jellyfin` · service · media · Your movies, TV, music, home videos and photos, streamed to any device

Gaps:
- Removal: by hand; leaves config file, 1 HA entry (no remove command yet).
- Integration: used by `ersatztv` (media-library/jellyfin): connection made by hand.
- Integration: used by `jellyseerr` (media-library/jellyfin): connection made by hand.
- Integration: used by `jellystat` (media-library/jellyfin): connection made by hand.
- Integration: used by `tunarr` (media-library/jellyfin): connection made by hand.
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its ErsatzTV link (media-library/jellyfin) is still written in ersatztv's module.
- Module: integrations: its Home Assistant link (media-library/jellyfin) is still written in home-assistant's module.
- Module: integrations: its Jellyseerr / Seerr link (media-library/jellyfin) is still written in jellyseerr's module.
- Module: integrations: its Jellystat link (media-library/jellyfin) is still written in jellystat's module.
- Module: integrations: its Music Assistant link (media-library/jellyfin) is still written in music-assistant's module.
- Module: integrations: its Tunarr link (media-library/jellyfin) is still written in tunarr's module.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its ErsatzTV link (media-library/plex) is still written in ersatztv's module.
- Module: integrations: its Home Assistant link (media-library/plex) is still written in home-assistant's module.
- Module: integrations: its Jellyseerr / Seerr link (media-library/plex) is still written in jellyseerr's module.
- Module: integrations: its Music Assistant link (media-library/plex) is still written in music-assistant's module.
- Module: integrations: its Tautulli link (media-library/plex) is still written in tautulli's module.
- Module: integrations: its Tunarr link (media-library/plex) is still written in tunarr's module.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its Home Assistant link (music-library/lms) is still written in home-assistant's module.
- Module: integrations: its Music Assistant link (music-library/lms) is still written in music-assistant's module.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Immich

<a id="immich"></a>`immich` · service · photos · Photo and video backup from phones, with face and search features (self-hosted Google Photos)

Gaps:
- Setup: first run by hand: "Sign in to Immich as {admin_email} with the password in secrets/immich.admin_password beside hemb.json, and make an account for each person under Administration > Users."
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

Variations:
- Docker, installed by HEMB: yes; extra compose files for machine_learning (true).
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### PhotoPrism

<a id="photoprism"></a>`photoprism` · service · photos · Photo library with automatic tagging, places and faces

Gaps:
- Setup: first run by hand: "Open PhotoPrism and log in as admin with the password you set."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

Variations:
- Docker, installed by HEMB: yes; extra compose files for allow_uploads (true).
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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

Variations:
- Docker, installed by HEMB: yes; extra compose files for tuner (true).
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Claude (Anthropic)

<a id="anthropic"></a>`anthropic` · service · voice · Cloud conversation agent for the voice assistant: answers open questions and controls what Home Assistant exposes, through Home Assistant's own Anthropic integration

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Module: integrations: its Home Assistant link (agent/anthropic) is still written in home-assistant's module.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it.
- Native install by HEMB: no.

### Echo speech bridge

<a id="echo-stt"></a>`echo-stt` · service · voice · Local speech-to-text (Parakeet) and voices (Piper, Kokoro) in one Wyoming service, tuned for old CPUs; runs as a container, or as the systemd bridge from voice/install.sh

Gaps:
- Settings: HEMB doesn't change settings in the running program yet.
- Removal: by hand; leaves 2 HA entries (no remove command yet).
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### openWakeWord

<a id="wyoming-openwakeword"></a>`wyoming-openwakeword` · service · voice · Local wake word detection ("okay nabu", "hey jarvis" and custom words)

Gaps:
- Settings: HEMB doesn't change settings in the running program yet.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its Home Assistant link (wake/wyoming) is still written in home-assistant's module.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Lidarr

<a id="lidarr"></a>`lidarr` · acquisition · automation · Finds, downloads and sorts music

Gaps:
- Setup: first run by hand: "Set Lidarr's sign-in on HEMB's Logins tab (or in Lidarr: Settings > General > Authentication)."
- Removal: by hand (no remove command yet).
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Prowlarr

<a id="prowlarr"></a>`prowlarr` · acquisition · automation · One place to manage indexers for Sonarr, Radarr, Lidarr and Readarr

Gaps:
- Setup: first run by hand: "Set Prowlarr's sign-in on HEMB's Logins tab (or in Prowlarr: Settings > General > Authentication), and in Prowlarr add your indexers (Indexers > Add Indexer)."
- Removal: by hand (no remove command yet).
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Radarr

<a id="radarr"></a>`radarr` · acquisition · automation · Finds, downloads, renames and sorts movies

Gaps:
- Setup: first run by hand: "Set Radarr's sign-in on HEMB's Logins tab (or in Radarr: Settings > General > Authentication)."
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: used by `bazarr` (movie-manager/arr): connection made by hand.
- Integration: used by `jellyseerr` (movie-manager/arr): connection made by hand.
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its Bazarr link (movie-manager/arr) is still written in bazarr's module.
- Module: integrations: its Home Assistant link (movie-manager/arr) is still written in home-assistant's module.
- Module: integrations: its Jellyseerr / Seerr link (movie-manager/arr) is still written in jellyseerr's module.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Readarr

<a id="readarr"></a>`readarr` · acquisition · automation · Finds, downloads and sorts books and audiobooks (retired by its developers in June 2025)

Gaps:
- Setup: HEMB doesn't install it; it only connects to one that's running.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Sonarr

<a id="sonarr"></a>`sonarr` · acquisition · automation · Finds, downloads, renames and sorts TV shows

Gaps:
- Setup: first run by hand: "Set Sonarr's sign-in on HEMB's Logins tab (or in Sonarr: Settings > General > Authentication)."
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: used by `bazarr` (tv-manager/arr): connection made by hand.
- Integration: used by `jellyseerr` (tv-manager/arr): connection made by hand.
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its Bazarr link (tv-manager/arr) is still written in bazarr's module.
- Module: integrations: its Home Assistant link (tv-manager/arr) is still written in home-assistant's module.
- Module: integrations: its Jellyseerr / Seerr link (tv-manager/arr) is still written in jellyseerr's module.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it; hemb login lets HEMB sign in.
- Native install by HEMB: no.

### Deluge

<a id="deluge"></a>`deluge` · acquisition · downloads · Torrent client with a web interface

Gaps:
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves config file (no remove command yet).
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its Home Assistant link (download-client/nzbget) is still written in home-assistant's module.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### qBittorrent

<a id="qbittorrent"></a>`qbittorrent` · acquisition · downloads · Torrent client with a web interface

Gaps:
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves config file, 1 HA entry (no remove command yet).
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its Home Assistant link (download-client/qbittorrent) is still written in home-assistant's module.

Variations:
- Docker, installed by HEMB: yes; extra compose files for vpn (true).
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### SABnzbd

<a id="sabnzbd"></a>`sabnzbd` · acquisition · downloads · Usenet downloader

Gaps:
- Setup: first run by hand: "Open SABnzbd and run its wizard with your Usenet provider's server details."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves config file, 1 HA entry (no remove command yet).
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its Home Assistant link (download-client/sabnzbd) is still written in home-assistant's module.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Transmission

<a id="transmission"></a>`transmission` · acquisition · downloads · Light torrent client

Gaps:
- Settings: no install options or help topics yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves config file, 1 HA entry (no remove command yet).
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its Home Assistant link (download-client/transmission) is still written in home-assistant's module.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

Variations:
- Docker, installed by HEMB: yes.
- Existing Compose stack (hemb stacks): yes, recognized by its image.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

### Tautulli

<a id="tautulli"></a>`tautulli` · utility · automation · Watch statistics, history and notifications for Plex

Gaps:
- Setup: first run by hand: "Open Tautulli and sign in with your Plex account in its setup wizard."
- Settings: HEMB doesn't change settings in the running program yet.
- API: no login in the manifest, so HEMB can't call its API.
- Removal: by hand; leaves 1 HA entry (no remove command yet).
- Integration: uses `plex` (media-library/plex): connection made by hand.
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.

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
- Module: data: which folders hold what (state, database, cache, user).
- Module: update: its update policy.
- Module: integrations: its Home Assistant link (system-stats/http) is still written in home-assistant's module.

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
- Module: integrations: its Home Assistant link (player/kodi) is still written in home-assistant's module.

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
- Module: integrations: its Home Assistant link (music-player/mpd) is still written in home-assistant's module.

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
- Module: integrations: its Home Assistant link (music-player/owntone) is still written in home-assistant's module.

Variations:
- Docker, installed by HEMB: no.
- Existing Compose stack (hemb stacks): no, the catalog has no image for it.
- Existing install elsewhere (by address): HEMB checks it and scan recognizes it.
- Native install by HEMB: no.

<!-- end of generated part -->
