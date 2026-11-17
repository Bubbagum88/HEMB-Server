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
  (see the `api-ensure` verb below), never for one pair of programs.
- **A step that can't run automatically falls back to exact instructions**: a `manual` step, or the `text` and
  `url` on an automatic step for when HEMB has no key for the program yet.

When the catalog loads, each template's steps are copied into every need it applies to, so the engine, `hemb
apply` and `hemb check` work with ordinary link, verify and undo steps. `hemb plan` shows the filled-in steps.

### The `api-ensure` verb (next step)

Nearly every connection between two programs is "make sure an object with this name exists in the program, with
these values": a download client in Sonarr, an app in Prowlarr, a library in Jellyfin. One verb does that from data
(research: [app-operations](research/app-operations-2026-11-16.md) section 3.3): read the program's list, find the
object by name, create it if it's missing, update it if it differs, and run the program's own test call. Run in
check mode it is the template's `verify` (one read, no change); run with `absent` it is the `undo`. It signs in
with the program's `login`. It lands with the reconcile flow below and turns the *arr, Prowlarr and Jellyfin
links from manual into automatic.

## 3. Reconcile: desired state, then fix the difference

HEMB works the way Kubernetes, Ansible and Home Assistant's own integrations do: `hemb.json` says which programs are
in the home, the catalog says how they connect, and together they are the **desired state**. Every apply compares
it with what's actually there and changes only the difference.

For each route, `hemb apply`:

1. **Checks first** with the link's `verify`. If the link is already in place, nothing is changed and the step
   reports "already connected".
2. Otherwise runs the `connect` steps. A step that needs a person becomes a "needs you" item with the page to open.
3. **Checks again**, and reports the route as connected, waiting on the person, or broken (with the side that's
   broken and its settings page).

`hemb check` runs only the first part, the read-only checks, so it can be run as often as wanted and never changes
anything. Because each step checks before it acts and "already configured" counts as success, running apply ten
times does what running it once does.

Links HEMB made that are no longer wanted (a provider removed, or swapped for another) are reported as left
over. They're taken down with their `undo` steps when the program is removed (`hemb remove`, see
[lifecycle-and-data.md](lifecycle-and-data.md) section 2.5), never silently.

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
| Connection templates (`catalog/connections/`), first two: `arr-download-client`, `prowlarr-arr-app` (still manual steps) | done |
| Tracker grouped by tier, with a templates table | done |
| `api-ensure` verb; reconcile in apply and check; left-over links reported | next |
| *arr, qBittorrent and Jellyfin links converted to `api-ensure` | after that, one app at a time in the tracker's order |
