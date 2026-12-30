# Writing a component

A component is a folder `catalog/components/<id>/` with a `component.json` and any files its steps use.
The rules every app follows (tiers, connection templates, reconcile, and HEMB never sitting between programs) are
in [APP_STANDARD.md](APP_STANDARD.md); this page is the field reference.
No Go code. `go test ./catalog` validates every component (unknown fields, verbs and probes, missing files,
needs nobody can meet), and CI runs it on every push.

## Checklist

1. **id** = the folder name, lowercase with dashes.
2. **name, category, what**: what a person sees. `category`: hub, device, voice, media, music, photos, books,
   tv, automation, downloads, home, files, backup or system. **tier**: the role it plays, one of platform, hub,
   service, acquisition, utility or device ([APP_STANDARD.md](APP_STANDARD.md#tiers-and-categories)).
3. **provides**: every endpoint others can use: `kind` (what it is), `protocol` (how to talk to it), `port`.
   Reuse existing kinds and protocols so it matches what's already in the catalog: `stt`, `tts`, `wake` over
   `wyoming`; `mqtt`; `media-library` over `jellyfin`; `music` over `music-assistant`; `calendar` over `caldav`;
   `voice-hub` over `http`.
4. **needs**: what it uses from others, each with a `why`. When a connection template in `catalog/connections/`
   covers the need (an *arr app's download client, its Prowlarr link), that's all: the template supplies the steps.
   Otherwise give `link` steps that connect it (prefer `ha-integration` when Home Assistant has an integration for
   it, otherwise `manual` with the exact settings page), `verify` when the consumer side can be checked, and `undo`
   when the link is automatic. Give an integration the login HEMB holds for the provider (`{secret:provider.login}`,
   `{secret:provider.<option>}`, `{provider.opt.<option>}`); when only one provider of that kind has it, a step's
   `when` can name it (`"when": "provider.id=radicale"`), with a second step for the others. See [APP_STANDARD.md](APP_STANDARD.md#2-connections-one-template-per-type).
5. **install** (only if HEMB can install it): an `install` step with a `compose.yaml` next to the manifest, then
   `wait-for`, then any `manual` first-run step (create an account, pick folders).
6. **check**: a probe that proves it's up, in its real protocol when possible (`wyoming`, `mqtt`), else `http`.
7. **settings**: its settings page `url`, or a `note` saying where settings live when there's no page.
8. **requires**: `x86_v2` if it needs a 2012+ x86 CPU, `arch` if not every architecture has a build, and the
   resource figures every installed app must give (`go test ./catalog` checks): `ram_mb` (typical), `ram_peak_mb`,
   `cpu`, `disk_mb`, `grows` and `gpu`, plus `machine_ram_mb`, `cores`, `swap_mb` and `when` (figures per option
   value) where upstream asks for them, and a `source`. Optionally `profile` beside `requires`. Field meanings and
   the generated table: [APP_RESOURCES.md](APP_RESOURCES.md); regenerate it with
   `go test ./catalog -run TestResourcesDoc -update`.
9. **identify**: how `hemb scan` recognizes it on the network without a login. Ports are shared (8080, 8096,
   9000...), so it asks and looks for words only this program says:
   - `"probe": "http"` with a `path` and `contains` words. The text searched is the `Server` and
     `WWW-Authenticate` headers plus the page, so a login challenge (`realm="NZBGet"`) counts.
     For JSON-RPC programs add `"method": "POST"` and a `body` (Kodi: `JSONRPC.Ping` → `pong`).
   - `"probe": "line"` for text protocols: reads the first line, optionally after sending `body`
     (MPD greets with `OK MPD`; Lyrion's CLI answers `version ?`).
   - `wyoming`, `mqtt`, `esphome`: the protocol answering is the proof; `contains` narrows it (Wyoming service names).
   - `excludes` rules out a look-alike (Emby excludes "Jellyfin").
   Ports, endpoints and auth for common programs are researched in [protocols.md](protocols.md).
9b. **boot_units** (optional): for a program that runs as a system service instead of in Docker, the systemd units
   that bring it back after a power cut (`["echo-stt-bridge"]`). `hemb check` tests that each is enabled when the
   program runs on HEMB's own machine ([power-cut-recovery.md](power-cut-recovery.md)).
10. **options** (installable components): the choices made when installing, asked by `hemb setup`/`hemb add`
    and changed later with `hemb options <id> name=value`. Each has a `name` (becomes `{name}` in the compose
    file), a `label` (the question), a `type` and usually a `default` (may use `{media_dir}` and friends):
    - `path`, `text`, `number`, `bool`, `choice` (with `choices`).
    - `overlay`: value → an extra compose file layered on with `docker compose -f a -f b`. Use it for anything
      that adds or changes services: hardware transcoding (`compose.gpu-intel-amd.yaml`), a VPN container, an
      optional service like Immich's machine learning. To remove a key from the base file, use `!reset`.
    - `secret` with `env`: never in a template, `hemb.json` or the repo. It's kept in `secrets/<id>.<name>` beside
      the config and handed to Compose in a `.env` file (mode 0600); the compose file reads `${ENV}`.
      `"generate": true` makes a random one on first install (database passwords) and never changes it.
    - `when: "vpn=true"` asks it only when another option has that value (and a `required` secret is only required then); `advanced` skips it during setup.
    - `required` on a secret the person sets (a login password): `apply` waits with a "needs you" step until it's set.
11. **Folder layout**: download clients and the *arr apps mount `{library_root}:/data`, so the library is
    `/data/media` and downloads `/data/downloads` inside every container (moves become instant renames and
    hardlinks work). Programs that only read the library mount `{media_dir}:/data/media:ro`, so one path means
    the same file everywhere (Sonarr asks Jellyfin to rescan `/data/media/tv/Show` and Jellyfin finds it).
    Anything that writes into the library runs as the media user (`PUID`/`PGID`, `user: "{puid}:{pgid}"`, or
    the image's own setting), so the other programs can rename and delete its files.
    HEMB makes every folder a component bind-mounts under `{data_dir}`, `{media_dir}`, `{downloads_dir}` or
    `{library_root}` before its first step, owned by the media user (mode 2775), and records the ones it made in
    `state/installed/<id>.json`. A `folders` list adds the rest: a library subfolder the compose file doesn't mount
    (`{"path": "{media_dir}/tv"}`), a folder the person chose (`{books_dir}`), a database's own folder
    (`"owner": "image"`: made empty and left to the image, which `go test ./catalog` requires for Postgres, MariaDB,
    MySQL and Mongo), or an image's fixed user (`"owner": "1000:1000"`). No `run install -d` steps.
    `go test ./catalog` enforces all of this (`catalog/layout_test.go`, with the few exceptions and why).
12. **Starting configs and checks**: a program that reads a config file at first start can get one from a `template`
    step with `"once": true` (written only when the file doesn't exist, so the program's own changes are kept;
    Backrest's `config.json` is the example). A `run` step with `text` is a check the person can fix (`mountpoint`
    before backing up to a drive): if it fails, it's a "needs you" step with that text and the later steps wait.
    `"when": "option=value"` (or `option!=value`) runs a step only for some answers.
    A secret a program needs in a file of its own goes through a one-off container in the compose file that reads it
    from the environment and exits before the program starts (Radicale's login file), never through a template.
13. **Graphics**: a `gpu` choice option (`none`, `intel-amd`, `nvidia`) with an overlay per choice. The
    intel-amd overlay passes `/dev/dri` and, when the program runs as the media user, adds `{render_gid}`: the
    group that owns the render node, read from the machine at plan time (`group_add` for images that take
    `user:`, or the image's own setting, like Emby's `GIDLIST`). Never hard-code the number: it differs between
    distributions, VMs and LXCs. The plan warns when the machine lacks `/dev/dri`, the NVIDIA driver or the
    NVIDIA Container Toolkit for the choice made.

14. **help**: where this program keeps the settings people ask about ("change the voice", "add a library"), each
    entry tied to a topic in `catalog/help/topics.json`, with the page to open and the steps in the program's own
    words; `option` names an install option HEMB can change from the Help tab. See [help.md](help.md).
15. **login** (programs with an API): `{"header": "X-Api-Key", "path": "/api/v3/system/status", "where":
    "Sonarr: Settings > General > Security > API Key"}`. `format` builds the header's value when it isn't the bare
    key (`Bearer {key}`, Jellyfin's `MediaBrowser Token="{key}"`). `path` must need the key, so a 2xx proves it
    works. Verify the header and path in the program's API docs (protocols.md). `base` is the API's base path
    (`/api/v3`) that `api-ensure` steps' paths go under; `secret` names a generated secret option that *is* the key,
    passed to the program at install (the *arr apps' `<APP>__AUTH__APIKEY`), so HEMB can use the API with no
    `hemb login`. `session` (`path`, `body`, `header`, `token` (a dotted path such as `user.accessToken` for a nested answer), `keep` (fields of the sign-in answer later steps use as `{session.<name>}`, like Audiobookshelf's `{"user_id": "user.id"}`), and `token_header` when the session token goes in another header than the key) signs in with a user and password HEMB set when it
    has no key yet, as Jellyfin does with the admin it made in its first run, or with the program's documented
    first-start account (Mealie). `body` is JSON, or form fields (`username=...&password=...`) for a web-form
    sign-in.
16. **network**: leave it out for Docker's bridge (the default: only the listed ports are published, and
    `ports` in the config can move them). Programs that find or announce devices by broadcast or multicast
    (DLNA, Squeezebox players, Cast and AirPlay speakers, Plex's GDM) get `"network": {"mode": "host", "why":
    "..."}` and `network_mode: host` in their compose file, with no `ports:`. `go test ./catalog` checks that the
    manifest and the compose file agree. HEMB can't move a host-network program's port; a clash says to move the
    other program.
17. **transfer** (media servers and other programs people move between): how `hemb migrate` reads the program's
    libraries and users through its API, adds them, and which tool carries watch history. Shared names (`name`,
    `type`, `paths`) and shared library types let any reader pair with any writer. Field reference and examples:
    [migrate.md](migrate.md#the-transfer-block).
18. **account** (programs with a login people use): which options hold the user name and password, how HEMB checks
    that the login it keeps still signs in, and how it changes it, for the Logins tab and `hemb logins`. Field
    reference and examples: [logins.md](logins.md#the-account-block). Research how the program stores and resets
    passwords first and add it to [login-recovery.md](login-recovery.md): its `recover` text, and a `reset` login
    container when its user store can be written safely while it's stopped.

19. **The module blueprint** ([APP_MODULE.md](APP_MODULE.md)): the answers every app's module owes, checked by
    `TestBlueprint` (`catalog/module_test.go`; apps whose turn hasn't come are on its `blueprintPending` list):
    - `integrations`: how it joins each hub, keyed by the hub's id (`home-assistant`, `music-assistant`): `why`,
      `link`, optional `verify`, `undo`, `provides` (which of its endpoints, default the first) and `voice` (what
      people can say once it's linked). It becomes a need on the hub that only this app meets, so the link is
      written in the app's module, never also in the hub's.
    - `configure`: steps that keep settings right inside the running app (`api-ensure` libraries, root folders),
      run after `install` on every apply.
    - an option's `change`: `recreate` (default), `restart`, `steps` (its `configure` steps apply it) or `fixed`
      (can't change after the first start; `hemb options` refuses).
    - `data`: each data folder's `path` and what it `is`: `state`, `database` (with the compose `service` and a
      `dump` command), `cache` or `user`. A folder listed inside another one says what that part is (Sonarr's
      `logs` inside its `state` folder).
    - `update`: `policy` (`auto`, `ask`, `manual`), `before` (`backup`, `stop`), `path` (versions an upgrade must
      stop at: `from`, `to`, `why`) and `notes` (the release notes page).
    - `remove`: steps for what lives outside its containers, run by `hemb remove`.

`go test ./internal/verbs` renders every install, with every overlay, and runs `docker compose config` on it
when Docker is available (it is in CI).

Images and homepages move. Every Monday the catalog refresh workflow runs `go run ./cmd/catalog-check`, which
asks each registry for every image's manifest and each homepage for its page, and opens an issue ("Catalog refresh:
an image or homepage moved") when one is gone. Run it yourself after changing an image name.

## Rules

- Official images and sources only; no mirrors.
- Container safety (`catalog/safety_test.go`): every service has a `restart:` policy (`"no"` only for a helper that
  runs once and exits), no `privileged: true` (pass the one device or capability instead), no named volumes (bind
  mounts under `{data_dir}/<id>`), and the Docker socket only read-only, only in components listed with a reason.
- Compose files use `{data_dir}/<id>` for the program's data and `{media_dir}` at `/data/media` (read-only where
  possible) for media.
- `manual` text says exactly what to click, in that program's own words.
- No secrets in the manifest; ask for them through config `vars` (the web setup will prompt).

A manifest change usually moves the program's row in the app support tracker. Regenerate it in the same commit:
`go test ./catalog -run TestSupportDoc -update` ([APP_SUPPORT.md](APP_SUPPORT.md)); `go test ./catalog` fails until you do.
