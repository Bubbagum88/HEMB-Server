# Power-cut recovery

After a power cut, every piece of the home should come back without anyone touching it. HEMB checks two things,
in `hemb check` (the "After a power cut" section) and on the dashboard (the "Recovers after a power cut" card):

1. **Will this machine come back by itself?** Read from the machine HEMB runs on, before anything goes wrong.
2. **Did everything come back?** After a restart: which apps still don't answer, and which other machines answer
   nothing at all.

Like every check, these only look. They never enable a service, edit `/etc/fstab` or start a VM; each problem comes
with the command or setting that fixes it. Code: `internal/ops/recovery.go`. Roadmap: S3 in [ROADMAP.md](ROADMAP.md).

## What is checked on this machine

| Check | OK when | Fix it names |
|---|---|---|
| Docker starts at boot | `docker.service` is enabled (only when HEMB installs apps here). A Docker started only by its socket (`indirect`) doesn't start the apps at boot | `sudo systemctl enable docker` |
| HEMB's page starts at boot | `hemb.service` is enabled (a warning, not a failure: the apps come back without it, the dashboard doesn't) | `sudo hemb service install` (below) |
| *App* starts at boot | every unit in the app's `boot_units` (catalog) is enabled, for apps that run here as a system service rather than in Docker: the Echo speech bridge's `echo-stt-bridge` | `sudo systemctl enable --now <unit>` |
| Apps restart with Docker | every running container of HEMB's apps, and of the stacks it connects to, has `restart: always` or `unless-stopped`. `on-failure` and `no` leave a container stopped after a reboot. One-off jobs that exited on purpose are left out | `sudo hemb apply`, or the stack's compose file |
| Virtual machines start at boot | every running libvirt VM (Home Assistant OS) has autostart on, and `libvirtd` or `virtqemud` is enabled to start them | `sudo virsh autostart <vm>` |
| Virtual machines shut down cleanly on low battery | with a battery or UPS: `libvirt-guests` is enabled, so the VM shuts down before the power runs out | `ON_SHUTDOWN=shutdown`, then enable `libvirt-guests` |
| Share *path* is ready before the apps | every `/etc/fstab` mount that holds a folder the apps use (`data_dir`, `media_dir`, `downloads_dir`, `stack_dir`, and folders in the apps' answers such as the backup disk) is mounted now. When it can come up late (a network share, or `nofail`), Docker is ordered after it (`RequiresMountsFor`, `After=` its mount unit, or `remote-fs.target` for a share without `nofail`). A USB disk without `nofail` stops boot in emergency mode when it's unplugged | `sudo systemctl edit docker`: `[Unit]` `RequiresMountsFor=<path>` |
| Battery or UPS | a working battery (and UPower shuts down at critical battery), or NUT/apcupsd watching a UPS. A laptop with no working battery fails: a power cut turns it off and it stays off until someone presses its power button. A desktop without either is a warning: it comes back only if its BIOS says to | a battery or small UPS; `CriticalPowerAction=PowerOff`; BIOS "Restore on AC power loss: Power On" |

The battery check reads `/sys/class/power_supply` (a wireless mouse's battery doesn't count) and the firmware's
chassis type (`/sys/class/dmi/id/chassis_type`), so the Awexa laptop, where Linux sees only `AC`, shows the
no-battery failure with the fix from [awexa-setup.md](awexa-setup.md).

The service checks need systemd; on a machine without it they are skipped.

## Did everything come back?

- **Machines that answer nothing.** When every app HEMB checks on another machine fails, the machine is most
  likely off, and the card says so once instead of listing each app. Tell HEMB what the machine is and how to turn
  it back on in `hemb.json`, by the host written in the components:

  ```json
  "machines": {
    "192.168.1.20": {"name": "Awexa laptop", "power_on": "press its power button: it has no battery"}
  }
  ```

  The same entry holds what the machine is (platform, graphics, where its media is): [machines.md](machines.md).

- **Still starting.** For the first 10 minutes after this machine starts (`SettleTime`), apps that don't answer are
  shown as possibly still starting: Home Assistant OS checks its disk after a hard power cut.
- **Containers the cut caught before their first start.** Compose makes every container of an app, then starts
  them; a power cut in between leaves them "created", and Docker's restart policy never starts a container that
  never ran. Once the apps have had their 10 minutes, `hemb serve` starts those of HEMB's own apps (`docker start`),
  once per boot, and says so in the activity log. One Docker refused to start (its error is shown) is left to you.
- **A paired machine that's off.** Its apps *wait* (Needs you, with its `power_on` note) instead of failing, and
  it's asked once per apply, not once per app. Run apply again when it's back, or press **Finish it**.
- **A network that isn't back yet.** `docker compose up` that failed on the way (an image pull timing out, DNS not
  up yet, the registry busy) is tried twice more, after 15 and 45 seconds. A real refusal (a wrong image name)
  isn't.
- **The restart itself.** `hemb serve` remembers the machine's boot ID in `state/boot.json`. When it changes, the
  activity log says the machine started again; once the apps have had 10 minutes, it says either that everything
  came back by itself or what is still not back.

## A job cut off half way

An apply, a removal or `hemb proxmox apply` writes what it's doing to `state/job.json` as it goes: when it started,
which process and which boot ran it, and each step (`internal/journal`). When the record still says "running" but
that process is gone, or the machine has booted since, the job was cut off: the power went, the machine restarted,
HEMB crashed or its service was restarted. A job ended by Ctrl-C (or the web page's two-hour limit) is marked
stopped and counts too.

- The dashboard shows **Not finished**, what the job was, why it stopped and the last step it got to, with
  **Finish it** (runs it again) and **Leave it**.
- In a terminal: `sudo hemb resume` (or `--dismiss`). `hemb apply` started by hand says when it finishes a cut-off
  job.

Finishing is running the same job again: every step checks before it changes anything, so what was done is left
alone. The power-cut tests (`internal/faulttest`) cut each job at every write and command to prove that.

**Docker not up yet.** Right after a boot, HEMB's page (and a job it finishes) can start before Docker has. Before
installing anything here, an apply asks Docker once: a daemon that is still starting is waited for (up to 90 s);
one that is off, missing or refused turns every app that needs it into one "needs you" step with the fix
(`sudo systemctl enable --now docker`), instead of each app failing with the same raw `docker compose` error. The
wizard's first page says the same as soon as it opens.

## Running HEMB's page at boot

```bash
sudo hemb service install      # [--listen :8780]
```

It writes `/etc/systemd/system/hemb.service` and enables and starts it: the page starts at boot after the network
and Docker, and systemd starts it again 10 seconds after it stops by itself (a crash, the kernel ending it for
memory), never when you stop it with `systemctl stop hemb`. Running it again changes nothing; with another
`--listen` it rewrites the unit and restarts the page. A page started by hand must be stopped first (the command
says so). `hemb service status` shows both states, `sudo hemb service remove` undoes it. Its log: `journalctl -u hemb`.

The unit it writes, for a machine set up by hand:

```ini
[Unit]
Description=HEMB dashboard and timed checks
Wants=network-online.target
After=network-online.target docker.service

[Service]
ExecStart=/usr/local/bin/hemb serve
Restart=always
RestartSec=10

[Install]
WantedBy=multi-user.target
```

HEMB's activity log, `state/events.jsonl`, is rotated at 1 MB, keeping three older files, so it never fills a
small card.
