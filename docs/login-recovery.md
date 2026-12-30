# Getting back into an app: passwords and recovery, app by app

How each app HEMB installs keeps its passwords, how a password is changed, and how a lost admin account is
recovered, with what HEMB does about it. Researched December 2026 from each project's own docs, source code and
forums (sources at the end of each entry); "tested" means tried against the app's current image. Anything not
confirmed says "(to confirm)". The Logins tab and `hemb logins` are in [logins.md](logins.md).

**First, from HEMB.** Most lost logins never need the steps below:

1. `hemb logins` (or the Logins tab, Check every login) says which logins HEMB keeps no longer sign in.
2. `sudo hemb logins set <app>` sets a new one through the app's API with HEMB's key, which doesn't need the old
   password (Jellyfin, Audiobookshelf, the *arr apps). If the key was deleted in the app, HEMB signs in with the
   password it keeps instead and makes a new key.
3. `sudo hemb logins set <app> --reset` (the tab's Reset) when neither works, or the account is locked: HEMB stops
   the app, writes the login straight into its user store, and starts it again (Jellyfin, Audiobookshelf).
4. Apps that take their login at start (qBittorrent, Deluge, Mosquitto, Radicale, NZBGet) get the login HEMB keeps
   at every start, so `sudo hemb logins set` or a plain `sudo hemb apply` always gets you back in.
5. For the rest, the app's own way back in is below, and on the Logins tab beside the login. Then
   `hemb logins tell <app>` gives HEMB the login that works.

A general warning: never edit an app's database while it runs. Several apps keep their users in memory and write
them back (Jellyfin 10.10 and 10.11 do), so the edit is lost or the database is damaged. HEMB's reset stops the app
first; do the same by hand.

## Media servers

### Jellyfin (HEMB: api + reset; tested on 12.4)

- **Stored**: `data/jellyfin.db` (SQLite) in the config folder, table `Users`, column `Password`:
  `$PBKDF2-SHA512$iterations=210000$<salt hex>$<hash hex>` (16-byte salt, 64-byte hash, upper-case hex). Older
  accounts may still hold `$PBKDF2$` (SHA-1) hashes, which Jellyfin still accepts.
- **Change**: Dashboard > Users > the user > Password; API `POST /Users/{id}/Password` with `{"NewPw": ...}`. An
  admin's password can't be empty. An API key (Dashboard > API Keys) belongs to no user, so it changes any user's
  password without the old one: that's what HEMB uses.
- **Lockout**: after `LoginAttemptsBeforeLockout` wrong passwords the user is **disabled**, and then even the right
  password is refused (403). The setting is off for a new user, but saving the user's settings in the dashboard
  once turns it on at 3 (the page sends 0, which Jellyfin reads as 3). Turning the user on again: Dashboard >
  Users > the user > uncheck "Disable this user", or `POST /Users/{id}/Policy` with `IsDisabled: false` and
  `InvalidLoginAttemptCount: 0`, with an API key (a disabled user's own sessions are refused). HEMB's change does
  both, and the Logins tab says "locked or turned off" for a 403.
- **Lost admin password, Jellyfin's way**: on the sign-in page, Forgot Password, type the user name. This only
  works from the home network (Jellyfin's own LAN setting decides what counts), and only for a user that exists;
  otherwise no PIN file is written, and the page still says to look for one. It writes
  `passwordreset<id>.json` into the config folder (`/config` in the official image), holding a PIN like
  `B0-C8-85-4A`, valid 30 minutes. Enter it on the next page: the **password becomes the PIN exactly as typed**
  (with the dashes if you typed them; tested). Then sign in and set a real one.
- **Lost admin password, by hand**: stop Jellyfin, then in `jellyfin.db` either set `Password` to NULL (sign in
  with a blank password, then set one) or write a new hash in the format above; also set
  `InvalidLoginAttemptCount = 0`, and in `Permissions` set `Value = 0` where `UserId` is the user and `Kind = 2`
  (IsDisabled). Start Jellyfin.
- **Why the PIN or a database edit "didn't take"**: Jellyfin 10.10 and 10.11 load every user into memory at
  start and write them back, so an edit made while Jellyfin runs is overwritten; 12.x reads the database each time.
  A PIN typed without its dashes is a different password than one typed with them. A PIN request from outside the
  network Jellyfin counts as local writes no file at all.
- **HEMB's reset**: the `jellyfin-login` container (python, no network) runs before Jellyfin at every start and,
  only for a new reset request, writes HEMB's password with Jellyfin's own hash, clears the lockout and turns the
  user on. If no user has HEMB's name and there's exactly one admin, that admin is renamed to it.
- Sources: [jellyfin UserManager.cs](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Server.Implementations/Users/UserManager.cs),
  [DefaultPasswordResetProvider.cs](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Server.Implementations/Users/DefaultPasswordResetProvider.cs),
  [forum: admin password not accepted any more](https://forum.jellyfin.org/t-resetting-password-admin-password-not-accepted-any-more).

### Emby (HEMB: no login kept yet)

- Like Jellyfin (its ancestor): Forgot Password on the sign-in page from the home network writes a PIN file into
  the config folder (to confirm for current Emby), and an Emby Connect account can sign in instead.
- Source: [Emby forum: forgot password on local network](https://emby.media/community/topic/103071-forgot-password-is-not-working-on-local-network).

### Plex (HEMB: claim token only)

- Accounts are plex.tv accounts: change or reset the password at plex.tv, never on the server.
- A server that no longer knows its owner: stop it, remove `PlexOnlineToken`, `PlexOnlineUsername` and
  `PlexOnlineMail` from `Preferences.xml`, and start it with a new claim token (`PLEX_CLAIM`, from
  plex.tv/claim, valid 4 minutes) (to confirm).
- Source: [Plex forum: cannot reclaim server](https://forums.plex.tv/t/cannot-reclaim-server/877621).

### Audiobookshelf (HEMB: api + reset; tested on 2.38)

- **Stored**: `absdatabase.sqlite` in the config folder, table `users`, column `pash`: a bcrypt hash (cost 8).
  `isActive = 0` refuses the user.
- **Change**: Settings > Users > the user; API `PATCH /api/users/{id}` with `{"password": ...}` (an admin, or
  HEMB's API key).
- **Lost root password** (its FAQ): stop it, set the root user's `pash` to NULL, start it, sign in as root with a
  blank password, set a new one. The root user with no `pash` accepts only a blank password.
- **HEMB's reset**: the `audiobookshelf-login` container runs Audiobookshelf's own image (its bcrypt and sqlite3
  libraries), and for a new request writes HEMB's password and turns the user on; with no user of HEMB's name it
  renames the root user.
- Sources: [Audiobookshelf server FAQ](https://audiobookshelf.org/faq/server).

### Navidrome, gonic (HEMB: no login kept yet)

- Navidrome: `navidrome user edit --user NAME --set-password` (asks for it; run with `docker exec -it`), and
  `navidrome user create --username NAME --admin`. Check `--help` per version: flags change. The first admin is
  made on the first visit, or from `ND_DEVAUTOCREATEADMINPASSWORD`.
- Sources: [Navidrome CLI](https://www.navidrome.org/docs/usage/admin/cli/).

### Komga, Kavita, Calibre-Web (HEMB: no login kept yet)

- Komga: start it once with the options `--reset=<email> --newpassword=<password>`, then without them;
  people report trouble with it (to confirm).
- Kavita: no official reset for a lost admin; "Forgot password" needs email set up. Unofficially: stop it and look
  up the name in `AspNetUsers` (kavita.db), or start over with a new config folder.
- Calibre-Web: `cps.py -s user:password` sets a password from the command line (to confirm the path in the image).
- Sources: [Komga CLI](https://komga.org/docs/guides/cli), [Kavita discussion 3949](https://github.com/Kareadita/Kavita/discussions/3949).

## Download clients and the *arr apps

### Sonarr, Radarr, Lidarr, Prowlarr, Readarr (HEMB: api)

- **Stored**: in the app's database (users table), with the sign-in method in `config.xml` (`AuthenticationMethod`:
  Forms or Basic; `External` leaves it to a proxy). Version 4 makes a login mandatory; `None` is no longer valid.
- **Change**: Settings > General > Authentication; API `PUT /api/v3/config/host/{id}` with `username`,
  `password`, `passwordConfirmation` (HEMB does this with the API key, which never depends on the password).
- **Lost password** (Servarr FAQ): stop it, delete the `AuthenticationMethod` line from `config.xml` (make sure
  there's only one), start it: it asks for a new login.
- **Lost data**: a new database has no sign-in (`authenticationMethod` is `none`), and the app opens for anyone.
  `hemb apply` sets the one HEMB keeps again (Sonarr's `configure` steps). Tried on the real apps (December 2026): the
  name is kept in small letters and taken in any case; and Sonarr 4.0.20, Lidarr and Prowlarr 3.2 that get a sign-in
  attempt while their sign-in is off refuse every login set afterwards until they restart, so HEMB reads the setting first.
- HEMB sets the API key itself (`<APP>__AUTH__APIKEY`), so a lost password is just `sudo hemb logins set sonarr`.
- Sources: [Servarr wiki: Sonarr FAQ](https://wiki.servarr.com/sonarr/faq), [forum: v4 password reset](https://forums.sonarr.tv/t/v4-password-reset/32603).

### Bazarr, Tautulli, Jellyseerr, Ombi (HEMB: no login kept yet)

- Bazarr: `config/config.yaml`, `auth:` (`type`, `username`, `password`, hashed): stop it and set `type` to none
  to get in (to confirm).
- Tautulli: `config.ini` `http_username`, `http_password` (hashed when `http_hash_password` is on): stop it and
  clear them (to confirm).
- Jellyseerr and Ombi sign people in with their Jellyfin, Emby or Plex accounts; the owner gets back in by fixing
  that account. Jellyseerr's local users are reset by the owner under Users.

### qBittorrent (HEMB: reinstall; tested on 5.x)

- **Stored**: `qBittorrent.conf`, `Password_PBKDF2="@ByteArray(salt:hash)"` (PBKDF2-SHA512, 100,000 rounds).
  qBittorrent 5 moved the login from `[Preferences]` (`WebUI\Username`) into `[WebUI]` (`Username`) and ignores
  the old keys. qBittorrent writes its settings back when it stops, so an edit while it runs is lost.
- **Lost password**: the linuxserver image prints a temporary password in its log on a start with no password
  (qBittorrent 4.6.1 and later). HEMB's login container writes the kept password before every start instead.

### Deluge (HEMB: reinstall)

- `web.conf`: `pwd_sha1` = sha1(`pwd_salt` + password). The default is `deluge`. Stop Deluge before editing (it
  writes back). HEMB's login container writes it before every start.

### Transmission (HEMB: no login kept yet)

- `settings.json` `rpc-username`, `rpc-password` (rewritten as a salted hash `{...` on start). Transmission writes
  `settings.json` when it stops: stop it, put the new password in plain text, start it (to confirm).

### SABnzbd, NZBGet

- SABnzbd: `sabnzbd.ini` `[misc]` `username`, `password` (plain text); stop it, clear or change them, start it.
- NZBGet (HEMB: reinstall): `nzbget.conf` `ControlUsername`, `ControlPassword`; HEMB writes them at every start.
  The linuxserver image's default is nzbget / tegbzn6789.

## Home, recipes, photos, files

### Home Assistant (HEMB: its token only)

- Users live in `.storage/auth` and `.storage/auth_provider.homeassistant` (bcrypt). The owner can't be reset from
  inside Home Assistant; another admin can reset other users (Settings > People).
- **Container (Docker)**: `docker exec -it homeassistant bash`, then
  `hass --script auth --config /config change_password USER NEWPASSWORD` (`list` lists the users), then restart
  the container.
- **Home Assistant OS**: on the device's own console (not the SSH add-on), `auth reset --interactive`.
- HEMB uses a long-lived token, which doesn't depend on the password.
- Source: [Home Assistant: locked out](https://www.home-assistant.io/docs/locked_out).

### Music Assistant (HEMB: manual)

- **Stored**: `auth.db` (SQLite) in its data folder; the built-in login's hash is PBKDF2-SHA256, 100,000 rounds,
  salted with `<user id>:<server id>`. Passwords need 8 characters at least.
- **Change**: Settings > Users (an admin can set anyone's), or the `auth/user/update` command (`password`, as
  admin with `user_id`). The Home Assistant system user can't be changed.
- **Lost admin**: no reset command. As a Home Assistant app it can be opened through Home Assistant. Otherwise:
  stop it and move `auth.db` away; for 15 minutes after the next start it offers first-run setup (every user and
  token is gone), and HEMB's next apply makes its admin again (from its source; to confirm).
- Source: [music-assistant/server auth.py](https://github.com/music-assistant/server/blob/dev/music_assistant/controllers/webserver/auth.py).

### Immich (HEMB: manual)

- **Stored**: PostgreSQL, `user` table, bcrypt. Signs in with an email address.
- **Change**: Account Settings > Password; an admin under Administration > Users.
- **Lost admin**: `docker exec -it immich_server immich-admin reset-admin-password` (HEMB's container is
  `hemb-immich-immich-server-1`): it asks for a new password, or prints a random one. `immich-admin list-users`,
  `grant-admin`, `enable-password-login` help too.
- Sources: [Immich server commands](https://docs.immich.app/administration/server-commands).

### Mealie (HEMB: its token only)

- **Change**: your profile; an admin resets others. **Lockout**: 5 wrong passwords (`SECURITY_MAX_LOGIN_ATTEMPTS`)
  lock the account for 24 hours (`SECURITY_USER_LOCKOUT_TIME`); an admin unlocks it.
- **Lost password or lockout**: `docker exec -it mealie bash`, then `python -m mealie.scripts.change_password`
  (asks for the email and the new password) or `python -m mealie.scripts.reset_locked_users`. Mealie's FAQ gives
  the scripts' file path under `/opt/mealie/lib64/python3.X/`, which changes with its Python version; `-m` doesn't.
- Source: [Mealie FAQ](https://docs.mealie.io/documentation/getting-started/faq/).

### Tandoor, Grocy

- Tandoor (Django): `docker exec -it <container> python3 manage.py changepassword USER`, or `createsuperuser`.
- Grocy: the first login is admin / admin; users are reset by another user under Manage users (to confirm a
  command-line way).

### Nextcloud, PhotoPrism

- Nextcloud: `docker exec -u www-data <container> php occ user:resetpassword USER` (or with
  `--password-from-env` and `OC_PASS`). `NEXTCLOUD_ADMIN_PASSWORD` is used only on the first install.
- PhotoPrism: `docker exec -it <container> photoprism passwd [USER]`. `PHOTOPRISM_ADMIN_PASSWORD` sets the first
  admin's password (whether later changes to it apply: to confirm).

### Duplicati, Backrest, Syncthing

- Duplicati 2.1+: a password is always on; the first start without one uses a random password and logs a
  one-time sign-in link. Change: `duplicati-server-util change-password` (in the same user context, or with
  `--server-datafolder`), or start once with `--webservice-password=...` and then without it (it shows in the
  process list). The password can't be read back, only checked.
- Backrest: users are in its `config.json` (`auth.users`, bcrypt); stop it and remove them to set new ones on the
  next visit (to confirm).
- Syncthing: `syncthing generate --gui-user=USER --gui-password=PASSWORD` with Syncthing stopped (to confirm).
- Source: [Duplicati access password](https://docs.duplicati.com/configuration-and-management/duplicati-access-password).

### Mosquitto, Radicale (HEMB: reinstall)

- Mosquitto: `passwd` file from `mosquitto_passwd`; Mosquitto 2.1 runs as user 1883 and refuses a password file
  it can't read, or one others can. HEMB writes it at every start.
- Radicale: an htpasswd file (bcrypt); HEMB writes it at every start. Phones and computers then need the new
  password in their calendar account.
