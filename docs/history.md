# HEMB's history

HEMB writes down every change it makes or is asked to make. See it on the page's **History** tab, or with
`sudo hemb history`.

| Recorded | With |
|---|---|
| A change to the setup (page or terminal) | each setting before and after |
| A saved password, key or token | its name only, never its value |
| An install, a removal, making Proxmox guests, updating HEMB | a job ID, who started it, every step, how it ended |
| A job that a power cut or a crash ended | written the next time HEMB runs, with how far it got |
| Signing in, a wrong password, a change to the page's login, showing an app's saved password | who, and from which address |
| What the timed checks saw: a connection that broke, or works again | when |

**Who** is the login used on the page (or "someone with the access key"), the person at the terminal (before `sudo`), the
other HEMB for what an agent did, or "HEMB" for its own checks. The access key has no name attached: for names, set a
login under Logins.

## Finding things

- **History tab:** search by app, person or setting; pick changes, problems, sign-ins or checks; "See the whole job" shows
  one job step by step. "Save for a spreadsheet" (CSV) and "Save as JSON" save everything that matches.
- **Terminal:** `sudo hemb history jellyfin`, `--job ID`, `--kind problems`, `-n 200`, `--csv`, `--json`.

## Where it is kept

In HEMB's state folder (`/var/lib/hemb`, or `state/` beside another config), one JSON object per line, readable by root only:

- `history.jsonl`: the changes. Rotated at 2 MB, keeping 19 older files: about 40 MB, far more than a home makes in years.
  If the oldest part is ever dropped, the history says so.
- `events.jsonl`: what the checks saw. Rotated at 1 MB, keeping 3 older files, so a connection that keeps dropping can't
  push out the changes.

Each paired machine keeps the history of what its agent did, in its own state folder.

When the file can't be written (a full or read-only disk), the page says so at the top and terminal commands say it when
they end. The page keeps the newest entries in memory and writes them once it can.

A `hemb.json` edited by hand in a text editor is not recorded: HEMB only sees its own saves.

It is a record for the household, not proof against someone with root on the machine: they can edit the files.
