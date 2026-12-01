# Releasing HEMB

`install.sh` downloads from the newest GitHub release, so nothing can be installed with it until a release exists.

## What a release holds

The `hemb` workflow (`.github/workflows/hemb.yml`) builds and attaches these files:

| File | For |
|---|---|
| `hemb-linux-amd64` | any 64-bit PC, back to the Core 2 era (`GOAMD64=v1`) |
| `hemb-linux-amd64-v3` | PCs from about 2015 on (AVX2, BMI2, FMA), a little faster |
| `hemb-linux-arm64` | Raspberry Pi 3/4/5 with a 64-bit OS, other ARM boards |
| `hemb-linux-armv7` | Raspberry Pi 2/3 with a 32-bit OS |
| `hemb-windows-amd64.exe`, `hemb-macos-arm64` | setup, scan, check and the web page (installs happen on a Linux server) |
| `install.sh` | the installer, so `releases/latest/download/install.sh` always matches the builds beside it |
| `SHA256SUMS` | checksums of all of the above; `install.sh` refuses a build that doesn't match |

`hemb version` prints the tag the build came from.

## Making a release

1. Make sure the last run of the `hemb` workflow on `main` is green.
2. On GitHub, open **Releases > Draft a new release**, choose a new tag such as `v0.1.0` on `main`, and press
   **Publish release**. (Pushing a `v*` tag from your own computer works too: the workflow then makes the release.)
   For early versions, tick **Set as a pre-release** if you don't want it to be the "latest" one yet. Note that
   `releases/latest` skips pre-releases, so `install.sh` won't pick one up unless you pass `HEMB_VERSION`.
3. The workflow tests, builds every target, runs `install.sh` against those builds (a fresh install, an update,
   and a damaged checksum that must be refused), then attaches the files and adds the install line to the notes.
   About 10 minutes. If a step fails, nothing is attached: fix it on `main`, delete the release and its tag, and
   publish again.

A tag and a published release can be seen by anyone who can see the repository, and other machines may already
have downloaded them. Don't reuse a version number: publish the next one instead.

## Installing from a private repository

The repository is public, so the short `curl ... | sudo bash` line needs no account. This section only matters if
it is ever made private again: GitHub then serves its files only to someone signed in, and the short line returns
"not found". In that case, make a
[fine-grained token](https://github.com/settings/personal-access-tokens/new) with read-only **Contents** access to
this repository, and on the server run:

```bash
read -rs -p "GitHub token: " T; echo
curl -fsSL -H "Authorization: Bearer $T" -H "Accept: application/vnd.github.raw" \
  https://api.github.com/repos/Bubbagum88/HEMB-Server/contents/install.sh | sudo HEMB_GITHUB_TOKEN="$T" bash
```

The token is only used for the download. It isn't saved anywhere.

## Installer settings

Set these after `sudo`, for example `curl ... | sudo HEMB_VERSION=v0.1.0 bash`:

| Setting | What it does |
|---|---|
| `HEMB_VERSION=v0.1.0` | install that release instead of the newest one (also how to go back a version) |
| `HEMB_GITHUB_TOKEN=...` | download through the GitHub API with this token (private repository) |
| `HEMB_BASE_URL=...` | download `hemb-<target>` and `SHA256SUMS` from this folder instead (a mirror; CI uses it for the install test) |
| `HEMB_NO_SETUP=1` | install or update only; don't start `hemb setup` |
