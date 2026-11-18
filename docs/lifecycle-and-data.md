# App lifecycle, cleanup and family files

Design, not implementation. Written 2026-11-17 in answer to isaac's questions: how HEMB will set up and take down
containers and programs, how it cleans up after itself, and how it lays out and protects the family's files
(photos, videos, recipes, contacts and important documents), including how to organize those files ahead of time so
apps only ever get them **read-only** and can't corrupt or delete them.

Inputs: the [design](design.md), the [roadmap](ROADMAP.md), and the 2026-11-16 research on
[running the apps](research/app-operations-2026-11-16.md) and [deployment setups](research/deployment-setups-2026-11-16.md).
Everything here keeps the design rule: knowledge goes in catalog data, Go only gets new generic verbs, and HEMB
never re-implements what another program does.

## TL;DR

- **Today HEMB can install but cannot take down.** Taking an app out of `hemb.json` leaves its containers running,
  and nothing ever removes old images, compose folders, secrets or app data. Updates also never happen: `docker
  compose up -d` only pulls an image that is missing, so every app stays on the version it first downloaded.
- **Proposed lifecycle:** install, update, stop, remove (data kept), purge (data moved to a trash folder, after a
  confirmed backup), with `hemb clean` for leftovers. Every one is driven by a small **ledger** of what HEMB itself
  created, so cleanup never touches anything HEMB didn't make.
- **Proposed file layout:** named **folder roles** (photos, home videos, documents, recipes, contacts, media,
  downloads...) declared in the config, which components ask for in their manifest instead of hard-coding paths.
  HEMB creates them with the right owner before any container starts, backs up the precious ones automatically, and
  uses the same table for moving data between apps.
- **Family files are a read-only vault.** Originals live in folders owned by a separate `hemb-vault` user that no
  app runs as, and are mounted `:ro` into every app. New files arrive through writable **inbox** folders and are filed
  into the vault by a person or a HEMB step, never by the apps. A short guide below says how to organize each kind
  of file ahead of time.
- **Order:** folder creation with the right owner, `hemb remove`, and leftover detection belong before the field
  test (M1); updates, purge and clean come with trusted backups (M2/S4); the vault and moving data between apps grow
  through S6, S8 and S9/S10.

---

## 1. What the code does today

Checked against `main` on 2026-11-17.

### Installing

- The `install` verb (`internal/verbs/verbs.go`) writes the component's compose file and overlays to
  `{stack_dir}/<id>/`, writes its secrets to `{stack_dir}/<id>/.env` (mode 0600), and runs
  `docker compose -p hemb-<id> -f ... up -d --remove-orphans`. Files are only rewritten when they change, so applying
  twice is safe.
- **One Compose project per app** (`hemb-<id>`), with the app's helpers (Postgres, Redis, Valkey) inside the same
  project. This is a good base for cleanup: taking one project down takes exactly that app and its helpers with it.
- `--remove-orphans` only removes containers of services that were dropped from **that app's** compose file. It
  does nothing for an app that was dropped from the config.
- `template` writes config files; with `once` it leaves a file the program owns alone.
- Existing stacks found by `hemb stacks` are never changed (`stack` in the config means connect-only).

### Updating

- There is no update step. `up -d` uses Compose's default pull behavior ("missing"), so an image already on the
  machine is reused forever. 42 of the 45 compose files have at least one image on `:latest` or with no tag, so two machines installed a month apart run
  different versions, and neither ever moves on.
