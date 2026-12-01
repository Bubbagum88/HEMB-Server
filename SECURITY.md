# Security

HEMB sets up and connects software on home networks, keeps passwords and API keys beside its config, and serves a
web page on the home network. A problem in any of those matters, so please report it privately.

## Reporting a problem

Use GitHub's private reporting: the **Security** tab of this repository > **Report a vulnerability**. Please don't
open a public issue for a security problem. Include what you ran, what happened, and the HEMB version
(`hemb version`). Never paste real passwords, tokens or keys: replace them with placeholders.

This is a one-person project, so replies can take a few days.

## What's in scope

- The `hemb` program: the engine, the web page (`hemb serve`), and the files it writes (secrets, compose files,
  `.env` files).
- `install.sh` and the release builds.
- The catalog: a component that exposes a program more widely than its notes say, or puts a secret where it
  shouldn't be.
- The speech bridge in `voice/` and the Home Assistant package in `home-assistant/`.

Problems in the programs HEMB installs (Jellyfin, Home Assistant, the *arr apps...) belong with those projects.

## Supported versions

Nothing is released yet. Fixes go into `main` and the next release.
