# The app standard

How every program is brought into HEMB: what its catalog file must say, how it connects to other programs, and
how HEMB keeps those connections right. Every app follows it, so adding the 58th program is filling in a file, not
writing code. The field-by-field reference is [writing-components.md](writing-components.md); this page is the
shape and the rules. `go test ./catalog` enforces the rules marked **(enforced)**.

## The rule above all others: HEMB is never in the data path

HEMB **sets programs up to talk to each other directly**, through their own APIs and Home Assistant's
integrations, and then **checks that they still do**. It never proxies, relays, translates or rewrites anything
between them, and it never changes how a program works.

- After HEMB connects Sonarr to qBittorrent, Sonarr talks to qBittorrent itself, exactly as if a person had typed
  the address into Sonarr's settings. Nothing passes through HEMB, and if HEMB is stopped every program keeps
  working.
- Templates, tiers and categories are read only while HEMB is setting something up or checking it. They are data
  in the catalog, not a layer the programs go through.
- Checks are light and out of band: one small read per connection ("is the download client still in Sonarr's
  list?"), run when the person presses Check, applies a change, or on the dashboard's schedule. Never in the
  middle of a program's own traffic, and never a change.
- When a program has its own way of doing something (a backup, a library scan, a notification), HEMB turns it on;
  it doesn't build its own.

A design that would put HEMB between two programs (a proxy, a relay, a sync loop copying data between them) is
outside this standard. Find the setting in one of the programs that does it, or leave it to the person.

## Tiers and categories

Every program has a **tier**, the role it plays in a home, and a **category**, what it's about. Both are required
**(enforced)**. Templates match on tiers, and the tracker ([APP_SUPPORT.md](APP_SUPPORT.md)) and this page group by
them.

| Tier | What it is | Examples | What the standard asks of it |
|---|---|---|---|
| **platform** | what everything else runs on | Proxmox, a NAS system, Home Assistant OS | connect-only: HEMB detects it and installs onto it, never installs or removes it. None in the catalog yet |
| **hub** | ties the other programs together | Home Assistant, Mosquitto, Music Assistant, Snapcast | an API HEMB can sign in to, because most connections are made inside it (`ha-integration`) |
| **service** | a program people use directly | Jellyfin, Plex, Immich, Nextcloud, Navidrome, the Wyoming voice services | `check`, `identify`, `settings`; `login` when it has an API; a first run HEMB does itself where the program allows it |
| **acquisition** | fetches media for the services | qBittorrent, SABnzbd, Sonarr, Radarr, Prowlarr, Jellyseerr | `login` with a key HEMB generates before first start; the `/data` folder layout so downloads hardlink into the library |
| **utility** | helps around the others | Tautulli, Jellystat, Tdarr, Backrest, Glances | `check`, `settings`; its links to the program it serves |
| **device** | a player or speaker in a room | the rooted Echo, Kodi, MPD, OwnTone | `identify` (how scan finds it); usually connect-only |

Categories (hub, device, voice, media, music, photos, books, tv, automation, downloads, home, files, backup,
system) are what people see in lists **(enforced: one of these)**. Tiers are about how a program connects;
categories are about what it's for. Sonarr is tier acquisition, category automation; Jellyfin is tier service,
category media.

## 1. The catalog file

One folder per program, `catalog/components/<id>/`, with a `component.json` and its compose files. Every field is
in [writing-components.md](writing-components.md); the parts every app is judged on are these five, matching the
five areas of the tracker:

| Part | Fields | Rules |
|---|---|---|
| **What it is** | `id`, `name`, `tier`, `category`, `what`, `homepage` | id = folder name; unknown fields are errors **(enforced)** |
| **What it offers and uses** | `provides` (kind, protocol, port), `needs` (kind, protocol, why) | reuse existing kinds and protocols so programs match; every need is met by some program in the catalog **(enforced)** |
| **Setup** | `install` steps, `options`, `requires`, `network` | an `install` step is followed by a `wait-for` **(enforced)**; prefer, in order: settings passed before first start (environment, a `once` template), the program's first-run API, a `manual` step with the exact page |
| **Health** | `check`, `identify`, `login` | anything HEMB installs that answers on a port has a `check` **(enforced)**, in its own protocol where possible; `login` says how to use its API with a key |
| **Removal** | a need's `undo` steps (or its template's) | containers, data and leftovers are handled by HEMB's lifecycle ([lifecycle-and-data.md](lifecycle-and-data.md)); what a program must say is how to take its links down |