- The research recommends an image lock file, a per-app update policy and a snapshot and roll-back pipeline
  ([research §5–6](research/app-operations-2026-11-16.md#5-applying-a-change-safely-reload-versus-restart)); none of
  it exists yet. The roadmap has "update available" in S4.

### Removing and cleaning up

- **There is no remove command** in the CLI or the web page. Removing a component from `hemb.json` stops HEMB from
  checking it, but its containers keep running, its compose folder and `.env` stay in `{stack_dir}`, its secrets
  stay in `secrets/`, its app data stays in `{data_dir}/<id>`, its images stay on disk, and its Compose network
  `hemb-<id>_default` stays.
- `hemb stacks` would list such a leftover project as HEMB's own (`hemb-` prefix), but nothing warns about it.
- No named Docker volumes are used: every catalog compose file uses bind mounts under `{data_dir}` or the media
  folders. That keeps data visible and easy to back up, and is worth enforcing with a catalog test.

### Files and folders

- App state goes in `{data_dir}/<id>` (one folder per app, mostly), media in `{media_dir}`, downloads in
  `{downloads_dir}` beside it, and the parent of both is mounted as `/data` in the media apps, with a hardlink check
  in `hemb check` (S1, PR #8).
- **HEMB never creates the folders.** Docker creates any missing bind-mount folder on the host **owned by root**, so
  an app running as `{puid}:{pgid}` (Jellyfin, Immich, the linuxserver images) can find its own config or library
  folder unwritable on a fresh machine.
- Family files are scattered across per-app options with overlapping defaults:

| What | Where today | App access |
|---|---|---|
| Photos | Immich `photos_dir` = `{media_dir}/photos/immich`; PhotoPrism `photos_dir` = `{media_dir}/photos`; Syncthing `{media_dir}/photos`; Jellyfin's Photos library | Immich and Syncthing read-write; PhotoPrism read-only (`:ro` and `PHOTOPRISM_READONLY`, unless `allow_uploads`); Jellyfin read-only |
| Home videos | Syncthing `{media_dir}/home-videos`; Jellyfin's Home videos library | Syncthing read-write; Jellyfin read-only |
| Recipes | inside the app: `{data_dir}/mealie`, `{data_dir}/tandoor` (Postgres + media files) | read-write |
| Contacts and calendars | Radicale `{data_dir}/radicale` (its login file sits in `{data_dir}/config/radicale`) | read-write |
| Documents and files | Nextcloud `files_dir` = `{data_dir}/nextcloud/data`; no document app in the catalog | read-write |

- Two real problems in that table:
  - **Nested writers.** Immich's upload tree (`library/`, `upload/`, `thumbs/`, `encoded-video/`) sits inside
    PhotoPrism's and Syncthing's photos folder. PhotoPrism would index Immich's thumbnails, and a Syncthing share of
    that folder would sync them to phones, or let a phone delete Immich's files.
  - **Backups copy live databases.** Backrest backs up `/hemb-data` (all of `{data_dir}`) read-only, which includes
    the Postgres data folders of Immich, Nextcloud and Tandoor while they run. A file-level copy of a running
    Postgres is not guaranteed to restore. It also backs up Immich's regenerable thumbnails and transcodes.
- Read-only for apps today: the media library in Jellyfin and Plex (`:ro`), PhotoPrism's originals (`:ro` with
  `PHOTOPRISM_READONLY`; it keeps thumbnails, sidecars and its database in `{data_dir}/photoprism`) and Backrest's
  sources. Immich's upload folder is Immich's own working store (its inbox, in vault terms); the family's originals
  join Immich as a read-only external library when folder roles land.

---

## 2. Lifecycle

### 2.1 States

```
          install                 stop                remove                  purge
(catalog) ──────► installed ◄──────────► stopped ────────────► removed ──────────────► purged
                  │    ▲     start                (containers gone,      (app data moved to
          update  │    │                           data + secrets kept)   trash, then deleted)
                  ▼    │ roll back
               updating
```

| Command | What happens | Undo |
|---|---|---|
| `hemb apply` (install) | as today, plus: create the component's folders with the right owner first, record what was created in the ledger, pin the image digest | `hemb remove` |
| `hemb update [<id>]` | snapshot, pull, recreate, wait, re-check routes, roll back if any step fails (§2.4) | automatic roll back; the old image is kept until the next good check |
| `hemb stop <id>` / `start <id>` | `docker compose -p hemb-<id> stop` / `start`; marked `"enabled": false` in the config so apply leaves it stopped | `start` |
| `hemb remove <id>` | warn about routes that break, run the app's `unlink` steps, `docker compose -p hemb-<id> down` (no `-v`, no `--rmi`), take it out of the config. **App data, secrets and the compose folder stay**, so a reinstall picks up where it left off | `hemb add <id>` + apply |
| `hemb purge <id>` | only for a removed app: require a backup newer than the removal (or an explicit "no backup" answer), move `{data_dir}/<id>`, `secrets/<id>*` and `{stack_dir}/<id>` into the trash, remove the images only it used | restore from trash until it expires |
| `hemb clean` | list leftovers with their sizes; delete only what the person ticks (§2.3) | trash for folders; images can be pulled again |

Built so far (S2): folders made before an app starts and recorded in the ledger (issue #38), and `hemb remove`
with the Remove button and the leftover list in `hemb check` (issue #39). Stop/start, update, purge and clean come later.

The web page gets the same actions on each app card (Stop, Remove, and Purge behind a typed confirmation), and the
dashboard gets a "Left over" card fed by the leftover checks.

**Never deleted by any command:** folder roles marked precious (§3), anything in a vault, anything outside the
ledger, and any stack HEMB didn't create. HEMB never runs `docker system prune`, `docker volume prune` or
`docker image prune -a`, because those would hit the person's other stacks.

### 2.2 The ledger: only clean up what HEMB made

A small file per component in HEMB's state folder (`/var/lib/hemb/installed/<id>.json`), written by the verbs as
they act:

```json
{
  "id": "immich", "project": "hemb-immich", "installed": "2026-11-20T03:10:00Z",
  "stack_dir": "/opt/hemb/stack/immich",
  "folders_created": ["/srv/hemb/immich/postgres", "/srv/hemb/immich/model-cache"],
  "templates": ["/srv/hemb/radicale/config"],
  "secrets": ["DB_PASSWORD"],
  "images": {"immich-server": "ghcr.io/immich-app/immich-server@sha256:...", "...": "..."},
  "previous_images": {}
}
```

- Only folders HEMB **created** are listed (a folder that already existed, like the person's photos, is never
  "HEMB's" to remove).
- The images map is also the lock file the research asks for: a reinstall on a rebuilt server gets the same
  versions, and an update writes the old digests to `previous_images` for roll back.
- Docker already labels every container with `com.docker.compose.project=hemb-<id>`, so containers and networks are
  found by label, not stored.
- No secret values go in the ledger, only option names.

### 2.3 Leftovers that `hemb check` reports and `hemb clean` removes

| Leftover | How it's found | Clean action |
|---|---|---|
| A running `hemb-<id>` project not in the config | `stacks.List`, `HEMB: true`, id not in config | offer `hemb remove <id>` |
| A compose folder in `{stack_dir}` with no config entry and no containers | list `{stack_dir}` one level | move to trash |
| Images only used by removed components, or `previous_images` older than one good update | ledger images, minus images any container still uses (`docker ps -a`) | `docker image rm <digest>` (Docker refuses if still in use, which is the safety net) |
| `hemb-<id>_default` networks with no containers | `docker network ls --filter label=com.docker.compose.project` | `docker network rm` (normally gone with `compose down`) |
| Secrets of purged components | `secrets/` names vs config | delete |
| App data of components removed more than N days ago | ledger + config | offer purge |
| Trash older than its retention (default 30 days) | trash folder dates | delete |
| A Watchtower-style auto-updater | image name in any container | warn only (research §6.2) |

Each line shows its size, so the person can see what cleaning gains. Trash lives at `{data_dir}/.trash/<id>-<date>/`
on the same disk, so moving into it is instant and doesn't need free space.

### 2.4 Updates go through one pipeline

Straight from the research, with the lifecycle pieces filled in:

1. Read the manifest's `update` policy (`auto` patches, `ask` minors and majors, `manual` for Immich, Nextcloud
   majors and Postgres majors, `steps` for stepwise upgrades like Jellyfin via 10.10.7).
2. Resolve the new digest (`docker pull`), and show release-note lines that say "breaking", "migration", "removed".
3. **Snapshot** the app's state: the app's own backup call where the manifest names one, otherwise stop and copy
   `{data_dir}/<id>`; for apps with Postgres, a `pg_dump` through `docker compose exec` first.
4. Recreate (`up -d` with the new digest written into the compose file), wait for the probe, re-check routes.
5. On failure: put the old digest back, restore the snapshot, recreate, and say what failed.
6. On success: record the new digest; the old image is removed by the next `hemb clean` after one more good check.

Immich and Nextcloud stay `manual`: their compose files change between versions, so an update is "fetch the
official compose for that version, show the difference, apply", as the research says.

### 2.5 Taking links down: `unlink`

Removing a provider breaks its consumers' routes, and some links leave settings inside other programs (a Home
Assistant integration, a download client inside Sonarr). The plan already knows the routes, so:

- `hemb remove` lists the routes that break and the other providers in the catalog that could take over.
- A need may have optional `unlink` steps, built from existing verbs: `http` (an *arr `DELETE /api/v3/downloadclient/{id}`)
  or `manual` with the settings page. Home Assistant integrations are removed through its own config-entry API,
  which `internal/ha` can call (a new method, not a new verb), or a manual step when there's no token.
- Without `unlink` steps the removal is still clean on HEMB's side; the person gets a "needs you" step naming
  what to delete in the other program.

### 2.6 Programs that aren't containers

Native programs, Home Assistant OS and apps in existing stacks are connect-only (S2). HEMB never uninstalls them;
`hemb remove` only drops them from the config and runs `unlink`. The Echo speech bridge has its own installer, so
its removal is a manual step pointing at the runbook.

---

## 3. Files and folders

### 3.1 Folder roles

Today every component invents its own paths through options (`photos_dir`, `files_dir`, `backup_dir`). Proposed:
the config names the family's folders once, by **role**, and components ask for roles.

```json
"folders": {
  "media":       {"path": "/srv/hemb/data/media"},
  "downloads":   {"path": "/srv/hemb/data/downloads"},
  "photos":      {"path": "/srv/family/photos",      "vault": true},
  "home_videos": {"path": "/srv/family/home-videos", "vault": true},
  "documents":   {"path": "/srv/family/documents",   "vault": true},
  "recipes":     {"path": "/srv/family/recipes",     "vault": true},
  "contacts":    {"path": "/srv/family/contacts",    "vault": true},
  "inbox":       {"path": "/srv/family/inbox"}
}
```

A role says: where it is, who owns it, whether it is **precious** (irreplaceable: always backed up, never purged;
every vault role is precious, movies and TV are not by default), whether it must be on local disk, and whether it
is a vault (§3.2). Defaults point at today's paths (`media` = `{media_dir}`, `photos` = `{media_dir}/photos`), so
existing installs don't move anything.

A component's manifest declares what it mounts:

```json
"folders": [
  {"role": "photos",      "mount": "/photos",  "access": "ro"},
  {"role": "inbox",       "mount": "/upload",  "access": "rw", "sub": "photos/{person}"},
  {"state": "postgres",   "mount": "/var/lib/postgresql/data", "owner": "image", "local_disk": true,
   "dump": {"cmd": ["pg_dump", "-U", "postgres", "immich"]}}
]
```

From that the engine:

- writes the volume lines (so compose files say `{folder.photos}` instead of an option), which gives the research's
  mount table for path translation (§4.4 there) for free;
- **creates every folder before `compose up`**, owned by `{puid}:{pgid}` (mode 2775, so new files keep the group),
  except `owner: "image"` folders such as Postgres's, which HEMB creates empty and leaves to the image;
- refuses an `rw` mount of a vault role (a catalog test enforces it), and refuses `local_disk` state on a network share;
- builds Backrest's plan from the precious roles plus each app's state, with `dump` commands run as Backrest
  pre-backup hooks and regenerable folders (`thumbs`, `encoded-video`, caches) excluded, replacing today's fixed
  `backup_paths` string;
- gives migrate and "move between apps" (§3.5) one table of where everything is.

### 3.2 The vault: family originals that apps can only read

isaac's requirement: originals should be organized ahead of time in a way that lets apps have them read-only, so
nothing can corrupt or delete them. Three layers, each enough on its own for the common mistakes:

1. **Ownership.** Vault folders and files belong to a separate user and group, `hemb-vault`, which **no container
   runs as**. Folders 0755, files 0644. Every app runs as `{puid}:{pgid}` (the media user), so even a mistaken
   read-write mount can't change or delete a file. HEMB creates the user and sets the owner when the vault is set
   up, and `hemb check` reports any file in a vault that isn't owned by it.
2. **Read-only mounts.** Every app gets vault roles as `:ro`. Containers that run as root (a few images still do)
   can't write through a read-only mount either.
3. **Snapshots and backups.** On Btrfs or ZFS, HEMB offers read-only snapshots of the vault (daily, kept 30 days);
   on ext4 or a NAS share, the Backrest backup is the copy. Backups are where "deleted by a person" is undone.

**How new files get in.** Apps never write into the vault. Each person and each source gets an **inbox** folder
that apps and phones may write to (`inbox/photos/<person>`, `inbox/documents/scanner`). Filing from inbox to vault is
a separate, deliberate step:

- **By a person**, from the dashboard's "To file" card or the file share: move a file into the right vault folder.
  The inbox share is writable for the family, the vault share is read-only except for one admin login.
- **By a HEMB step** (`hemb file`, scheduled): moves inbox files into the vault by the rules in §3.3 (for photos,
  by the date taken), as the `hemb-vault` user, never overwriting (a name clash gets `-2`), and leaves anything it
  can't place in the inbox with a note. This is a new generic verb, `file`, because no existing program does
  "move into a read-only tree with an owner change" safely. It reads dates from file names and, for photos,
  from EXIF through `exiftool` in a one-off container, rather than parsing EXIF in Go.

### 3.3 How to organize each kind of file ahead of time

This is the part to hand to the family, and it becomes a page in the Help tab. The rules are chosen so that every
app in the catalog can read the folder as it is, without importing or rewriting anything.

**General rules for every vault folder**

- One folder per kind of file, at the top: `photos`, `home-videos`, `documents`, `recipes`, `contacts`.
- Names use letters, numbers, spaces, `-` and `_` only. No `:` `?` `*` `"` `<` `>` `|` (they break SMB and Windows
  copies). Dates are written `YYYY-MM-DD`, so names sort in time order.
- No app's own folders inside the vault (no `thumbs`, `.photoprism`, `@eaDir`, `.stfolder`, `Thumbs.db`). Apps keep
  their working files in their own state folder.
- Keep originals as they came off the device. Edited copies sit beside the original with `-edit` in the name.

**Photos** (`photos/`)

```
photos/
  2024/
    2024-07-04 Lake trip/
      IMG_1234.HEIC
      IMG_1234-edit.jpg
    2024-12-25 Christmas/
  2025/
  Scans/
    Grandma album 1/
```

- Year, then `YYYY-MM-DD Event` folders. Loose photos with no event go in `YYYY/YYYY-MM-DD/`.
- Keep the phone's HEIC/RAW plus any JPEG it made, and the sidecar files (`.xmp`, `.aae`) next to them.
- Read by: Immich as an **external library** (read-only), PhotoPrism as its originals folder with its read-only
  setting on, Jellyfin as a home-videos/photos library. New phone photos go to the inbox (Immich's upload folder or
  Syncthing's), and get filed by date.

**Home videos** (`home-videos/`)

- Same as photos: `YYYY/YYYY-MM-DD Event/`. Converted tapes go in `Tapes/<label>/`.
- Read by Jellyfin and Plex as a "home videos" library, and by Immich's external library.

**Documents** (`documents/`)

```
documents/
  Identity/        passports, birth certificates, social security cards (scans)
  Medical/<person>/
  House/           deed, mortgage, insurance, warranties
  Money/<year>/    taxes, statements
  Vehicles/<car>/
  School/<person>/
  Legal/           wills, power of attorney
```

- Name files `YYYY-MM-DD What it is.pdf` (`2025-04-10 Tax return.pdf`). Scans as PDF, one document per file.
- Read by a document app (Paperless-ngx, to be added to the catalog) through a read-only mount for search, with its
  own copy in its state folder. Scanners and phone uploads go to `inbox/documents/`.
- These are the files a backup most needs to cover. They also belong in the off-site backup (SFTP or a second
  machine), not only on a USB drive in the same house.

**Recipes** (`recipes/`)

- One file per recipe, in a format any recipe app imports: Mealie or Tandoor export files, or plain Markdown
  `Recipe name.md` with the ingredients and steps, photos beside it with the same name.
- Recipe apps keep their working copy in their own database, because editing recipes is what they are for. The
  vault holds the **exported** copy: a scheduled HEMB step asks the app for its export (Mealie and Tandoor both have
  one *(exact API to confirm)*) and files it into `recipes/exports/<app>/<date>/`.

**Contacts and calendars** (`contacts/`)

- One `.vcf` file per person or one `contacts.vcf` per family member, and one `.ics` per calendar.
- Radicale stores contacts and calendars as these same plain files and needs to write them, so it keeps its working
  copy in its state folder; a scheduled export copies them into `contacts/exports/<date>/`. Phones talk to Radicale
  over CardDAV and CalDAV, so changing the server later is a matter of pointing the phones at the new address.
- The voice assistant's "message a phone" contacts (S8) should read from Radicale over CardDAV rather than a
  separate contacts file, so there is one list.

The pattern for apps whose job is editing (recipes, contacts, a document app's tags): **the app owns a working copy,
the vault owns read-only exports and originals**, and a restore can always rebuild the app from the vault.

### 3.4 Permissions

- One media user (`{puid}:{pgid}`) for every app, as S1 set up. Folders HEMB creates are owned by it, mode 2775;
  linuxserver images get `UMASK=002` so files they write stay group-writable for the other apps.
- One vault user (`hemb-vault`) that owns the vault and that nothing runs as.
- Database folders keep the owner their image sets (Postgres uses its own uid); HEMB never chowns them.
- Network shares: the NFS/SMB mount (S6) maps to the same ids on every machine, and the vault share is exported
  read-only to app hosts.
- `hemb check` reports: a folder an app must write but can't, a vault file not owned by the vault user, a vault
  mounted read-write anywhere, and a root-owned folder under a role.

### 3.5 Moving data between apps

Folder roles make most moves free: a new photo app is pointed at the same `photos` vault folder, read-only, and
the old one is removed (not purged) once the person is happy. For data that lives inside an app, each manifest
declares what it can export and import, by standard format where one exists:

```json
"transfer": {
  "export": [{"format": "vcard", "verb": "http", "url": "..."}],
  "import": [{"format": "vcard", "verb": "http", "method": "PUT", "url": "..."}]
}
```

| Kind | Common format | Example moves |
|---|---|---|
| Photos and videos | the folder itself | Immich ↔ PhotoPrism: same vault folder; Immich albums and faces do not carry over |
| Contacts, calendars | vCard, iCalendar | Radicale ↔ Nextcloud |
| Recipes | each app's export, or schema.org Recipe | Tandoor → Mealie (Mealie's migration supports Tandoor *(to confirm)*) |
| Documents | the folder, or Paperless-ngx's exporter | folder → Paperless-ngx |
| Media libraries | the folder, plus watch state | Plex → Jellyfin, already planned in S9/S10 |

`hemb move <kind> <from> <to>` would: export, import, compare counts, run `hemb check`, and keep the old app
(stopped) until the person confirms, then `hemb remove` it. Same rules as migrate: the source is never deleted
before the target is checked.

---

## 4. Where the pieces go in the roadmap

| Piece | Sprint | Why there |
|---|---|---|
| Create role folders with the right owner before `compose up`; catalog test "no named volumes" | **S2** (or a small S1 follow-up) | A fresh install on the rebuilt media server (the field test) hits the root-owned folder problem |
| `hemb remove` (down, keep data), "Left over" warnings in `hemb check`, the ledger (first version) | **S2**, before the field test | The field test will add and remove apps; today removal leaves containers running |
| Folder roles in the config and manifests; fix nested photo writers (Immich uploads out of the shared photos folder) | **S2/S3** | Changes catalog paths; best done before v0.1.0 freezes them |
| Mount-ready gate uses roles marked on a network share | **S3** | Already planned there |
| Backrest plan built from precious roles; `pg_dump` hooks; exclusions | **S4** | "Backups you can trust" |
| Image lock (ledger digests), update policy, `hemb update` with snapshot and roll back | **S4** | Extends "update available", and needs trusted backups first |
| `hemb purge`, trash, `hemb clean` | **S4** | Deleting data should only come after backups are proven |
| Vault: `hemb-vault` user, read-only mounts, inboxes, `file` verb, "To file" card, organizing guide in Help | **S4–S6** | Vault setup in S4 next to backups; shares and multi-machine ids in S6 |
| `unlink` steps and route warnings on remove | **S5** | Comes with hosts and cross-machine routes |
| Contacts from Radicale for the voice assistant; Paperless-ngx component | **S8** | Already the voice-extras sprint; catalog-only work |
| `transfer` blocks and `hemb move` | **S9–S10** | Same machinery as migrate |
| Roles mapped to Unraid shares, Synology shared folders, TrueNAS datasets (snapshots there) | **S12** | NAS presets |

## 5. Decisions (isaac, 2026-11-17)

isaac accepted the proposal as written. That settles the four open questions:

1. **Vault location:** a separate tree, `/srv/family` by default, so it can be its own disk or share. Existing
   installs keep working: the `photos` role defaults to today's path until the person moves it.
2. **Filing:** both, as proposed. The dashboard's "To file" card lists what is in the inboxes for a person to sort,
   and the scheduled `file` step files photos and home videos by date. Anything it can't place stays in the inbox.
3. **M1 scope:** folder creation with the right owner, `hemb remove` and leftover warnings move into **S2**, before
   the field test (added to the [roadmap](ROADMAP.md#s2-existing-setups-and-the-field-test-kit-nov-30--dec-11)).
4. **Trash retention:** 30 days by default.

Since this doc was written, the [app standard](APP_STANDARD.md) added a links ledger (`state/links.json`), `undo`
steps on connections and `hemb apply --prune`. Those cover §2.5: removing an app takes its links down through the
same `undo` steps, and the component ledger in §2.2 sits beside the links ledger rather than replacing it.
