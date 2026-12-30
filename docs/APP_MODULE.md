# The app module blueprint

Design approved by isaac 2026-12-06; the schema, the blueprint test, the tracker areas, `change: fixed` and
`remove` steps are built (see Build order). Written 2026-12-06 in answer to isaac: "a standard blueprint where there are
modules for each app and how it is configured, set up, modified, reinstalled, removed, and integrated in other
systems like HA."

Short version: **the module already exists.** It's the folder `catalog/components/<id>/`, and most of the answers
are already in its `component.json`. What's missing is (1) one fixed list of the questions every module answers,
so "is this app done?" has one meaning, (2) four answers that have no home today (how a change is applied, how it
updates, what its data is, and its integrations living in the app's own module), and (3) a test and a tracker that
show, per app, which answers are missing. Nothing here replaces what's built: every manifest keeps loading as it
is, and each new field is optional until its app's turn comes.

Rules this keeps: knowledge is catalog data, not Go; as few custom wrappers as possible (the existing verbs:
`api-ensure`, `ha-integration`, `ha-expose`, `http`, `template`, `manual`...); needs are matched to provides; one
HEMB manages every node; anything a person does by hand can be a step; and HEMB is never in the data path
([APP_STANDARD.md](APP_STANDARD.md)).

## 1. One module, nine questions

Every app's module answers the same nine questions, in this order. The first column is what the person asked for;
"today" is what the manifest already has; "new" is what this design adds.

| # | Question | Today (fields in `component.json`) | New | Who uses it |
|---|---|---|---|---|
| 1 | **What is it?** | `id`, `name`, `tier`, `category`, `what`, `homepage`, `notes` | | lists, tracker |
| 2 | **Where can it run?** | `requires` (CPU, RAM, disk, GPU), `profile`, `guest` (Proxmox LXC/VM, own guest, passthrough), `network` | | planner, Proxmox wizard, `hemb machine` |
| 3 | **How is it configured?** | `options` (answers, secrets, overlays), `account` (the person's login), `settings` (its page), `help` | each option says how a change reaches the running app: `change` (§2.1) | `hemb setup`/`add`, Logins tab, Help tab |
| 4 | **How is it set up?** | `folders`, `install` steps (compose, `wait-for`, first run by API, `manual` first-run steps), `boot_units` | | `hemb apply` |
| 5 | **How is it checked?** | `check`, `identify`, `login` | | `hemb check`, `hemb scan`, adopt |
| 6 | **How is it modified?** | `hemb options` re-applies everything; `account.change`; settings inside the app as `api-ensure` install steps | option `change`; settings HEMB keeps in the running app grouped as `configure` steps (§2.1) | `hemb options`, `hemb apply`, web page |
| 7 | **How is it updated and reinstalled?** | nothing (every image is `:latest`, never pulled again) | `data` (§2.3) and `update` (§2.2) | `hemb update`, reinstall, move to another node, backups |
| 8 | **How is it removed?** | `undo` on its links; `hemb remove` (containers down, data kept, ledger) | `data` says what purge may delete and what it must keep; `remove` steps for anything outside its containers (§2.4) | `hemb remove`, `purge`, `clean` |
| 9 | **How does it fit with other systems?** | `provides`, `needs` with `link`/`verify`/`undo`, connection templates, `transfer` (migrate). Home Assistant links are written in **Home Assistant's** module | `integrations`: an app's links into Home Assistant, Music Assistant and voice written in **the app's own** module (§2.5) | `hemb apply`, `hemb check`, voice |

A module is **complete** when each question that applies to it has an answer, automatic where the program allows
it and a `manual` step with the exact page where it doesn't. "Doesn't apply" is an answer too (a device HEMB never
installs has no update), and the module says so in one word rather than leaving the field out (§3).

## 2. What's new

### 2.1 Modify: how a change reaches the running app

Today `hemb options jellyfin gpu=intel-amd` saves the answer, and the next apply re-renders the compose files and
runs `compose up -d`, which recreates the container. That's right for most options, but not all: a password that
reaches the app only through a login container needs a restart; a setting the app keeps in its own database needs
an API call and no restart at all; and some answers can't change after the first start (a database's folder).

Each option gets an optional `change`:

