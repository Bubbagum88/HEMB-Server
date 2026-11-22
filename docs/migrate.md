# Moving between media servers: `hemb migrate`

`hemb migrate <from> <to>` moves a home from one media server to another: Plex to Jellyfin first, and Emby to
Jellyfin the same way *(Emby to confirm on a real server)*. It carries over the three things a new server doesn't find by itself:

| Part | How | What you get |
|---|---|---|
| **Libraries** | read from the old server's API, added through the new server's API | the same folders, same names, same kind (Movies, TV, Music, Photos) |
| **Users** | read from the old server, added to the new one | one account per person, each with a password HEMB makes and keeps beside `hemb.json` |
| **Watch history** | [JellyPlex-Watched](https://github.com/luigi311/JellyPlex-Watched), run once in a container that's removed afterwards | watched and half-watched marks for movies and TV, for every user |

Metadata and artwork aren't copied: the new server fetches them from the same sources (TMDB, TVDB). Playlists,
collections and custom artwork don't carry over.

## Your media files are never touched

HEMB doesn't copy, move, rename or write a single media file. The new server is pointed at the same folders,
mounted read-only (`{media_dir}:/data/media:ro`, the same as the old one), and the old server keeps running
until you remove it. If something looks wrong, nothing is lost: remove the new server's libraries and run it
again, or keep using the old one.

## How to use it

Both programs must be in this home first. If Plex runs somewhere else, add it at its address and save its key:

```bash
hemb add plex http://old-server.lan:32400       # skip if HEMB installed Plex
hemb login plex                                  # its X-Plex-Token (Plex's support article explains where)
hemb add jellyfin && sudo hemb apply             # HEMB installs Jellyfin and makes its own key
```

Then look before you move:

```bash
hemb migrate plex jellyfin --dry-run
```

```
Move from Plex Media Server to Jellyfin

Libraries:
  = Movies: already there
  = TV Shows: already there as Shows
  + Kids (movies): /data/media/kids, /data/media/kids-tv
  + Family photos (photos): /data/media/pictures

Users:
  = isaac: already there as admin
  + Kid One

Watch history: copied once by JellyPlex-Watched (https://github.com/luigi311/JellyPlex-Watched), every user
```

`=` means the new server already has it. HEMB's own Jellyfin install already has Movies, Shows, Music, Photos and
Home videos, so a Plex library on the same folder is matched to the existing library and not added twice. The
watch history is then mapped across the two names ("TV Shows" in Plex, "Shows" in Jellyfin).

Then run it for real:

```bash
sudo hemb migrate plex jellyfin
```

The first run adds the libraries and users. If it added libraries, the new server starts reading them, and the
watch history waits, because it can only be matched to films and episodes the new server has found. When the scan
is done (Jellyfin's dashboard shows it), run the same command again: everything already moved is left alone, and
the watch history is copied. Running it a third time changes nothing.

When you're happy with the new server: `sudo hemb remove plex` (its settings and data stay, in case).

### Options

| Option | What it does |
|---|---|
| `--dry-run` | show the move and what each step would do; change nothing |
| `--yes` | don't ask before moving |
| `--only libraries,users,watched` | move only some parts |
| `--map /old=/new` | the old server sees a folder under another name (an old machine, Windows: `--map 'D:\Media=/data/media'`); again for more |
| `--user old=new` | a person already has an account on the new server under another name: `--user isaac=admin` matches your Plex owner account to Jellyfin's admin instead of making a new user |
| `--json` | print the plan as JSON |

### Users and passwords

Each new user gets a random password, kept in `secrets/jellyfin.user-<name>` beside `hemb.json` (root-only on a
Linux server). Give it to the person, or have them change it in Jellyfin (their profile > Password). Plex
accounts sign in through plex.tv, so their Plex passwords can't be read or reused.

The users HEMB reads from Plex are the accounts that have used this server: the owner, Plex Home members and
friends it's shared with.

## The transfer block

Everything `hemb migrate` knows about a program is in its manifest's `transfer` block, so a new pair (Emby to
Jellyfin, Jellyfin to a second Jellyfin, later Jellyfin to Plex) is catalog data, not Go code. Reading and adding
speak shared names, so any reader pairs with any writer.

```json
"transfer": {
  "libraries": {
    "list": "/library/sections",
    "items": "MediaContainer.Directory",
    "fields": {"name": "title", "type": "type", "paths": "Location.path"},
    "types": {"movie": "movies", "show": "tvshows", "artist": "music", "photo": "photos"}
  },
  "users": {"list": "/accounts", "items": "MediaContainer.Account", "fields": {"name": "name"}, "skip": {"id": "0"}},
  "watched": {"tool": "jellyplex-watched", "as": "plex"}
}
```

| Field | Meaning |
|---|---|
| `list`, `items` | the API call that lists them (under the program's login), and the field of the answer that holds the list; dots go into objects |
| `fields` | shared name ← the program's field: `name`, `type`, `paths`. Dots go into objects and into every element of a list (`Location.path`) |
| `skip` | leave out items whose field has this value |
| `types` | the program's library type → shared type: movies, tvshows, music, musicvideos, photos, homevideos, books, mixed |
| `add` | an `api-ensure` step that adds one (checks first, so it's never added twice), with `{item.name}`, `{item.name_q}` (URL-encoded), `{item.type}`, `{item.paths}`, `{item.paths_q}` |
| `add_types` | shared type → the program's type when adding; a shared type left out can't be added (Jellyfin: photos → homevideos) |
| `paths_param` | the query parameter `{item.paths_q}` repeats for each folder |
| `password` | users get a password HEMB makes, sent as `{secret:consumer.user}` |
| `watched.tool`, `watched.as` | the tool in `catalog/migrate/` that copies watch history, and its name for this kind of server |
| `watched.busy` | a list and match that mean "still scanning": the tool waits until it's gone |

The tools live in `catalog/migrate/<id>.json` with their config template in `catalog/migrate/<id>/`. HEMB fills the
template with the two servers and the name mappings, mounts it read-only into the tool's container, and passes the
two API keys only in an environment variable (`tokens_env`), never on the command line or in a file.

`go test ./catalog` checks every transfer block (shared fields and types, add steps, tools that exist).

## What's not done yet

- **Adding libraries and users to Plex and Emby.** Plex's library API needs an agent and scanner per type; Emby's
  add calls aren't confirmed yet. Reading from both is written, so Plex → Jellyfin is complete; Emby → Jellyfin uses the same calls as Jellyfin's
  own and is marked *(to confirm)* until it's tried on a real Emby.
- **Copying media to another machine**, with size and checksum checks, and **renaming** to the new server's
  conventions through Sonarr and Radarr (ROADMAP S9–S10).
- **Rewriting stored paths** in the *arr apps, download clients and Backrest when folders move.
- **A button on the dashboard.** The command line comes first; the web page can call the same plan and run.
- **Keeping both servers in sync** for a while (JellyPlex-Watched can run on a timer) while the family gets used to
  the new apps.
