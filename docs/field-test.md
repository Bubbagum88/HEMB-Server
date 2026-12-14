# Field test

The checklist for the real-world test that gates v0.1.0 ([roadmap](ROADMAP.md#field-test-then-v010-date-chosen-by-isaac)).
It has two parts that can run on different days:

- **Part A, the home network:** HEMB checks the Awexa setup that already runs (Home Assistant VM, the speech
  bridge, the Echo) without changing it.
- **Part B, the rebuilt media server:** a fresh install on the D830 from a release candidate, through the web wizard.

Tick each box as you go. When something fails, stop at that line and fill in a [problem record](#when-something-fails)
before trying a fix, so the fix can be put in HEMB and not only on the machine.

## Before you start

- [ ] The newest `hemb` workflow run on `main` is green.
- [ ] A build of that run: **Actions > hemb > the run > Artifacts > `hemb-linux-amd64`** (the Core 2 build, which
      also runs on the laptop). Unzip it to get `hemb-linux-amd64`. This is the release candidate: there's no
      release until the test passes. Builds are kept for one day; if it's gone, run the workflow again
      (**Actions > hemb > Run workflow** on `main`).
- [ ] A Home Assistant long-lived token (HA: your profile > Security > Long-lived access tokens > Create). Keep it
      in a password manager, not in a file you'll share.
- [ ] Half an hour of quiet: Part A restarts nothing, but Part B installs things and the Echo may be tried a few times.
- [ ] Note the start time. Every record below uses times, so logs can be matched.

## Part A: the home network (nothing changes)

HEMB runs on the **laptop** (192.168.1.222) for this part: the Home Assistant VM is on libvirt's NAT network
(192.168.122.93), which only the laptop can reach. Run every `hemb` command with `sudo`, so the config and the
token go in `/etc/hemb/` (root-only) and not in your home folder.

### A1. Put HEMB on the laptop

```bash
chmod +x hemb-linux-amd64 && sudo install -m 0755 hemb-linux-amd64 /usr/local/bin/hemb
hemb version
sudo hemb machine
```

- [ ] `hemb version` prints the commit or tag of the build you downloaded.
- [ ] `hemb machine` shows the N5050, its RAM, `x86-64-v2: true` or `false`, Docker (probably "not installed": that's
      fine here, nothing is installed in Part A) and "Graphics".

### A2. Setup: an existing setup

```bash
sudo hemb setup
```

- [ ] Situation: **2) An existing setup**.
- [ ] Network: **1) One network** (the home LAN). The VM's NAT network is reached through the laptop, not scanned.
- [ ] Networks to look on: the home LAN only (for example `192.168.1.0/24`). **Don't** add any network you didn't
      mean to; HEMB must not scan anything else. Then add `192.168.122.0/24` only if you want the VM found by scan.
- [ ] Devices: pick the Echo.
- [ ] Save.

### A3. Find and add what's running

```bash
sudo hemb scan                # looks only on the networks listed in setup
sudo hemb add home-assistant 192.168.122.93
sudo hemb add echo-stt <bridge address>   # the address HA uses for it: HA > Settings > Devices > Wyoming
sudo hemb add echo-dot <the Echo's address>
sudo sh -c 'umask 077; cat > /etc/hemb/ha-token'   # paste the token, Enter, then Ctrl+D
sudo hemb plan
```

- [ ] `hemb scan` found the Echo (ESPHome on 6053) and the speech bridge (Wyoming on 10300). Note anything it
      found that you don't recognize, and anything it missed.
- [ ] Nothing on a network you didn't list was touched (check the networks it printed).
- [ ] `hemb plan` shows the routes: speech bridge → Home Assistant (stt and tts, wyoming), Home Assistant → Echo.

### A4. Check

```bash
sudo hemb check
```

- [ ] Home Assistant ✓ (its API answered with the token).
- [ ] Speech bridge ✓ (answered in Wyoming, with its service names).
- [ ] Echo ✓ (answered in the ESPHome API).
- [ ] Routes: the Wyoming integration in HA points at the bridge, and the Echo is connected to HA.
- [ ] Every ✗ names the broken link and the page to fix it. If one doesn't, that's a problem to record.

### A5. Break one thing on purpose, then put it back

```bash
sudo systemctl stop echo-stt-bridge
sudo hemb check               # expect: speech bridge ✗, and the routes through it broken at the bridge
sudo systemctl start echo-stt-bridge
sudo hemb check               # all ✓ again (HA may need a minute to reconnect)
```

- [ ] With the bridge stopped, `hemb check` says the bridge is down and that the STT/TTS routes break **at the
      bridge** (not at Home Assistant).
- [ ] After starting it, everything is ✓ again without touching Home Assistant.
- [ ] Say "what time is it" to the Echo: it answers.

### A6. The web page

```bash
sudo hemb service install     # the page at boot: http://192.168.1.222:8780
sudo hemb link                # the sign-in link with the access key
```

- [ ] The link opens the dashboard from another device on the LAN (a phone), not only from the laptop.
- [ ] The dashboard shows the same ✓/✗ as `hemb check`.
- [ ] Without the link (a private window, plain address), the page asks for the access key.
- [ ] Logins tab: set a HEMB login. In a private window, the plain address now asks for the user name and password;
      with "Remember this device" ticked, closing and reopening the browser keeps you signed in.
- [ ] Stop it (`kill %1`). Part A changed nothing on the laptop except `/usr/local/bin/hemb` and `/etc/hemb/`.

## Part B: the rebuilt media server (fresh install)

The D830 with a fresh Debian or Ubuntu Server install, on the home LAN, nothing else on it yet.

### B1. Install Docker and HEMB

```bash
curl -fsSL https://get.docker.com | sudo sh     # Docker's own installer: Docker Engine with the Compose v2 plugin
# copy hemb-linux-amd64 over (scp from the laptop), then:
chmod +x hemb-linux-amd64 && sudo install -m 0755 hemb-linux-amd64 /usr/local/bin/hemb
sudo hemb machine
```

- [ ] `hemb machine`: Core 2 Duo, `x86-64-v2: false`, Docker reachable, Compose v2 present, graphics (the D830's
      Intel GM965 shows `/dev/dri`; whether it has a render node is worth noting), and free space for app data,
      media and downloads.
- [ ] If the media disk is a second drive, mount it now (for example at `/srv/data`) and add it to `/etc/fstab`.

### B2. The wizard

```bash
sudo hemb service install
sudo hemb link
```

Open the link from another computer on the LAN.

- [ ] Situation: fresh install.
- [ ] Apps: start from **Media server** (Jellyfin and Glances). The page says how well it fits the D830's RAM.
- [ ] Storage: media and downloads **side by side on the same disk** (for example `/srv/data/media` and
      `/srv/data/downloads`). The page shows free space.
- [ ] Backups: pick a target you can test (a USB drive), or skip and note it.
- [ ] Smart home: Home Assistant at its address (from the D830 it needs a LAN address; if HA is only on the
      laptop's NAT network, note it and skip: that's the M3 multi-machine work).
- [ ] Passwords: anything asked for is stored, and never shown again in full.
- [ ] Review, then Install. Note how long it takes.

### B3. After the install

```bash
sudo hemb check
```

- [ ] "This machine": Docker with Compose v2 ✓, free space ✓, and the hardlink check ✓ if a download client or
      *arr app was picked.
- [ ] Jellyfin ✓, Glances ✓.
- [ ] Jellyfin: create the admin account, add a library at `/data/media/movies` with one test video. It plays on
      a phone or TV. On the Core 2 it can't convert video while playing: an H.264/AAC `.mp4` plays, others may not
      (see [video-prep.md](video-prep.md)).
- [ ] The dashboard shows the apps and nothing red that `hemb check` doesn't also report.

### B4. Comes back after a restart

```bash
sudo reboot
# wait 3 minutes
sudo hemb check
```

- [ ] Everything ✓ without logging in or starting anything by hand.
- [ ] Optional, and only if you're fine with it: pull the power cord instead of rebooting, and check again.

## When something fails

Copy this block into an issue (one per problem), or into the sprint log if it's small:

```markdown
**Part/step:** (for example B3, the Jellyfin line)
**Time:**
**What I did:** (the command, or the button)
**What I expected:**
**What happened:** (the exact message; a screenshot of the page is fine)
**hemb version:**
**hemb machine:** (its output)
**hemb check --json:** (attach the file: `hemb check --json > check.json`)
**Logs:** (`docker compose -p hemb-<app> logs --tail 100` for an app, `journalctl -u echo-stt-bridge --since "10 min ago"` for the bridge)
**What fixed it, if anything:**
```

Before attaching anything, look through it for passwords, tokens and keys: `hemb check --json` never contains
them, but app logs sometimes do.

## Done when

- [ ] Part A: `hemb check` all ✓ on the home network, and the broken-bridge test named the right link.
- [ ] Part B: the D830 installed the Media server preset from the release candidate, `hemb check` all ✓, a video
      plays, and it all came back after a reboot.
- [ ] Every problem found is fixed or has an issue.
- [ ] isaac says go for v0.1.0 ([releasing.md](releasing.md)).

## Dry runs

| Date | Where | What was tried | Result |
|---|---|---|---|
| 2026-11-16 | Ubuntu 24.04 cloud VM with Docker 29 (no GPU, no LAN) | Part B by command line instead of the wizard (`hemb apply` with the Media server preset: Jellyfin, Glances), then `hemb check`, then Docker restarted in place of a reboot | Both apps ✓ and back after the restart. Found: Glances' check passed on a 404 (its web UI is off; checked `/`). Fixed: checks `/api/4/status`. Part A and the wizard need the real network. |
