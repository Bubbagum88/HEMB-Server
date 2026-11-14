# Getting started

From a bare machine to a running, backed-up media server that Home Assistant knows about.
Written around an old laptop (a Dell D830 with a new hard drive), but the same steps work on any PC or a Raspberry Pi.

## 1. Check the new drive before trusting it

New drives fail most often in their first weeks. Boot any Linux live USB and run a full surface read:

```
sudo smartctl -t long /dev/sda        # drive's own long test (takes hours; check with: sudo smartctl -a /dev/sda)
```

Return it if "SMART overall-health" isn't PASSED or "Reallocated_Sector_Ct" / "Current_Pending_Sector" aren't 0.

## 2. Install Debian

1. Download the **Debian netinst** image and write it to a USB stick (Rufus or balenaEtcher).
2. Install with these choices:
   - **Partitioning: manual.** Two partitions on the drive:
     - `/`: 40 GB, ext4: the system
     - `/srv`: the rest, ext4: all media and app data (a system reinstall never touches it)
   - **Software selection:** untick the desktop; tick only **SSH server** and **standard system utilities**.
   - Make your user (for example `isaac`).
3. In your router, reserve the machine's IP address so it never changes.
4. From your desktop: `ssh isaac@<its-ip>`. Everything from here is over SSH.

Already on OpenMediaVault or Ubuntu Server? That works too; skip to step 3.

## 3. Install HEMB

```
curl -fsSL https://github.com/Bubbagum88/HEMB-Server/releases/latest/download/install.sh | sudo bash
```

Setup asks:

| Question | Suggestion |
|---|---|
| What should this server do? | *Family hub* on 4 GB RAM; *Media server* on 2 GB |
| Server name | short and simple: `d830` (Home Assistant entities become `sensor.hemb_d830_...`) |
| Folders | keep `/srv/hemb` and `/srv/hemb/media` |
| Back up every night? | yes |
| Where to? | a shared folder on your desktop (see below), or a USB drive, never the same drive |
| Include | photos, home videos, music (movies/TV only if you can't re-rip them) |
| Link to Home Assistant? | yes, after step 4 |

Then it deploys. The first run downloads the apps (a few minutes).

**Copy the backup password now:** `sudo cat /etc/hemb/restic-password` into your password manager.

### A backup folder on a Windows desktop

1. Make a folder, e.g. `E:\HEMB-Backup`. Right-click > **Properties > Sharing > Advanced Sharing** > *Share this folder* > **Permissions**: give your Windows user *Full control*.
2. In setup, choose *A shared folder on another computer*, share `//<desktop-ip>/HEMB-Backup`, your Windows username and password.

The desktop doesn't have to be on all the time: if it's off at backup time, HEMB reports it, and the backup runs when it's back (a missed backup runs 10 minutes after the server starts, too).

## 4. Link Home Assistant

1. In HA: **Settings > Add-ons** (or **Apps**) **> Add-on store > Mosquitto broker > Install > Start**.
2. **Settings > People > Users > Add user**: name `hemb`, a password. (HA's Mosquitto lets HA users log in.)
3. On the server: `sudo hemb setup ha` and enter `tcp://homeassistant.local:1883` (or HA's IP), `hemb`, the password.
4. In HA: **Settings > Devices & services > MQTT** shows **HEMB d830** with its sensors and buttons.
5. Copy `home-assistant/packages/hemb.yaml` into HA's `config/packages/` folder, set `srv:` and `phone:` (search `CHANGE-ME`), and restart HA.

Now try: *"Awexa, are my backups okay?"*, *"back up now"*, *"how's the media server?"*

## 5. Day to day

| | |
|---|---|
| `hemb status` | everything at a glance |
| `http://<server>:8780` | the same in a browser, with buttons |
| `sudo hemb setup` | change anything; it redeploys only what changed |
| `hemb backup now` / `hemb backup test` | back up / prove it restores |
| `journalctl -u hemb-agent -f` | what HEMB is doing right now |
| re-run the install line | update HEMB |

Put media in the folders under `/srv/hemb/media` (`movies`, `tv`, `music`, `photos`, `home-videos`) from your desktop over a
network share, or have phones send photos there with Syncthing. Then open Jellyfin (`http://<server>:8096`) and add each folder as a library.

## Restoring files

```
sudo -i
export RESTIC_REPOSITORY=$(jq -r .backup.repo /etc/hemb/hemb.json) RESTIC_PASSWORD_FILE=/etc/hemb/restic-password
restic snapshots                                  # list backups
restic restore latest --target /srv/restore --include /srv/hemb/media/photos/2026
```

On a brand-new machine after a drive failure: install Debian and HEMB the same way, give setup the same backup location,
put the saved password in `/etc/hemb/restic-password`, then restore with `--target /` and run `sudo hemb deploy`.