## 2. Connections: one template per type

A connection is a consumer's need met by a provider: Sonarr needs a download client, qBittorrent provides one. The
engine matches them by `kind` and `protocol`; the steps that set the consumer up come from a **connection
template**.

A template is written once per **type of connection**, not once per pair. `arr-download-client` covers Sonarr,
Radarr, Lidarr and Readarr with qBittorrent, Transmission, Deluge, SABnzbd and NZBGet: twenty routes, one file. A
new download client gets every *arr app for free by adding one line of parameters; a new *arr app gets every
download client by declaring the need.

Templates live in `catalog/connections/<id>.json`:

```json
{
  "id": "arr-download-client",
  "name": "Download client in an *arr app",
  "what": "The *arr app sends what it finds to the download client, and picks up the finished files from it",
  "consumer": {"tier": "acquisition", "protocol": "arr"},
  "need": {"kind": "download-client"},
  "params": {
    "qbittorrent": {"client": "qBittorrent"},
    "transmission": {"client": "Transmission"}
  },
  "connect": [{"verb": "manual", "url": "http://{host}:{port}/",
               "text": "In {consumer.name}: Settings > Download Clients > + > {param.client}, host {provider.host}, port {provider.port}"}]
}
```

| Field | Meaning |
|---|---|
| `consumer` | which consumers it applies to: any of `tier`, `category`, `protocol` (the consumer provides something over it), `ids`. Every field given must match |
| `need` | the need's `kind`, and optionally the `protocols` it covers (empty: every protocol of that kind) |
| `params` | values for `{param.name}`, looked up under `"*"`, then the need's protocol, then the consumer's id (later wins). A missing value is a load error **(enforced)** |
| `connect` | the steps that make the link, with the usual verbs. `{consumer.id}` and `{consumer.name}` are filled from the consumer; `{provider.host}`, `{provider.port}` and the rest of the variables at run time |
| `verify` | one light, read-only check that the link is in place |
| `undo` | the steps that take the link down again |

Rules:

- **A need either matches one template or spells out its own steps, never both**, and never two templates
  **(enforced)**. Templates are the standard; a need's own `link` is for a connection only one pair of programs
  will ever have (most Home Assistant integrations, where each is a different integration anyway).
- **Every template applies to at least one need** in the catalog **(enforced)**.
- **A link HEMB makes itself has `verify` and `undo`** **(enforced)**, for templates and for a need's own steps.
  Links through `ha-integration` are the exception for `undo`: HEMB removes any integration's config entry the same
  way, so they need no steps of their own. A `manual` link needs neither (HEMB can't check what it didn't write
  down), but should get a `verify` as soon as there's a way to read it.
- **Use the programs' own APIs and Home Assistant's integrations, with as little custom code as possible.** A link
  is data: verbs that already exist, filled from parameters. New Go code is only for a verb many templates need
  (the `api-ensure` verb below is the one built for this), never for one pair of programs.
- **A step that can't run automatically falls back to exact instructions**: a `manual` step, or the `text` and
  `url` on an automatic step for when HEMB has no key for the program yet.

When the catalog loads, each template's steps are copied into every need it applies to, so the engine, `hemb
apply` and `hemb check` work with ordinary link, verify and undo steps. `hemb plan` shows the filled-in steps.

### The `api-ensure` verb

Nearly every connection between two programs is "make sure an object with this name exists in the program, with
these values": a download client in Sonarr, an app in Prowlarr, a library in Jellyfin. One verb does that from data
(research: [app-operations](research/app-operations-2026-11-16.md) section 3.3), so no program needs a wrapper of
its own:

1. Read the program's list (`collection`) and find the object by its `match` fields.
2. Missing: build it from the program's own blank object (`schema` + `pick`, the *arr way) or from `body`, add
   the `match` and `data` fields, run the program's `test` call, then create it (`POST` to the collection, or to
   `create`).
3. There but different: change the differing `data` fields in place (`PUT collection/{id}`), after the `test` call.
4. Already right: change nothing, and still run the `test` call, so "connected" means the program itself reached
   the other one.

```json
{"verb": "api-ensure",
 "collection": "/downloadclient", "match": {"name": "{provider.name} (HEMB)"},
 "schema": "/downloadclient/schema", "pick": {"implementation": "QBittorrent"},
 "data": {"host": "{provider.host}", "port": "{provider.port}", "username": "admin",
          "password": "{secret:provider.webui_password}"},
 "test": "/downloadclient/test",
 "url": "http://{host}:{port}/settings/downloadclients",
 "text": "In Sonarr: Settings > Download Clients > + > qBittorrent, host {provider.host}, port {provider.port}"}
