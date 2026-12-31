# Logins

HEMB keeps two kinds of login, and the page's **Logins** tab shows both:

- **Your HEMB login**: the user name and password for HEMB's own page, so any device on the home network signs
  in at the plain address (no `hemb link` from the server). Set it on the Logins tab after signing in once with
  the access key, or on the server with `hemb password [--user NAME]`. "Remember this device" keeps a device
  signed in for a year. Details in [README](../README.md) (the page's lock-down) and `internal/web/signin.go`.
- **Your apps' logins**: the user names and passwords for the apps HEMB set up (Jellyfin, Audiobookshelf,
  qBittorrent...). HEMB made most of them when it installed the app, keeps them beside the config
  (`secrets/<app>.<option>`, mode 0600), and uses them to connect the apps to each other.

HEMB never touches a machine's own logins (Proxmox, SSH, the OS): only apps.

Strong generated passwords stay the default for every app. A shorter shared login is the person's choice: HEMB
takes it where the app does, and says which apps don't.

## What the Logins tab and `hemb logins` do

| Do | Page | Terminal |
|---|---|---|
| List every app's login and check that HEMB's copy still signs in | Logins tab, Check every login | `hemb logins` |
| Show one password | Show | `hemb logins show <app>` |
| Change one app's login, or set one login for many | tick the apps, type a user name (blank keeps each app's own) and a password, or let HEMB make a strong one for each | `sudo hemb logins set <app...\|all> [--user NAME] [--generate]` |
| You changed it in the app yourself: give HEMB the new one | tick "I already changed it in the app" | `sudo hemb logins tell <app> [--user NAME]` |
| The password is lost or the account is locked | tick "Reset" | `sudo hemb logins set <app> --reset` |

A change runs as a job, like an install, and its steps show at the top of the page:

1. Each app's own rules are checked first (a fixed user name, a shortest password, the names it takes). An app the
   change doesn't suit is **skipped, with the reason**, and nothing about it changes.