| `change` | What apply does when the answer changes | Example |
|---|---|---|
| `recreate` (default) | re-render the compose files, `up -d` | `gpu`, ports, folders |
| `restart` | `compose restart` (the files didn't change, the `.env` did) | logins with `account.method: reinstall` |
| `steps` | run the module's `configure` steps that use the option; no restart | a library path Jellyfin keeps in its database |
| `fixed` | refuse: "can't change after the first start", with what to do instead (reinstall, move data) | Immich's upload folder, a database's folder |

Built: `fixed` (`hemb options` and the Help tab refuse a new value once HEMB has installed the app). `recreate`,
`restart` and `steps` are recorded for the tracker; apply already re-runs every step and Compose recreates a
container whose files or `.env` changed, so they behave the same today.

Settings HEMB keeps inside the running app (Jellyfin's libraries, an *arr app's root folder) are `api-ensure`
steps at the end of `install` today. The blueprint names them: they move to a `configure` list, which runs on every
apply after `install` and alone on a `change: steps` option. Same verbs, same idempotent check-first behaviour,
nothing new to learn; the only gain is that "set it up" and "keep its settings right" are two readable lists. The
loader treats a module without `configure` exactly as now.

### 2.2 Update

The pipeline is already designed in [lifecycle-and-data.md §2.4](lifecycle-and-data.md#24-updates-go-through-one-pipeline)
(pin digests in the ledger, snapshot, pull, recreate, re-check, roll back). The module gives it what it needs:

```json
"update": {
  "policy": "ask",
  "before": "backup",
  "path": [{"from": "<10.10.7", "to": "10.10.7", "why": "10.11 migrates the database one way; it must start from 10.10.7"}],
  "notes": "https://github.com/jellyfin/jellyfin/releases"
}
```

`policy`: `auto` (patches only), `ask` (default), or `manual` (Immich, Nextcloud majors: show the new official
compose file and let the person apply it). `before`: `backup` (the `data` block's backup, §2.3), `stop`, or
nothing. `path`: versions an upgrade must stop at. HEMB still never installs an auto-updater.

### 2.3 Data: what makes reinstall, move, backup and purge safe

Reinstalling (same machine, a rebuilt machine, or another Proxmox node) is "install again and keep the data", so a
module has to say what its data is. Today only the ledger knows which folders HEMB made, not what they hold.

```json
"data": [
  {"path": "{data_dir}/jellyfin/config", "is": "state", "backup": true},
  {"path": "{data_dir}/jellyfin/cache", "is": "cache"},
  {"path": "{data_dir}/immich/postgres", "is": "database", "dump": ["pg_dumpall", "-U", "postgres"]}
]
```

| `is` | Meaning | Backup | Purge | Reinstall / move |
|---|---|---|---|---|
| `state` | the app's settings, accounts, watch history | yes | to trash | copied |
| `database` | a database's live files: never copy them while it runs | its `dump` | to trash | dump, then restore |
| `cache` | rebuilt by the app (thumbnails, transcodes) | no | deleted | left behind |
| `user` | the person's own files (rare: most apps read them from a folder role, :ro) | yes | **never** | stays |

A program that keeps nothing (Glances) says so with an empty list, `"data": []`; leaving `data` out is a gap.

With that, one meaning for each word:

- **Reinstall** = `remove` (data kept) + `apply`. First-run steps already skip when the app says it's done
  (`unless`, `already`), so the app comes back as it was. A test checks every first-run step has one (§3).
- **Move** (another node or machine) = backup by `data`, install there, restore, re-run `configure` and the
  links (their `{provider.host}` changed), then remove the old one. One HEMB does it through the node's agent or
  Proxmox; no second HEMB.
- **Adopt** (found by `hemb scan`, installed by someone else) = `identify` + `login`, no install; `data` and
  `update` don't apply until HEMB takes it over.

### 2.4 Remove

`hemb remove` already stops the containers, keeps the data and lists the links that break. The module adds:

- `remove`: steps for what lives **outside** its containers: a Home Assistant package file it copied, a systemd
  unit (the Echo speech bridge), a share it asked for. Usually empty.
- Purge (not built yet) reads `data`: trash for `state` and `database`, delete `cache`, never `user`.
- Link `undo` stays where it is; `api-ensure` links and Home Assistant integrations already undo themselves.

### 2.5 Integrations live in the app's own module

Today all 25 of Home Assistant's links (Jellyfin, Music Assistant, Mealie, the *arr apps, the voice services...)
are written in `catalog/components/home-assistant/component.json`. So Jellyfin's module doesn't say how Jellyfin
joins Home Assistant, every thread that touches any app's HA link edits the same file, and a new app means editing
two modules.

The blueprint moves each app's links into the hubs into that app's module, under `integrations`, keyed by the
system it joins:

```json
"integrations": {
  "home-assistant": {
    "why": "Browse and control the media library",
    "link": [{"verb": "ha-integration", "domain": "jellyfin",
              "data": {"url": "http://{provider.host}:{provider.port}",
                       "username": "{provider.opt.admin_user}", "password": "{secret:provider.admin_password}"}}],
    "verify": {"verb": "test", "probe": "ha-entry", "domain": "jellyfin"}
  },
  "music-assistant": {
    "why": "Play your own music library",
    "link": [{"verb": "api-ensure", "collection": "/config/providers?provider_domain=jellyfin", "...": "..."}]
  },
  "voice": {
    "phrases": "home-assistant/packages/hemb_media.yaml#movie",
    "needs": ["home-assistant", "music-assistant"]
  }
}
```

- It's data only. When the catalog loads, each entry becomes a need on the hub, met by this app, exactly as
  connection templates are copied in today, so the engine, apply, check, remove and the ledger don't change.
  `{provider.*}` is the app, `{consumer.*}` the hub, as now.
- **One place per connection** stays enforced: a link is in the app's `integrations`, or a template, or a hub's
  own `needs`, never two.
- Many-to-many links (every *arr app to every download client) stay connection templates; `integrations` is for
  "this app into that hub".
- `voice` names the Home Assistant phrases that use the app and the hubs they need, so the voice wizard and the
  tracker can say "Jellyfin works by voice" or "needs Music Assistant first".
- Home Assistant's own module keeps only what is Home Assistant's (its install, check, token, Assist pipeline).

They move **one app at a time**, during that app's turn, so each move is a small diff and the tracker shows it.

## 3. How "done" is checked

- `go test ./catalog` gets a blueprint test: every module answers the nine questions or says `"n/a"`; options
  that can't change say `change: fixed`; every first-run `http` step has `unless` or `already` (so reinstall is
  safe); every `database` in `data` has a `dump`; every installed app has `data` and `update` once its turn is done.
  Apps not yet through their turn are on an allow-list in the test, which shrinks one line per app.
- The tracker ([APP_SUPPORT.md](APP_SUPPORT.md)) gains three areas, **Modify**, **Update** and **Reinstall**, beside
  Setup, Settings, API, Removal and Integration, and an Integration breakdown per hub (Home Assistant, Music
  Assistant, voice). Still generated from the manifests.
- A short per-app checklist in [writing-components.md](writing-components.md) follows the nine questions, so an
  app's turn is "go down the list until every line is answered".

## 4. Build order

Small PRs, each one keeping every existing manifest valid. The shared files that conflicted before
(`internal/ha/hatest/hatest.go`, `docs/APP_SUPPORT.md`, the catalog loader) are touched by as few of them as
possible, and each is brought up to date with `main` before it's called ready.

1. **This document** (review). Done.
2. **Schema** (done): `integrations`, `configure`, option `change`, `data`, `update`, `remove` in the catalog loader, with
   validation and `integrations` turned into hub needs at load. No manifest changes yet. Includes the blueprint
   test with every app on the allow-list.
3. **Tracker** (done): the three new areas, and "Module:" gaps per program. The per-hub breakdown comes with the
   first apps whose links move.
4. **Engine** (done): `configure` is folded in after `install` when the catalog loads, `hemb options` and the Help
   tab refuse a `fixed` option's change, and `hemb remove` runs the module's `remove` steps before the containers
   go down.
5. **First app, end to end: Jellyfin** (done): the center of the media preset. Its Home Assistant and Music
   Assistant links moved into its `integrations`, its libraries are `configure` steps, and it has `data` and an
   `update` policy with the 10.10.7 stop. It's off the pending list.
6. **The other apps** (done): the download group one at a time, then the rest together. Only the hubs (Home Assistant,
   Music Assistant) and the voice programs are left on the pending list. Update, purge and move become commands when their app turns need
   them ([lifecycle-and-data.md](lifecycle-and-data.md) order).

**With the voice thread:** it's encoding the Music Assistant, Home Assistant and Echo fixes as catalog steps right
now. Those steps stay valid as they are. The only change in `home-assistant/component.json` and
`music-assistant/component.json` is Jellyfin's turn taking out the two Jellyfin needs it moved; the voice components
and the hubs' other links wait until that thread has merged, and moving them is their own app turn.

## 5. Questions for isaac

1. **Integrations in the app's module** (§2.5), or keep writing them in Home Assistant's module? Recommended: the
   app's module, so each module is whole and parallel work stops colliding in one file.
2. **First app:** Jellyfin (recommended, as above), or another?
3. **Tracker:** add Modify, Update and Reinstall as areas (recommended), or keep the five and fold them in?