```

| Field | Meaning |
|---|---|
| `on` | whose API: `consumer` (default) or `provider` (Prowlarr's apps are made in Prowlarr) |
| `collection`, `match` | the list to look in, under the program's API base, and the fields that identify the object |
| `schema`, `pick` | where the program lists blank objects, and which one to start from |
| `body`, `create`, `delete` | a plain starting object, and where to create or delete when it isn't the collection |
| `data` | the values to make sure of. A data key that names one of the object's `fields` (the *arr shape) sets that field; any other key is a top-level field. Each value keeps the type the program uses (a port stays a number) |
| `test` | the program's own test call, sent the object |
| `absent` | make sure it doesn't exist: the undo |
| `items` | the answer's field holding the list, when the answer isn't a bare list (Jellyfin: `Items`); `"."` when the answer is one object of settings (*arr: `/config/host`), which has no `match` and is only ever corrected, never made or removed |
| `save` | secret option (or `login`) ← field of the object: keeps a key the program made (Jellyfin's API key) beside the config, for later runs and the steps after it. Taken from the create answer when it holds the field (Mealie shows a new token only there), else read back from the list |
| `flow` | create through the program's own setup flow instead (Music Assistant's providers): `create` starts the flow, `flow` is the call that submits each form, and each form's fields are filled from `data` by key (fields `data` doesn't name keep the program's default; a boolean or number field gets a boolean or number). A form that comes back with errors fails the step with the program's words; a step a person must do (sign in on another site, wait) gives the `url` and `text`. An object made this way is then the program's own: HEMB only checks it's there and doesn't change its settings |
| `url`, `text` | the settings page and the exact instructions, used when HEMB has no API key for the program yet |

- It signs in with the program's `login`: `header` and `format` as for `hemb login`, `base` for the API's base
  path (`/api/v3`), and the key from the generated secret `login.secret` names (HEMB passes it to the program at
  install, like `SONARR__AUTH__APIKEY`) or else the one saved with `hemb login`.
- `login.rpc` is for a program that takes every command on one call, as `{"command", "args"}` (Music Assistant:
  `POST /api`). The step's paths are then commands, with their `?query` as the arguments
  (`/config/providers?provider_domain=jellyfin`). A `delete` can name the object by a field of its own:
  `/config/providers/remove?instance_id={found.instance_id}`.
- With no key yet, `login.session` signs in with a user and password HEMB set (Jellyfin's admin, made in its
  first run) or the program's documented first-start account (Mealie's `changeme@example.com`): a sign-in call
  whose answer holds a token, used for that run only (`token_header` names the header it goes in when that isn't the
  login header: Immich). A `save` then keeps a real key. The body is JSON, or form
  fields (`username=...&password=...`) for a web-form sign-in; form values are encoded one by one.
- `{secret:consumer.<option>}` and `{secret:provider.<option>}` put one of the two programs' secret options into
  a `data` or `body` value (`{secret:<side>.login}` is the program's API key, however HEMB got it). The same works
  in an `http` step's body and an `ha-integration` step's data, so Home Assistant gets the password HEMB set in
  Jellyfin. A value HEMB doesn't have turns the step into its manual instructions; instructions say where a
  secret is kept, never the secret. They're only ever sent to the program's API: never shown, never logged, and never
  compared (APIs hand passwords back masked).
- A link made only of `api-ensure` steps checks itself: its `verify` is the same steps in check mode (one read, no
  change) and its `undo` the same steps with `absent`, last made first undone. Such a link needs neither written out.

### First runs

A program's first run (its admin account, its API key) is part of its install steps, using the program's own
first-run API where it has one, and checking first like everything else:

- An `http` step with `unless` is skipped when the program already says it's done: `{"url": ".../System/Info/Public",
  "field": "StartupWizardCompleted", "equals": "true"}`. Most first-run APIs only accept calls until the first admin
  exists, so this is what makes them safe to run again.
- A program that has no "done" field but answers its first-run call with its own status once it's done uses
  `already` instead: Music Assistant's `POST /setup` answers 409 when an admin exists, so `"already": 409` makes
  that answer "already done" rather than a failure.
- Passwords HEMB makes are `generate: true` secrets, passed in the call's body as `{secret:consumer.<option>}`, and
  given to the programs that connect to it (Home Assistant's integration) the same way.
- If the person already did the first run by hand, the steps skip, HEMB can't sign in with its own password, and
  the key step becomes "needs you" with the page to make a key and `hemb login`.

Jellyfin is the worked example: `GET`/`POST /Startup/User` and `POST /Startup/Complete` with `unless`, then an
`api-ensure` on `/Auth/Keys` that signs in through `login.session` and saves the key, then the libraries.

Mealie has no first-run API: it starts with a fixed admin (`changeme@example.com` / `MyPassword`) and its own setup
page asks the person for their email and password on first sign-in. HEMB signs in with that first-start account
once, makes its own API token (`api-ensure` on `/users/self`'s `tokens`, created at `/users/api-tokens`, saved from
the create answer), and leaves the account to the person: it's their login, and HEMB never needs it again. A
program that shows a key only once and already has one named HEMB that HEMB lost becomes "needs you": delete it
and make a new one.

## 3. Reconcile: desired state, then fix the difference

HEMB works the way Kubernetes, Ansible and Home Assistant's own integrations do: `hemb.json` says which programs are
in the home, the catalog says how they connect, and together they are the **desired state**. Every apply compares
it with what's actually there and changes only the difference.

For each route, `hemb apply`:

1. **Checks first.** `api-ensure` steps look before they change anything, and a link whose `verify` is an
   `api-ensure` step is skipped when that check passes. Either way an existing link that's right is reported as
   "already connected" and nothing is written.
2. Otherwise makes the link. A step that needs a person becomes a "needs you" item with the page to open.
3. Records a link it made itself (every step automatic and done) in the links ledger, `state/links.json` beside
   the config: which programs, the provider's address and the template, never a key.

`hemb check` runs only the read-only checks: for each route, the provider answers in its own protocol, then each of
the link's verify steps. It can run as often as wanted and never changes anything. Because each step checks before
it acts and "already configured" counts as success, running apply ten times does what running it once does.

A verify step should identify the exact link. A Home Assistant `ha-entry` check knows the integration's domain but
not which service it points at (the Wyoming entries for Piper and Whisper share a domain), so apply never skips a
link because of one; it runs the integration's setup flow, which answers "already configured" by itself.

**Left-over links.** A link in the ledger that no route wants any more (its provider was removed from the config,
or swapped for another) is listed by `hemb check` under "Left over", with the consumer's settings page. HEMB never
takes one down on its own: `hemb apply --prune` runs its `undo` steps (or says what to remove by hand when there
are none) and drops it from the ledger. `hemb remove` will do the same for one program
([lifecycle-and-data.md](lifecycle-and-data.md) section 2.5). Links a person made by hand are never in the ledger,
so HEMB never removes them.

## 4. Adding a program, step by step

1. **Research it** before writing anything: image, ports, API, login, first-run options. Record what you verified,
   and mark the rest "(to confirm)", in [protocols.md](protocols.md).
2. **Pick its tier and category** from the tables above.
3. **Write `component.json`**: what it is, `provides`, `needs`, `install` with `wait-for`, `check`, `identify`,
   `settings`, `login`. Follow [writing-components.md](writing-components.md) for each field and the folder layout.
4. **Connect it through templates.** For each need, look in `catalog/connections/` for a template that covers it:
   - It matches already: declare the need with `kind`, `protocol` and `why`, and nothing else.
   - A template is close but doesn't know this program: add its parameters to the template (`params` under its
     protocol or id).
   - No template covers this type of connection and another program will need the same: write a new template.
   - Truly one pair only: write the steps in the need itself (`link`, `verify`, `undo`).
   Do the same from the other side: programs whose needs this one now meets (a new download client is a provider
   for every *arr template).
5. **Prefer automatic to manual**, best first: a Home Assistant integration (`ha-integration`); the program's own
   API (`api-ensure`); a setting passed before first start; and only then a `manual` step with the exact page and
   the program's own words.
6. **Test**: `go test ./catalog` validates everything above, and `go test ./internal/verbs` renders the compose
   files. Update the tracker in the same commit: `go test ./catalog -run TestSupportDoc -update`.
7. **Try it** on a test machine: `hemb add <id>`, `hemb plan`, `hemb apply`, `hemb check`. Apply twice; the second
   run must change nothing.

## Status

| Piece | State |
|---|---|
| Tiers and categories in every manifest; schema rules above | done |
| Connection templates (`catalog/connections/`) | done |
| Tracker grouped by tier, with a templates table | done |
| `api-ensure` verb; reconcile in apply and check; links ledger, left-over links in check, `hemb apply --prune` | done |
| First apps: Sonarr, Radarr, Lidarr and Prowlarr get their API key from HEMB and their root folders by API; qBittorrent gets a HEMB-set login; *arr to qBittorrent/Transmission and *arr to Prowlarr are automatic; Jellyfin's libraries are added by API | done |
| Jellyfin's first run and API key by its startup API; Home Assistant's Jellyfin integration with the admin HEMB made; *arr to Jellyfin/Emby rescans (`arr-media-server-rescan`) | done |
| Mealie's API token from its first-start account; Home Assistant's Mealie integration with it. Tandoor has no Home Assistant integration and nothing else uses its API, so its first account stays the person's own setup page | done |
| Immich's first admin by its sign-up call and its API key (session token in its own header, `login.session.token_header`); Home Assistant's Immich integration with the key; PhotoPrism reads originals read-only and indexes them daily by itself; Jellyfin gets a Home videos library | done |
| Home Assistant's Sonarr, Radarr (API keys), qBittorrent (HEMB's login) and CalDAV on Radicale (the calendar login) integrations get the credentials HEMB holds; config-flow sections are filled; a link step's `when` can name the provider (`provider.id=radicale`) | done |
| NZBGet: *arr apps add it by API with the login set at install (`arr-download-client`), and Home Assistant's NZBGet integration gets that login | done |
| Deluge: HEMB sets the web password (and, on a first start, the download folder, port and Label plugin) before it starts; *arr apps add it by API | done |
| SABnzbd: HEMB sets its API key before it starts; *arr apps add it by API and Home Assistant gets the key. Every download client in the catalog is now automatic, so `arr-download-client-by-hand` is gone | done |
| Transmission: downloads go to /data/downloads/torrents from the first start (a starting settings.json) and the incoming port is fixed; no login by default on the trusted home network | done |
| Tautulli: its API key set at install (`TAUTULLI_API_KEY`) and given to Home Assistant; the Plex sign-in stays the person's | done |
| Mosquitto as its own container (`mosquitto-docker`) for installs without add-ons: a login HEMB makes, no anonymous clients, Home Assistant's MQTT integration gets it. The HA client answers a config-flow menu from the data's `_menu` and lets required fields with a default keep it | done |
| Music Assistant's first admin by its `POST /setup` (409 = already done) and sign-in by `/auth/login` (one sign-in per run, reused by every step for a few minutes). It answers plain HTTP (`POST /api`), so HEMB needs no websocket client | done |
| Music Assistant adds Jellyfin (the admin HEMB made) and Audiobookshelf (its saved API key) through its own setup flow, over its command API (`login.rpc`, `flow`) | done |
| Music Assistant's other sources: Subsonic (Navidrome, gonic) once HEMB makes their first account. Plex's setup asks for its sign-in and a library choice, and Snapcast's provider is unmaintained in Music Assistant, so both stay the person's for now. Home Assistant's Music Assistant integration signs in on Music Assistant's own page (an OAuth-style external step), so it stays a manual step that names the admin HEMB made | next |
| Home Assistant's remaining integrations with the credentials HEMB holds; then Deluge, SABnzbd, NZBGet logins | next, one app at a time |
