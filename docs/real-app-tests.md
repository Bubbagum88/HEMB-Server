# Tests with real apps

The ordinary tests (`go test ./...`) use fakes: a fake Home Assistant, a fake Docker. They're fast, but a fake can't
say that Jellyfin's new version starts differently. These tests install the real apps with the real `hemb` program
and look inside each app for what HEMB should have made there. The `real apps` workflow
(`.github/workflows/real-apps.yml`) runs them every Wednesday and opens an issue when something broke.
For a failure that only happens now and then, start the workflow by hand with the phases and the number of repeats
(`install|apply_again`, `8`): a failed step prints every app's log and restarts at that moment.

## What they do

Each **home** (`internal/realtest/homes_test.go`) is a set of apps that fits on one CI machine:

| Home | Apps, besides Home Assistant |
|---|---|
| `media` | Jellyfin, qBittorrent, Transmission, SABnzbd (on a moved port), NZBGet, Deluge, Sonarr, Radarr, Lidarr, Prowlarr |
| `family` | Immich, Mealie, Radicale, Audiobookshelf, Music Assistant, Mosquitto, Glances |
| `library` | Bazarr, Calibre-Web, Kavita, Komga, Navidrome, gonic, Grocy, Syncthing, Duplicati, Seerr, Tautulli, Ombi, Gerbera, Owncast (its video on a moved port) |
| `servers` | Nextcloud, PhotoPrism, Tandoor, Jellystat, Lyrion, Plex, Emby, ErsatzTV, Tdarr, Unmanic, Tvheadend |
| `voice` | Piper, Whisper, openWakeWord |

Then, in order:

1. **install**: `hemb apply`, make Home Assistant's account and token (the person's part, through the API its
   first-run page uses), `hemb apply` again to connect everything.
   Then the tests of HEMB's own Home Assistant client run against it (`internal/ha`).
2. **apply again**: nothing may change. No container restarts, no second copy of a connection, no new password.
3. **restart**: Docker restarts, and everything has to come back by itself.
4. **reinstall**, for every app: `hemb remove`, check that its connections are gone, `hemb add`, `hemb apply`.
5. **lost data**, for every app: its containers and data folder are deleted (a dead disk) while HEMB's config and
   passwords are still there, then `hemb apply`.

After each step: `hemb check` finds nothing wrong, and each app's own lists (Sonarr's download clients, Jellyfin's
libraries, Home Assistant's integrations) hold exactly what they should: nothing missing, twice or left behind.

## Running them

On a Linux machine with Docker that has **no HEMB apps on it**. They use the same Compose project names as a real
home and delete data, so they stop at once if they find any. Everything they make is in a temporary folder.

```bash
sudo env "PATH=$PATH" HEMB_TEST_APPS=1 go test ./internal/realtest -run TestRealApps/voice -v -timeout 95m
```

One step, for a faster loop (install always has to be in it): `-run 'TestRealApps/media/^(install|reinstall_sonarr)$'`.

| Variable | What |
|---|---|
| `HEMB_TEST_APPS=1` | turns them on |
| `HEMB_TEST_SKIP_APPS=immich,mealie` | leaves apps out, for images this machine can't download |
| `HEMB_TEST_RESTART_DOCKER="systemctl restart docker"` | how to restart Docker itself; without it, each container is restarted |

Grocy and Tandoor listen on IPv6 too, and don't start on a machine whose kernel has none: skip them there.

Not in a home: Backrest (it needs a backup drive), Diun (nothing answers, so there's nothing to look at), and the
devices HEMB connects but doesn't install. Plex's link into Home Assistant signs in at plex.tv with a person's account,
so these tests can't make it.

## Adding an app

Add it to a home, with a `link` for each thing HEMB makes for it in another app. For a list the tests can't read
yet, add it to `list` in `machine_test.go`. Watch the ports: the apps of one home run at the same time.
