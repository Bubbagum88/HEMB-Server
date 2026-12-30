# Machines

Most homes run their apps on more than one machine: a media server, a NAS that holds the library, a Home Assistant
OS box, an old laptop running speech. HEMB reads the machine it runs on by itself (`hemb machine`). For the others,
the `machines` section of `hemb.json` says what each one is, keyed by the host written in the components that run
there (an address or a name).

```json
"components": [
  {"id": "jellyfin", "install": true},
  {"id": "home-assistant", "host": "192.168.20.5"},
  {"id": "wyoming-whisper", "host": "192.168.1.20"}
],
"machines": {
  "192.168.20.5": {"name": "HA VM", "platform": "haos", "network": "192.168.20.0/24"},
  "192.168.1.20": {"name": "Awexa laptop", "platform": "linux", "arch": "amd64", "cores": 4, "ram_mb": 8192,
                   "power_on": "press its power button: it has no battery"},
  "nas.lan":      {"name": "NAS", "platform": "synology", "media_dir": "/volume1/media", "puid": 1026, "pgid": 100}
}
```

Every key is optional. Set them from the command line, so the file stays valid:

```bash
hemb machine set 192.168.1.20 name="Awexa laptop" platform=linux arch=amd64 cores=4 ram_mb=8192
hemb machine set nas.lan media_dir=/volume1/media puid=1026 pgid=100
hemb machine set nas.lan network=          # an empty value removes a key; an empty entry is removed
hemb machine list                          # every machine, what HEMB knows about it, and the apps on it
```

| Key | What |
|---|---|
| `name` | what the family calls it |
| `power_on` | how to turn it back on after a power cut ([power-cut-recovery.md](power-cut-recovery.md)) |
| `platform` | `linux`, `haos`, `proxmox`, `truenas`, `unraid`, `synology`, `omv`, `windows`, `macos`. `haos` is an appliance: HEMB connects to it and never installs into it |
| `arch`, `cores`, `ram_mb` | the processor (`amd64`, `arm64`, `arm`, as catalog `requires.arch` writes them) and size |
| `gpu` | graphics apps there can use for video: `none`, `intel-amd`, `nvidia` (the values of the `gpu` option) |
| `data_dir`, `media_dir` | where app data and the library are on that machine |
| `puid`, `pgid` | who owns the media there |
| `network` | the home network it's on, like `192.168.20.0/24`; otherwise HEMB finds it in `home.networks` from its address |
| `agent` | written by `hemb machine pair`: the agent's port and certificate fingerprint |
| `shares` | NAS folders mounted there for its apps (`hemb share add ... --on <host>`); this machine's are in the top-level `shares` |

## What HEMB does with it

- `hemb plan` lists the apps machine by machine and marks each route between machines with the address and port
  it uses. `hemb check` already tests those routes from the machine HEMB runs on.
- The size and processor warnings (`requires` in the catalog) are worked out per machine: apps installed on a paired
  machine are judged by its entry, not by this machine.
- Warnings, without reaching the other machines:
  - a route between two different networks: the router or firewall must let it through, and discovery (Cast,
    DLNA, mDNS) doesn't cross;
  - a library on another machine whose owner (`puid`:`pgid`) differs from the user this machine's apps run as;
  - an entry no component uses (often a host spelled two ways), unless it is a machine that only holds media.
- After a power cut, a machine where every app fails is reported once, with its `power_on` note.

## Installing on another machine: hemb agent

HEMB installs apps on another Linux machine through `hemb agent` running there. Nothing else is needed on that
machine: no SSH keys, no second dashboard.

1. On the other machine, install HEMB and Docker with Compose v2, then start the agent:

   ```bash
   sudo hemb agent            # listens on port 8781 and shows a pairing code
   ```

2. On the machine that runs HEMB, pair with the code it shows (it works once, for 15 minutes; `sudo hemb agent code`
   makes a new one):

   ```bash
   hemb machine pair 192.168.1.30 K7QM-2XRA-PDNE
   ```

   The agent reports what its machine is (processor, cores, memory, graphics), and the `machines` entry is filled in.

3. Add apps there and apply as usual. The links between apps are still made from this machine.

   ```bash
   hemb add immich --on 192.168.1.30
   hemb apply
   ```

To keep the agent running across restarts, save this as `/etc/systemd/system/hemb-agent.service` on that machine,
then `sudo systemctl daemon-reload && sudo systemctl enable --now hemb-agent`:

```ini
[Unit]
Description=HEMB agent (installs apps for the HEMB on another machine)
Wants=network-online.target
After=network-online.target docker.service

[Service]
ExecStart=/usr/local/bin/hemb agent
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

Removing an app there works as for one on this machine: `hemb remove immich` (or Remove on the dashboard) takes
down the links made from here, then has that machine's agent run the app's remove steps and
`docker compose -p hemb-immich down` there. Its data and compose folder stay on that machine, its secrets here. If
the machine doesn't answer or its agent refuses, nothing changes on either side: remove it again once it's back.

`hemb check` and the dashboard ask each paired machine's agent for Docker's own record of the apps HEMB installed
there (crash loops, memory kills, exit codes, failing health checks), judged as on this machine, with the fix saying
which machine to run it on. A machine whose agent answers is never reported as off, even when all its apps fail.

Home Assistant's voice phrases (`hemb voice phrases`) reach a Home Assistant on a paired machine the same way: its
agent reads and writes `packages/<name>.yaml` in the config folder of the Home Assistant it installed, and no other
file. It says whether `configuration.yaml` loads that folder without sending the file, which can hold passwords.

### When the connection drops during an install

An install or removal on another machine belongs to that machine's agent, not to the connection. If the Wi-Fi drops,
the router restarts or HEMB here restarts, the agent finishes the app by itself:

- HEMB keeps trying to reach the machine for 5 minutes. Once it's back, HEMB gets the steps it missed, then follows the
  rest. The live view says so meanwhile.
- If HEMB here was restarted, press Finish it on the dashboard (or run `hemb resume`): it joins the install that still
  runs there instead of starting a second one, and running a finished one again changes nothing.
- After 5 minutes the app waits, like one whose machine was off. The next apply picks it up.
- If the other machine itself restarted, the app's steps begin again there; the ones already done are skipped.
- **Stop** is sent to the agent, which ends the running step. If it can't be reached, HEMB says so, because that
  machine will finish the app it's on.

The agent remembers a finished job for an hour, in memory only, and tells only the HEMB that asked for it. Its own
`hemb history` keeps each job with the same number as the history here. Copying an app's data with `hemb move` is
different: it does need its connection, and the same `hemb move` starts it again.

### Keeping the agents up to date

An agent only installs for a HEMB of its own version. After updating HEMB here, send the same build to every paired
machine:

```bash
hemb machine update                 # every paired machine; or name some: hemb machine update 192.168.1.30
```

Each agent checks the build before using it: it must arrive whole (SHA-256), be for its processor, and run there
(`hemb version` must answer with the version it was sent for; a build made for a newer processor than a Core 2 or a
`kvm64` guest fails here, so build those with `GOAMD64=v1`). Only then does it keep the build it runs as
`hemb.old` beside it, swap the new one in with one rename, answer, and start again as the new build (same process,
so its service stays as it is). A refused build changes nothing. Machines that already run this version are
skipped (`--force` sends it anyway). An agent from before this command answers that it must be copied by hand once.

How it stays safe on the home network:

- The agent answers only this machine, private (home) addresses and, when its machine is on a mesh VPN like Tailscale
  itself, other addresses on that VPN (100.64.0.0/10), over HTTPS with its own certificate. So a machine can be
  paired and reached by its Tailscale address (`hemb machine pair 100.x.y.z <code>`).
- Pairing never sends the code. Each side proves it knows it with an HMAC bound to the agent's certificate, so a
  machine in the middle with another certificate can't pair as either side. Five wrong tries end the code.
- HEMB then keeps the agent's certificate fingerprint in `machines.<host>.agent` and a random key beside the config
  (`secrets/machine-<host>.agent-token`, mode 0600), and talks to no other certificate. The agent keeps only a hash
  of that key (`/etc/hemb/agent/controllers.json`). Reinstalling the other machine makes a new certificate: pair
  again.
- Pairing is root-level trust: a paired HEMB can install apps there. The agent only runs HEMB's own install steps
  for apps the request marks for its machine, one install at a time,
  and both sides must run the same HEMB version (`hemb machine update` sends this one's build there). Media and backups never pass through it.
- An app's secrets are made on this machine and sent with the install; a key the app makes during setup comes back
  and is kept here too, so this machine stays the one place they live.

What the other machine is told (`SubConfig`): the app to install, the other apps by address (the ones on this
machine by this machine's address), and that machine's `data_dir`, `media_dir`, `puid` and `pgid` from its
`machines` entry (otherwise the same folders and user as here). It is kept in `/etc/hemb/agent/hemb.json`.

### When a machine's address changes

HEMB knows a paired machine by its address. If the router's DHCP gives it a new one, its apps look off. Its agent's
certificate doesn't change, though, so HEMB can find it again:

```bash
hemb machine find 192.168.1.30            # looks on the networks you listed in setup (or name one after it)
```

It first asks the old address; if nothing answers there, it knocks on port 8781 of each address of your listed
networks (and only those) and keeps the one showing the same certificate. Then it moves its notes for that machine
to the new address: the `machines` entry, the apps on it, its agent's key and its shares' logins. It lists any other
setting that still names the old address (an app's URL, Home Assistant's address) for you to check, and nothing on
the machine itself changes. Run `hemb apply` afterwards so the links between apps use the new address. The lasting
fix is a DHCP reservation for that machine in the router. `hemb check` suggests this command when every app on a
paired machine stops answering.

## The library on a NAS: shares

When the media lives on a NAS, the machine that runs the apps mounts it, and the apps see an ordinary folder.
HEMB never copies or reads the files: it writes the setup for systemd, which does the mounting.

```bash
hemb share add nas.lan:/volume1/media /mnt/media             # NFS
hemb share add //nas.lan/photos /mnt/photos --ro             # SMB (Windows sharing, Samba); --ro: apps can't change it
hemb share login /mnt/photos                                 # its user name and password, kept beside the config
hemb share add nas.lan:/volume1/media /mnt/media --on 192.168.1.30   # on a paired machine
hemb share list
hemb apply
```

Then point the apps at it: `media_dir` in `hemb.json` (or `hemb machine set <host> media_dir=/mnt/media` for another
machine).

What `hemb apply` does on the machine the share is for, before any app is installed there:

1. Checks the mount program is installed (`mount.nfs` from `nfs-common`, `mount.cifs` from `cifs-utils`). If not,
   it says which package to install and the apps wait.
2. For SMB, writes the login to a file beside the config (`secrets/share-<at>.cifs`, mode 0600) that the mount reads.
   The password is never in a unit file or in `hemb.json`. SMB files are owned by `puid`:`pgid`.
3. Writes a systemd mount unit, `/etc/systemd/system/<at>.mount` (like `mnt-media.mount`), with `_netdev,nofail` and
   `ro` or `rw`, and has Docker wait for every share at boot (`docker.service.d/hemb-shares.conf`:
   `RequiresMountsFor=`). Files are rewritten only when they change.
4. Mounts it (`systemctl enable --now`). An app whose share isn't mounted isn't installed: it would start on an
   empty folder.

`hemb check` then tests the shares like `/etc/fstab` lines ("Share ... is ready before the apps"). NFS shares have no
login: the NAS allows this machine's address in its NFS permissions, and files keep the owner numbers they have
there, so give the apps the same `puid`/`pgid` as the NAS's owner (HEMB warns when a machine's numbers differ).

`hemb share remove` takes a share out of the config; the mount unit stays until you remove it (the command says how).

## Moving an app to another machine

```bash
sudo hemb move jellyfin --to r730.lan     # or --to local for the machine HEMB runs on; --dry-run shows the steps
```

The new machine must be paired. HEMB takes the app down where it runs now (its remove steps and
`docker compose down`, through that machine's agent when it isn't this one), keeping its data there, and the config
then says it runs on the new machine. Its data folders (the ones under `data_dir` that are its own; the media
library stays where it is) are listed with where they go, using each machine's own `data_dir`. HEMB then copies
them, and `hemb apply` installs the app there and points every link at the new address.

How the data is copied: straight from the machine that has it to the one that gets it, never through a third. Between
two paired machines, the old one's agent gives a one-time ticket (good for 15 minutes) and the new one's agent fetches
the data from it, checking its certificate by the fingerprint pinned at pairing. When the machine HEMB runs on is one
end, it sends or fetches the data itself. Owners, permissions, times, symbolic and hard links are kept. Every file's
SHA-256 is checked on arrival, and the copy is written beside its place (`<folder>.hemb-copy`) and only renamed into
place once all of it arrived and matched, so a copy cut off halfway never looks like the app's data. HEMB checks
there is room first. A folder that already holds files where the data goes (an older copy, when an app moves back to
a machine it ran on before) is never written over: it is renamed to `<folder>.before-move-<time>` and kept.

If the copy is cut off (a machine went off, the network dropped), the app is down on the old machine with all its data,
and `hemb apply` won't start it empty on the new one: it says to finish the move. Running the same `hemb move` again
copies the data and installs it; `hemb move <id> --to <old machine>` puts it back instead. The old machine keeps its
copy of the data after a move until you delete it. If the old machine doesn't answer at the start, nothing changes.

## Not yet (roadmap M3)

- The power-cut checks (start at boot, mounts before Docker) for apps on another machine.
- The setup wizard's "Where is your media?" step; shares are set with `hemb share` for now.

## Kubernetes, k3s and Docker Swarm

Not supported as an install target. The media and backup apps HEMB sets up run as one copy each with a local
database, so a cluster scheduler can't spread or fail them over; several Docker machines with the agent give the
same spread with far less to run. A Proxmox cluster is the simpler way to have a machine's apps restart elsewhere
when it dies (HEMB runs inside the VMs unchanged). For a home that already runs k3s, the plan is connect-and-check:
add each app by its address (`hemb add jellyfin https://jellyfin.k3s.lan`) and HEMB wires and checks the routes
without writing manifests.
