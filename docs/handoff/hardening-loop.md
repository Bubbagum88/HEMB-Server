# Handoff: harden and polish loop (December 2026)

A repeating loop: test HEMB on different setups, catch failures, add failsafes, polish the web page. Each round
is one small PR with before and after screenshots. Paused by the owner on 2026-12-08 after round 2.

## Done

| Round | PR | What it fixed |
|---|---|---|
| 1 | #120 | Docker installed but not running: `ops.Apply` asks Docker once (`dockerGate`, `ops.DockerSettle` = 90 s wait for a daemon that's still starting). Each app then gets one "needs you" step with `sudo systemctl enable --now docker`, instead of the same raw `docker compose` error per app. The wizard's Welcome step warns about it. Installing row CSS clash fixed (`.task.needsyou`). The Done step groups identical asks and says "Not started yet". On phones the step list is one scrolling row. `sharesWait` now has `Waits: true`. |
| 2 | #121 | Dashboard "Needs you": one entry per ask, naming every app. Inter and Space Grotesk (OFL) and `/favicon.svg` embedded under `internal/web/fonts/`, with no Google Fonts (works offline) and a CSP of `'self'` only. |

## Backlog for the next rounds (most useful first)

1. **Paired machines:** installs there through `hemb agent` don't go through the Docker gate yet, so they still get the raw compose error. Ask the agent's `Facts.Docker` first.
2. **Dashboard with Docker down:** every app also shows "nothing is listening there (is it running?)". When the host Docker check fails, say "waits for Docker" instead.
3. **Reopening the wizard:** opening `/setup` after an install lands on Welcome, not on the last job's Installing or Done view.
4. **Recovery card:** shows "Docker starts at boot: enabled" (green) while Docker isn't running. Add whether it is running now.
5. Simulate a **low-RAM Proxmox** setup (512 MB CT, a kvm64 CPU without SSE4.2) and **multi-machine** setups with the fakes in `internal/proxmox` and `internal/faulttest`, then click through the wizard's Proxmox steps.
6. The **sign-in page** could use the embedded fonts (it uses system-ui now).
7. **Needs a real-hardware check:** is 90 s long enough for Docker to start in a Proxmox guest after a reboot? Isaac's cluster: pve1 is a Core 2, pve2 is an N5050.

## How to test without the home network (cloud session)

- Build: `go build -o /tmp/hemb ./cmd/hemb`. Run: `HEMB_CONFIG=/tmp/s1/hemb.json /tmp/hemb serve --listen 127.0.0.1:8780`. The sign-in key is in `/tmp/s1/web-key`; open `/?key=<key>`.
- The cloud image has the Docker CLI but no daemon running, which is the "Docker down" setup. Start `dockerd &` for a real install.
- Browser: `pip install playwright`, then `chromium.launch(channel="chrome")` (Google Chrome is installed). Walk the wizard by clicking button text and take full-page screenshots at 1280 px and 390 px. Use a fresh `HEMB_CONFIG` folder for each walk, because a saved backup password changes the Passwords step.
- Lint: the image's `golangci-lint` is built with Go 1.25 and refuses `go 1.26`. Use `go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest` and run `~/go/bin/golangci-lint run`.
- Before opening a PR, check that it merges cleanly with the other open PRs: `git merge-tree --write-tree <other-branch> HEAD`.