2. The login is changed in the app (see the methods below). If the app refuses, HEMB keeps the old login.
3. HEMB saves the new login, then **applies**: apps that take their password at start begin again with it, and
   every link that carries it gets it too (qBittorrent's login in Sonarr, Radarr and Lidarr; see below).
4. HEMB signs in with each new login and says whether it works. A Home Assistant integration keeps its own copy
   of a login, which HEMB can't change: it says which ones to reconfigure (Settings > Devices & services).

### Out-of-date logins

"HEMB's copy doesn't sign in" means the app refused the login HEMB keeps: someone changed it in the app, or the
app was set up again over old data (its first run was skipped, so the password HEMB made never reached it). The
links that use the login break too. Two ways out:

- **Change it from HEMB**. For apps HEMB changes through their API, HEMB's own API key does it without the old
  password (Jellyfin, Audiobookshelf, the *arr apps); Jellyfin's account is turned on again too, if a lockout
  turned it off. When the key was deleted in the app, HEMB signs in with the password it keeps instead and makes a
  new key. For apps that take their login at start, the new one is written before the app starts.
- **Reset it** when HEMB has neither a working key nor the password (both lost, or the account is locked): HEMB
  stops the app, a one-off login container writes the login into the app's own user store, and the app starts
  again (Jellyfin, Audiobookshelf). Apps without a reset change as usual.
- **Tell HEMB** the login that works now, when you know it.

Every app's own way back in, for when HEMB can't help (and what each one does with passwords):
[login-recovery.md](login-recovery.md). The Logins tab shows it beside a login that doesn't sign in.

`hemb logins` and the tab's "Check every login" sign in once per app. The five-minute background check doesn't, so
apps don't fill their logs with sign-ins.

### How links get a changed password

APIs hand passwords back masked, so HEMB can't compare one it gave an app with the one it keeps now. It remembers a
fingerprint (SHA-256) of each password it sent, per link and field, in `secrets-sent.json` in its state folder
(mode 0600), and a link whose password no longer matches is updated like any other difference. A changed `.env`
(where an app's secrets live) stops the app and starts every one of its services again
(`docker compose up --force-recreate`): a one-off login container then writes the new login while the app is
stopped, so an app that saves its settings when it stops (qBittorrent, Deluge) can't write the old one back. A
marker file (`.env.changed`) keeps that true across a power cut.

## The account block

In `component.json`:

```json
"account": {
  "user": "admin_user",
  "password": "admin_password",
  "method": "api",
  "rename": true,
  "change": [
    {"find": {"list": "/Users", "match": {"Name": "{admin_user}"}}},
    {"when": "password", "path": "/Users/{found.Id}/Password", "body": "{\"NewPw\": \"{secret:account.password}\"}"},
    {"when": "rename", "get": "/Users/{found.Id}", "set": {"Name": "{account.user}"}, "path": "/Users/{found.Id}"}
  ],
  "where": "Jellyfin: Dashboard > Users > your admin > Password"
}
```

| Field | What |
|---|---|
| `user` / `fixed_user` | the text option holding the user name, or a name that can't change. Neither: a password alone (Deluge's web page) |
| `password` | the secret option holding the password |
| `method` | `api`: changed through the app's API with HEMB's key (`change` calls). `reinstall`: the password reaches the app only through `.env` and a one-off login container writes it before each start (qBittorrent, Deluge, Mosquitto, Radicale, NZBGet), so saving and applying is the change. `manual`: HEMB can't change it yet; the person changes it in the app (`where`) and tells HEMB |
| `rename` | the user name can change |
| `min_password`, `user_pattern`, `rules` | the app's own limits; `rules` says them in words on the tab |
| `optional` | the app runs without a login until one is set (the *arr apps) |
| `verify` | one sign-in with the kept login: `path`, `method`, `body` (JSON or form fields), `basic` (HTTP basic auth), `header` (the login header's value), `expect`, `contains`, `deny` (a Location that means no: the *arr apps' `loginFailed`), `refuse` (a body that means no: older qBittorrent's `Fails.`), or `probe` (`mqtt`); `off`: a settings object in the app's API (`path`, `field`, `equals`) that says its sign-in is turned off, asked before trying the login. Left out: the app's `login.session` |
| `change` | `api` calls, run in order with HEMB's key: `find` (a list and match; later calls use `{found.<field>}`), `get` + `set` (read an object, change fields, send it back to `path`, which can use the object's own `{found.id}`), or `method` + `path` + `body`. `when: rename` runs only when the name changes. `{account.user}` and `{secret:account.password}` are the new login; the options are still the old one |
| `where` | where to change it by hand |
| `change[].part` | with `get`: send only this field of the object, with `set` applied to it (Jellyfin's user `Policy`, to turn a locked-out account on again) |
| `reset` | a secret option (with `env`, not generated or required) asking for an offline reset. The app's compose file has a one-off login container, run before the app with the app's config folder, that does each new request once: it keeps a digest of the last one it did. HEMB sets a new random request and applies; the changed `.env` stops the app first. The container must exit 0 even when it can't reset, so the app still starts |
| `recover` | the app's own way back in, in words, shown when HEMB's copy doesn't sign in and HEMB can't reset it |
| `locked` | the HTTP status the app answers when the account is locked or turned off (Jellyfin: 403), so the tab says so |

`go test ./catalog` checks the block (options exist and have the right types, calls are complete, a method's
needs are met).

## Apps today

| App | Method | Notes |
|---|---|---|
| Jellyfin | api, reset | name and password; the API key changes it even when the old password is lost, and turns a locked-out account on again |
| Audiobookshelf | api, reset | name and password |
| Sonarr, Radarr, Lidarr, Prowlarr, Readarr | api | sets their sign-in page (Forms) with the login; none until one is set |
| qBittorrent | reinstall | name and password; its own 6-character minimum is only on its settings page |
| Deluge | reinstall | password only |
| Mosquitto (container) | reinstall | name and password |
| Radicale | reinstall | name and password; phones need the new password in their calendar account |
| NZBGet | reinstall | name and password |
| Music Assistant, Immich | manual | HEMB checks the login it keeps; change it in the app, then tell HEMB. Music Assistant takes 8 characters at least |
| Nextcloud, PhotoPrism | manual | HEMB checks the login it keeps (WebDAV, the sessions API). The password in HEMB only sets up the first start; both have a command that sets a new one |
| Duplicati | reinstall | password only |

Next: Music Assistant and Immich through their APIs, then Home Assistant users, Mealie, SABnzbd and the other apps with a login of their own. What each needs is in
[login-recovery.md](login-recovery.md).
