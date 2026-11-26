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

## What HEMB does with it

- `hemb plan` lists the apps machine by machine and marks each route between machines with the address and port
  it uses. `hemb check` already tests those routes from the machine HEMB runs on.
- Warnings, without reaching the other machines:
  - a route between two different networks: the router or firewall must let it through, and discovery (Cast,
    DLNA, mDNS) doesn't cross;
  - a library on another machine whose owner (`puid`:`pgid`) differs from the user this machine's apps run as;
  - an entry no component uses (often a host spelled two ways), unless it is a machine that only holds media.
- After a power cut, a machine where every app fails is reported once, with its `power_on` note.

## Not yet (roadmap M3)

- Installing apps on another machine: `hemb agent` joins with a pairing code and runs apply and check there (S6).
  Until then `install` is only for this machine, and apps elsewhere are connected to by address.
- Mounting the library from a NAS (NFS or SMB) at boot, before the apps start (S6).
- Reading another machine's facts for itself: the agent reports them, and these entries stay for what HEMB can't
  read (names, how to turn it on).

## Kubernetes, k3s and Docker Swarm

Not supported as an install target. The media and backup apps HEMB sets up run as one copy each with a local
database, so a cluster scheduler can't spread or fail them over; several Docker machines with the agent give the
same spread with far less to run. A Proxmox cluster is the simpler way to have a machine's apps restart elsewhere
when it dies (HEMB runs inside the VMs unchanged). For a home that already runs k3s, the plan is connect-and-check:
add each app by its address (`hemb add jellyfin https://jellyfin.k3s.lan`) and HEMB wires and checks the routes
without writing manifests.
