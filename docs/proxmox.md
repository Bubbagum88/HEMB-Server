# Proxmox VE

Status: reading facts (`hemb proxmox connect|facts|node`), planning (`hemb proxmox plan|set|grouping`) and
creating guests (`hemb proxmox apply`: LXC containers with HEMB's agent inside, and Home Assistant OS in a VM) are
built, and so is the setup wizard's part (below). The plan for letting HEMB create and look after guests (LXC containers and
VMs) on a Proxmox VE host or cluster, then install apps inside them the way it installs on any other machine.

The rule from [design.md](design.md) holds here too: HEMB reads what each machine **provides**, matches it against
what each app **needs**, and asks the person for anything it can't read. Nothing in this design is written for one
cluster. A two-laptop cluster with a 10/100 network card, a single big server, and a three-node cluster with
shared storage are all just different facts going into the same rules.

**One HEMB for the whole home.** A single HEMB plans and manages every node and every guest, on any network the
person lists. It never needs a second HEMB per node: it creates guests through the Proxmox API, and inside each
guest it installs only `hemb agent`, a small helper that runs the Docker steps HEMB sends it
([machines.md](machines.md)). The agent has no plan, wizard or dashboard of its own.

## The flow

```
  read facts  ──►  rules  ──►  plan (proposed guests, with reasons)  ──►  person reviews / changes  ──►  apply
  (Proxmox API     (data,      (which apps share a guest, LXC or VM,      (wizard step or               (create guest,
   + answers)       per node)   node, CPU type, size, storage, network)    hemb proxmox set ...)         pair agent, install apps)
```

Setup stays **mostly automatic, with the person in charge of what and how**: HEMB proposes a full plan and says why
for every choice; the person can accept it as it is or change any part (which apps, which node, LXC or VM, size,
storage, address). Nothing is created until they confirm. After that, creating guests, pairing the agent and
installing apps run without further questions.

## 1. Facts HEMB reads (Proxmox API, read-only)

Connect with a Proxmox **API token**, never a password:

```bash
# on any node
pveum user add hemb@pve --comment "HEMB"
pveum acl modify / --users hemb@pve --roles PVEAuditor          # enough to read facts and plan
pveum user token add hemb@pve hemb --privsep 0                    # shows the secret once
```

```bash
hemb proxmox connect https://192.168.1.50:8006 --token 'hemb@pve!hemb'   # asks for the secret, shows the certificate fingerprint to confirm
hemb proxmox facts                                                       # what HEMB read, node by node
```

The secret is kept beside the config (`secrets/proxmox.token`, mode 0600) like every other secret, never in
`hemb.json`. Proxmox uses a self-signed certificate, so HEMB pins its SHA-256 fingerprint at connect time (the
person compares it with Node > System > Certificates), the same way it pins the agent's certificate.
Creating guests later needs a broader role (`PVEVMAdmin` on the nodes and `PVEDatastoreUser` on the storages);
`hemb proxmox facts` says when the token can read but not create.

| Fact | API call | Used for |
|---|---|---|
| nodes, online or not | `GET /cluster/status`, `GET /nodes` | where guests can go |
| quorum, cluster name, votes | `GET /cluster/status`, `GET /cluster/config/nodes` | which node keeps the cluster running; warn before HA without quorum |
| CPU model, threads, flags (SSE4.2, AES, AVX2, vmx/svm) | `GET /nodes/{node}/status` (`cpuinfo`) | VM CPU type, whether VMs can run at all, `x86_v2` apps |
| RAM total and in use | `GET /nodes/{node}/status` (`memory`) | sizes, LXC vs VM |
| storages: type, content, free, shared | `GET /nodes/{node}/storage` | where disks and templates go; whether moving a guest copies its disk |
| bridges and their ports | `GET /nodes/{node}/network` | the guest's network card |
| PVE version | `GET /version` | which API features to use |
| existing guests | `GET /cluster/resources?type=vm` | never reuse an ID or a name, adopt instead of recreate |
| LXC templates on hand | `GET /nodes/{node}/storage/{s}/content?content=vztmpl` | download one only when missing |
| PCI/USB devices | `GET /nodes/{node}/hardware/pci`, `.../usb` | passthrough (GPU, Zigbee stick), later |

**What the API can't tell**, so HEMB asks once and keeps the answer per node (`proxmox.nodes.<node>` in
`hemb.json`, set in the wizard or with `hemb proxmox node <node> key=value`):

| Answer | Why it matters |
|---|---|
| `link_mbps` (network speed) | the API shows the card, not its speed; a 100 Mb node is a poor home for big disks or a media library |
| `battery` (yes/no) | a node without one stops on every power cut; important guests go elsewhere |
| `power_on` | how to turn it back on (same meaning as in [machines.md](machines.md)) |
| `role` (`main`, `spare`, `test`) | the person's own preference, overrides the guesses below |
| `address_pool` | addresses guests may use, outside the router's DHCP range; empty = DHCP |

Once a node's agent is installed (optional), HEMB can read the link speed itself from `/sys/class/net/<if>/speed`
and stop asking.

## 2. Rules (facts → decisions)

Rules are small, named, and each produces a reason the plan can show. The person's answers and overrides always win.

**Cluster-wide**
- **VM CPU type**: the newest type *every* node can run, so guests start anywhere and can move:
  `x86-64-v4` > `x86-64-v3` > `x86-64-v2-AES` > `x86-64-v2` > `kvm64`, checked against each node's flags
  (v2 needs `cx16 lahf_lm popcnt sse4_1 sse4_2 ssse3`; `-AES` adds `aes`; v3 adds `avx avx2 bmi1 bmi2 f16c fma
  movbe xsave`; v4 adds `avx512f avx512bw avx512cd avx512dq avx512vl`). A guest pinned to one node may use that
  node's best type.
- **Quorum**: in a two-node cluster without a QDevice, losing one node can freeze guest management; HEMB warns and
  never turns on HA there.

**Per node**
- No `vmx`/`svm` (or KVM off): this node runs LXC only.
- No `sse4_2`: apps with `requires.x86_v2` can't run here, in a guest of any kind.
- RAM after Proxmox's own share (about 1 GB) is the budget; a guest's RAM is the sum of its apps' `requires.ram_mb`
  plus headroom, and the plan warns when peaks (`ram_peak_mb`) don't fit. A guest that fits nowhere at that size but
  would at its apps' everyday size (no room for peaks) is placed at that size in its turn and gets what is left once
  the others are placed, with a warning: the plan is never unplaceable when a smaller one works. A size the person
  chose is never shrunk.
- `link_mbps < 1000`: avoid for media libraries, big downloads and backups targets; moving guests to or from it is
  slow when storage is local.
- `battery: no`: avoid for guests marked important (Home Assistant, the HEMB controller, backups).
- Storage: guest disks go on storage with `images`/`rootdir` content and room for `disk_mb` + growth; templates and
  ISOs on `vztmpl`/`iso` storage. Shared storage (NFS, Ceph) means a move doesn't copy the disk.

**Per app (catalog data, not Go)** — apps don't all install the same way. A new `guest` block in `component.json`
says what the app needs from the guest it lands in; most apps need nothing new (Docker in an LXC is the default):

```json
"guest": {
  "kind": "either",                 // lxc (default) | vm | either
  "why": "...",                     // needed with vm: why it can't share a container
  "vm_image": { ... },              // it also comes as a whole system on a ready-made disk ("Home Assistant OS in a VM")
  "own_guest": true,                // never shares a guest with other apps
  "devices": ["usb"],               // passthrough it may want: usb, gpu (later PRs)
  "lxc_features": ["nesting"]       // what an LXC must allow (Docker inside LXC needs nesting, keyctl when unprivileged)
}
```

The existing `requires` (RAM, cores, disk, `x86_v2`, `gpu`, `docker`) already feed the rules; the `guest` block only
adds what is specific to Proxmox.

## 3. The plan

`hemb proxmox plan` (and the wizard step) proposes guests, for example:

```
guest hemb-media   LXC on pve2   2 cores  2048 MB  32 GB on local-lvm   bridge vmbr0  192.168.1.56
  apps: jellyfin, sonarr, radarr, qbittorrent
  why:  LXC: no app needs a full kernel and RAM is tight
        pve2: more threads (8 vs 2); its 100 Mb link is fine for this guest's 32 GB disk but the media library should be on a share
guest haos         VM on pve1    kvm64  2 cores 2048 MB  32 GB on local-lvm
  apps: home-assistant (Home Assistant OS)
  why:  VM: Home Assistant OS is a whole operating system
        kvm64: pve1 lacks SSE4.2, so newer CPU types would not start there or after a move
        pve1: has a battery and keeps quorum (the app is marked important)
```

How it decides, in order:
1. Group apps: apps marked `own_guest` or `kind: vm` get their own guest; the rest share one LXC per purpose
   unless the person chooses one big guest or one per app (`hemb proxmox grouping purpose|one|each`). Purposes,
   from the catalog category: **home** (hub, home, device), **voice**, **media** (media, tv, music, books, photos,
   downloads, and automation: the *arr helpers), **files** (files, backup, system).
   Sizes: RAM is the apps' usual use plus the largest single peak (less what 512 MB of swap can take) plus 384 MB
   for Debian and Docker (768 MB for a VM), rounded up to 256 MB; disk is 4 GB plus three times the apps' starting
   state (at least 8 GB); cores are 2, or 4 when an app is `burst`/`heavy`, capped at the node's threads.
2. Pick LXC or VM per group from the `guest` blocks.
3. Place important guests first, then the biggest. A node is ruled out when it can't run the guest at all (no
   VT-x for a VM, no x86-64-v2 for an app that needs it, not enough free RAM, no storage or bridge); the rest are
   scored: the person's `role`, a battery and the most quorum votes for important guests, a fast link for media
   and files, threads, and RAM left over. The reasons for the winner, and why each other node lost, are kept.
   A guest no node can take is shown with those reasons instead of overfilling a node.
4. Fill in the node-dependent settings: CPU type, storage ID, bridge name, address, LXC features, device IDs.

**Node-dependent settings are derived, never stored as facts.** A guest's configuration is computed from its node:
storage IDs, bridge names, CPU type, GPU and USB device paths and free RAM differ between nodes. So when the person
moves a guest to another node in the plan (or it is migrated later), HEMB re-runs step 4 for the new node and shows
what changes ("storage local-lvm → data2", "GPU passthrough not possible on pve1: no Intel graphics", "this move
copies 32 GB over a 100 Mb link: about 45 minutes"). Only the person's explicit choices are saved; everything
else is re-derived on every plan.

## 4. The person reviews and changes it

### In the setup wizard

1. **Welcome** asks what HEMB runs on: a computer of its own, Proxmox VE, a VM or container on something else
   (which one), a NAS (which one) or something else. HEMB only prefills a guess (`proxmox.Detect`: `/etc/pve` on a
   host, `container=lxc`, a QEMU DMI vendor); the person's answer is what counts and is saved as `home.platform`.
   With Proxmox it asks whether to spread the apps over the cluster or keep everything in this one guest.
2. **Where** (only when spreading): the address of any node, its certificate shown to compare with the node's
   web page before anything is sent, then the token ID and secret. The secret is the one thing saved before
   Install (`secrets/proxmox.token`, 0600); the page never gets it back. Each node shows what the API read, its
   warnings, and the questions the API can't answer: network speed, power cuts, role, address pool.
3. **Apps** (with its starting points) sizes the choices against the memory the nodes have free for new guests, not against the
   machine HEMB runs in.
4. **Guests** (before Review): the plan, one card per guest with its apps, node, cores, RAM, disk, address and the
   reasons ("Why this plan"). Every change is planned again at once and marked "you chose"; "Don't make it" skips a
   guest. Next stays off while a guest can't be made as planned.
5. **Install** saves the answers (`proxmox.in_guests: true`), makes each guest that isn't made yet (template,
   create, agent, pair, move the apps; the same steps as `hemb proxmox apply`), then installs every app in its guest
   through its agent. An app whose guest couldn't be made waits ("waits for its guest hemb-media"); it is never
   installed on HEMB's own machine instead. `hemb apply` follows the same rule.

### The plan's fields

Every field can be changed: pick another node, switch LXC/VM, change cores/RAM/disk/storage/address, move an app
to another guest, or leave a guest out. A change is saved as an override in `hemb.json`:

```json
"proxmox": {
  "url": "https://192.168.1.50:8006",
  "token_id": "hemb@pve!hemb",
  "fingerprint": "sha256:…",
  "nodes":  { "pve2": { "link_mbps": 100, "battery": false, "power_on": "press its power button" } },
  "grouping": "purpose",
  "guests": { "hemb-media": { "node": "pve1", "ram_mb": 3072 }, "hemb-home": { "apps": ["mosquitto-docker"] } }
}
```

After a change, `hemb proxmox set` shows what it did ("node: pve2 -> pve1", "storage: local-lvm -> nas",
"new: on pve2: it stops on every power cut"), including other guests that moved because of it.

Overrides are checked by the same rules: a choice that can't work (a VM on a node without VT-x, `x86-64-v3` on a
node without AVX2, more RAM than the node has) is refused with the reason; one that works but is unwise (an
important guest on a node without a battery) is allowed with a warning. The same edits work from the command line:
`hemb proxmox set hemb-media node=pve1 ram_mb=3072`, `hemb proxmox set hemb-home apps=+wyoming-piper` (move an
app in), `skip=yes` (don't make it), and an empty value (`node=`) to give the choice back to HEMB.

## 5. Apply: `hemb proxmox apply`

```bash
hemb proxmox apply --dry-run      # what would be made, with the exact create request
hemb proxmox apply                # make every planned guest (asks first; --yes doesn't)
hemb proxmox apply hemb-media     # only this one
sudo hemb apply                   # then install the apps in their guests, through their agents
```

The token needs more than reading now: `pveum acl modify / --users hemb@pve --roles PVEAdmin` (or PVEVMAdmin plus
PVEDatastoreUser). The machine running HEMB needs the `ssh` client (openssh-client) and must be the Linux amd64
build, because it copies itself into each guest as the agent. Each step checks first, so running it again only
finishes what is left:

1. **Template**: the newest Debian standard template Proxmox offers is downloaded to the node's template storage
   (`POST /nodes/{node}/aplinfo`), only when it isn't there yet.
2. **Create** (`POST /nodes/{node}/lxc`): an ID from `GET /cluster/nextid`, the planned cores, RAM, swap, disk and
   network (`ip=<address>,gw=<gateway>` or `ip=dhcp`), unprivileged, `nesting=1,keyctl=1` for Docker, `onboot=1`,
   started, tagged `hemb`, and a one-time SSH key for root. Proxmox lets only `root@pam` set `keyctl`; when it
   refuses the token, the guest is made with `nesting` alone and HEMB says how to add keyctl if Docker needs it.
3. **Address**: read back from the guest (`GET /nodes/{node}/lxc/{id}/interfaces`), so DHCP works too.
4. **Agent**: the Proxmox API can't run commands inside a guest, so HEMB signs in once over SSH with the one-time key
   (the system `ssh` client, its own `known_hosts` in the state folder), copies its own binary in as
   `/usr/local/bin/hemb`, installs Docker with Compose v2 from Debian's packages if missing, starts the
   `hemb-agent` service, and reads a fresh pairing code.
5. **Pair**: the guest becomes an ordinary paired `machines` entry (`proxmox_guest` names it), then the one-time key
   is taken out of the guest. From here on HEMB reaches it only through its agent.
6. **Move the apps**: the guest's apps get its address as their `host`, so `hemb apply` installs them there. A copy
   already running on this machine keeps running until it is stopped.

A guest that already exists (tagged `hemb`) is compared, not recreated: cores, RAM and start-at-boot are brought in
line, nothing else. If it isn't paired, HEMB says how to pair it from its Console.

### Home Assistant OS in a VM

Home Assistant runs as a container in a guest unless the person chooses the VM: in the wizard, "Make one for me" on
the Smart home step; on the command line, `hemb add home-assistant` and then
`hemb proxmox set haos kind=vm apps=home-assistant`. What the VM needs is data in the catalog
(`guest.vm_image` of `home-assistant`): where its releases are, the disk's name and size, the least RAM and cores.

- **Where**: a node with VT-x / AMD-V, an x86-64-v2 processor (HAOS 18.2 was
  [reported to hang on `kvm64`](https://github.com/home-assistant/operating-system/issues/5020)), 2 GB of free RAM and
  32 GB for the disk. An older node in the cluster can't take it, and doesn't hold its CPU type back either.
- **The disk**: Proxmox can't unpack the `.qcow2.xz` Home Assistant publishes, and downloading by itself needs rights
  the PVEAdmin role lacks. So HEMB downloads the `.ova` and passes the disk in it straight on to the node
  (`POST /nodes/{node}/storage/{storage}/upload`, `content=import`), keeping nothing on its own disk, and checks the
  SHA-256 GitHub publishes. A download that doesn't match is removed and never used. This needs Proxmox VE 8.4 or later
  and a folder storage with the content type Import; HEMB turns that on for `local` when no storage has it. The upload
  is removed once the VM has its own copy.
- **Create** (`POST /nodes/{node}/qemu`): UEFI without Secure Boot's keys, q35, virtio disk and network, the guest agent
  on, start at boot, tagged `hemb`. The disk is grown when more than 32 GB was chosen.
- **Address**: from the router (HAOS can't be given one from outside), read through the guest agent from the network
  card with the VM's MAC address, because the agent also lists HAOS's internal networks. HEMB asks the person to
  reserve it in the router.
- **Link**: there is no agent to pair and nothing to install. The VM becomes a `machines` entry with platform `haos`,
  `home-assistant` is linked there, and `home_assistant.url` points at it. The account and the access token are the
  person's steps.
- **Afterwards** HEMB leaves the VM's size alone: change it in Proxmox. A Home Assistant that already runs elsewhere is
  never moved into the VM; the plan says how to do it with a backup.

A cut while the VM is made is finished on the next run like a container's: the record also names the uploaded disk and
whether it was checked, so a half-finished upload is replaced and a good one is used again.
`TestPowerCutWhileMakingAVM` cuts it at every write and API call.

Home Assistant also has [an installer of its own](https://www.home-assistant.io/installation/proxmox/), a desktop app
that makes such a VM. One made with it (or by hand) is linked on the Smart home step with "Link the one I have".

Other apps can't be put in a VM yet: they run in Docker in a container.

To confirm on a real cluster: that Proxmox takes the `.vmdk` from the `.ova` as an upload; that a PVEAdmin token may
turn on Import for a storage and read the guest agent; how long the first start takes.

`hemb remove` of a guest HEMB created stops and deletes it only after asking, and backups (if configured) run first
(later).

### When making a guest is cut off

HEMB's machine may lose power, crash or be restarted while it makes a guest (pve2 has no battery; HEMB itself may
run in a container on a node). Proxmox carries on with a create it was sent, so the container can exist with no
agent in it. To finish it next time:

- Before the create request, HEMB writes `state/proxmox-guests/<guest>.json` (node, container ID, phase) and keeps
  the guest's one-time SSH key in `state/`. Both go only after the agent is paired, the config is saved and the
  key is out of the guest's `authorized_keys` (if that fails, it's tried again on the next run).
- The next `hemb proxmox apply`, or the web page's install (or its **Finish it**), finds the container by name.
  When the record names it, HEMB waits for any Proxmox task still on it, starts it if it's stopped, and goes on:
  address, agent, pairing. Nothing is made twice.
- A container with no record (made by hand, or by a HEMB before records) or whose key is lost is never touched;
  the message says how to pair it by hand, or `hemb proxmox undo <guest>` (`--force` without a record) to remove
  it and make it again. Undo only removes a container tagged `hemb` that isn't paired, so a guest holding apps is
  never removed by HEMB.
- A guest made before on a node that is **offline** now waits, with its apps; the other guests go on.
- Reads from the API are tried three times with growing waits when the connection breaks or Proxmox's proxy
  loses the node (502 to 504, 595, 596); a refusal is answered at once, and writes are never repeated (each
  step checks first instead). Waiting for a new container's address stops after 5 minutes.
- Docker's install in the guest first finishes packages a cut left half set up (`dpkg --configure -a`) and waits
  for the package lock.

The power-cut test (`internal/proxmox/fault_test.go`) cuts a guest's making at all 24 writes, API calls and SSH
commands, and fails each call once; every time, the next run ends with one container, paired, its apps moved and
no key left.

## Shares: a NAS or a router's USB drive for the guests

HEMB's guests are unprivileged containers, and those can't mount SMB or NFS themselves (the kernel only lets the
node mount them). So a share for the apps in guests goes through Proxmox:

1. **Storage on every node**: HEMB adds the share as Proxmox storage (`POST /storage`, type `cifs` or `nfs`, ID
   from the folder: `/mnt/media` -> `hemb-media`). Every node mounts it at `/mnt/pve/<storage>`, so a guest that
   moves to another node still finds it. It is added with `content=backup` and `create-subdirs=0` (Proxmox wants
   a content type; nothing is written there unless someone sends backups to it). A storage with that ID that
   points somewhere else is an error, never changed.
2. **File owner**: an unprivileged container's user 1000 is the node's user 101000. SMB storage is mounted with
   `uid=101000,gid=101000` (the apps' PUID/PGID + 100000), so inside the guests the library belongs to the user
   the apps run as. NFS keeps the owners the NAS has: give the folder to 101000 there, or squash to it.
3. **Into the guests**: each guest HEMB made (or only those listed in `guests`) gets
   `mpN: /mnt/pve/<storage>,mp=/mnt/media` (`ro=1` for a read-only share), then restarts once so it sees it.
   Proxmox lets only `root@pam` pass a node's folder into a container. With HEMB's usual token that step comes
   back as a "needs you" with the exact command for the node's Shell (`pct set <id> -mp0 ... && pct reboot <id>`);
   `hemb proxmox apply` checks it the next time.
4. **media: true**: those guests' `media_dir` is the share, so the apps there use it as their library.

Set it in the wizard's Storage step (with the cluster: "Keep the library on a shared folder") or with
`hemb share add //192.168.1.231/usb /mnt/media --proxmox --media [--smb-version 2.0] [--guests hemb-media]`,
`hemb share login /mnt/media --proxmox` (the login is kept beside the config and given to Proxmox, which keeps it
in `/etc/pve/priv/storage/`), then `hemb proxmox apply` or the wizard's Install. In `hemb.json`:

```json
"proxmox": { "shares": [ { "source": "//192.168.1.231/usb", "at": "/mnt/media", "media": true, "smb_version": "2.0" } ] }
```

To confirm on a real cluster: `create-subdirs` (Proxmox VE 8.0 and later); that a token's bind-mount refusal is
403 "Only root can pass arbitrary filesystem paths"; that a guest started at boot before the node has mounted the
storage sees an empty folder until it restarts (if so, HEMB's check should catch it). A router's USB sharing often
speaks only SMB 2.0, or SMB 1 (which Proxmox doesn't offer: turn on SMB 2 in the router).

## Drives on a node

A USB stick, memory card or old disk plugged into a node can be the library for the apps in the guests on that
node. Proxmox's API can list disks, but it can't mount one that already has files (its disk tools format), and it
lets only `root@pam` pass a node's folder into a container. So HEMB puts its small agent on the node too: the same
`hemb agent` as in the guests, with nothing else installed (no Docker; apps never run on the node).

1. **Let HEMB in once** (wizard, Storage step, "A drive plugged into a node"): HEMB shows one line to run in the
   node's Shell in Proxmox's web page. It adds a one-time key to root's `authorized_keys`, which Proxmox shares
   across the cluster. HEMB signs in once over SSH, copies itself in, starts `hemb-agent`, pairs with it, and takes
   the key out again (rewriting the shared file in place, never replacing its link). The node becomes a paired
   `machines` entry with `proxmox_node`.
2. **List** (`GET /v1/drives` on the agent): `lsblk`, read-only. Left alone, with the reason shown: the system's
   disk, LVM, ZFS, RAID and swap members, drives mounted outside `/mnt` or `/media`, and drives with no filesystem
   HEMB can read. **HEMB never formats a drive.**
3. **Choose**: the person picks the drive, reads that everything on it becomes visible to the apps (move personal
   files off, or choose read-only), and ticks the box to let HEMB mount it. Saved as `proxmox.drives`:
   `{"node": "pve1", "uuid": "6A3F-1B2C", "label": "MEDIA", "fstype": "exfat", "at": "/mnt/media", "media": true}`.
4. **Mount** (Install, `POST /v1/drives/mount`): a systemd mount unit by filesystem ID at `/mnt/hemb/<label>`,
   `nofail` with a 15 s device timeout, so the node starts without it. exFAT, FAT and NTFS have no file owners, so
   they are mounted with `uid=101000,gid=101000,umask=0002` (the apps' user in an unprivileged container). ext4,
   XFS and btrfs keep their owners. `pve-guests.service` *wants* the mount and starts after it (never requires it:
   a missing drive must not stop every guest). A drive already mounted under `/mnt` or `/media` (by hand) is used
   where it is, and HEMB writes no mount of its own.
5. **Into the guests** (`POST /v1/lxc/mount`): the agent checks that something is mounted there, then
   `pct set <id> -mpN <folder>,mp=/mnt/media` and `pct reboot` when the guest runs. Only guests **on the same node**
   can get a node's drive; the Guests step says to put the media guest there. With `media: true` those guests'
   `media_dir` is `/mnt/media`.

The agent on a node also does step 3 of "Shares" (passing `/mnt/pve/<storage>` into a guest), so with it
there are no `pct` commands for the person to run.

### HEMB's own container

When HEMB runs in a container on the cluster (found by its host name), the Where step shows its memory and
offers to set it to 512 MB: once the apps run in their own guests, HEMB needs little, and the rest of the
node's memory is better spent on them. Only that container's `memory` is changed, and only when the person
presses the button.

### Sharing a node's drive on the network

So the family can add files from a computer or phone, the Storage step can also share the drive from its node
("Also share it on your home network from pve1"). The person picks the share name and one login, and types its
password on the page; it is kept beside the config (`secrets/proxmox-smb-<node>-<share>.password`, 0600), never in
`hemb.json`. On Install the node's agent (`POST /v1/smb/share`):

1. checks that something is mounted at the drive's folder (never shares an empty folder on the system disk);
2. installs Samba if it is missing (`apt-get install samba`);
3. finds the shares already there (`testparm -s`). **A share made by hand is kept as it is:** if it already shares
   that folder, nothing is changed (the page shows it as "already shared"); if its name is taken by another
   folder, HEMB stops and asks for another name;
4. makes the login if Samba doesn't have it (a system user with no shell or home, `smbpasswd -a` with the password
   on stdin, never on a command line); an existing login keeps its password;
5. writes HEMB's share into `/etc/samba/hemb.conf` (smb.conf gets one `include` line), with `valid users` the login,
   `force group` the apps' group (`101000` as the node sees it, so the containers and the family can both write),
   and `hosts allow` the node's own network (read from the interface with the node's address) and nothing else;
6. checks the config with `testparm` (and puts both files back if Samba refuses it), then starts or reloads `smbd`.

Guests on the other nodes get the drive **through that share**: Proxmox mounts it as CIFS storage
(`hemb-<node>-<share>`) on the other nodes only, and it is passed into those guests like any share above. For a
share made by hand, the page asks for its login's password once (HEMB doesn't change it); without it, those guests
get a step for the person instead.

Samba runs on the node, not in a guest: the drive is plugged into the node, and a guest would need the drive passed in
and the same node anyway. It is the one program HEMB installs on a node besides its agent, and only when asked.

## USB sticks

A Zigbee or Z-Wave stick plugged into a node can go to Home Assistant's guest on that node, whether that is the Home
Assistant OS virtual machine or a container. In the wizard it is on the Guests step, under Home Assistant's guest;
picking a stick puts a guest that isn't made yet on the stick's node. In a terminal:

```bash
hemb proxmox usb                          # the sticks on each node, and which guest has them
hemb proxmox usb give haos skyconnect     # part of the name, the ID (10c4:ea60) or the /dev/serial/by-id path
hemb proxmox usb take haos                # take it out again
```

It is kept in `hemb.json` under `proxmox.usb`:
`{"node": "pve2", "guest": "haos", "id": "10c4:ea60", "name": "Nabu Casa SkyConnect", "path": "/dev/serial/by-id/..."}`.

- **Finding them:** Proxmox lists a node's USB devices only to its administrator, so HEMB's agent on the node (see
  "Drives on a node") reads them from the kernel (`GET /v1/usb`, read-only). Hubs, drives, keyboards, mice and network
  adapters are left out: passing on a USB network adapter could cut the node off.
- **A virtual machine** gets it through a Proxmox resource mapping HEMB makes (Datacenter > Resource Mappings,
  `hemb-10c4-ea60`), which the token's PVEAdmin role allows (Proxmox VE 8 or newer). The stick may be plugged into any
  port of the node; only when two sticks with the same ID are there does HEMB hold on to the port. Without the agent, the
  ID that `lsusb` shows is enough.
- **A container** gets the stick's serial port by its lasting name. Only root may do that, so the agent runs
  `pct set <id> -devN /dev/serial/by-id/...,mode=0660` (`POST /v1/lxc/device`) and restarts the container if it runs.
  HEMB then sets Home Assistant's options `usb_stick` and `usb_path`, and the next apply passes the port on to its
  Docker container. One stick per container.
- **Keep it plugged in.** Proxmox doesn't start a container whose device is missing ("Device ... does not exist"). Plug
  the stick back in and start the container, or take it out: `pct set <id> --delete devN`, then
  `hemb proxmox usb take`. After unplugging and replugging it while the container runs, restart the container.
- The last step is in Home Assistant: Settings > Devices & services shows the stick under Discovered, or you add Zigbee
  Home Automation and pick its serial port. HEMB says so when it has handed the stick over.
- On a plain Docker machine the same options work: set `usb_stick` to yes and `usb_path` to the name under
  `/dev/serial/by-id`.
- A Coral USB stick has no serial port and changes its ID once it is in use, so it isn't handed to containers, and in a
  virtual machine it needs a mapping made by hand.

Tested with a fake Proxmox and agent only. To confirm on real hardware: the serial port working inside Docker in an
unprivileged container, and a running virtual machine seeing the stick without a restart.

## Graphics for the media apps

Jellyfin, Plex, Emby, Tdarr, Unmanic and ErsatzTV can convert video with a node's Intel or AMD graphics, which takes far
less of its processor. In the wizard it is on the Guests step, under the media apps' container ("Graphics for converting
video"). In a terminal the app's own option says it:

```bash
hemb options jellyfin gpu=intel-amd
hemb proxmox apply                  # lends the container the node's graphics
sudo hemb apply                     # passes them on to Jellyfin
```

- There is no setting of its own in `proxmox`: wherever an app set to `gpu=intel-amd` runs in a container HEMB made, that
  container gets the first Intel or AMD render node of its node.
- HEMB's agent on the node finds it (`GET /v1/graphics`, read-only) and runs
  `pct set <id> -devN /dev/dri/renderD128,gid=44,mode=0660` (44 is the video group on Debian), then restarts the container
  if it runs. Without the agent, HEMB prints the command. A container that has `/dev/dri` already is left alone.
- The node and other containers go on using the same graphics; nothing is taken away from them.
- Turning the option off leaves the device in the container, where nothing uses it. Take it out with
  `pct set <id> --delete devN` before removing a graphics card: a container whose device is missing doesn't start.
- Then turn it on in the app itself (Jellyfin: Dashboard > Playback > Transcoding).
- **Not done by HEMB:** NVIDIA cards, which need the same driver version on the node and in the container, and giving a
  whole card to a virtual machine (it needs IOMMU turned on in the BIOS and takes the card away from the node).

Tested with a fake Proxmox and agent only. To confirm on real hardware: converting video in Docker in an unprivileged
container.

## Backups of the guests

Proxmox backs up whole guests itself (`vzdump`); HEMB sets that up and looks whether new backups keep coming. In the
wizard it is on the Backups step ("Have Proxmox back them up every night"); in a terminal:

```bash
hemb proxmox backup                                   # which storage takes backups; later: how the backups stand
hemb proxmox backup storage=nas-backup                # every night at 03:30, keeping 3 daily, 2 weekly, 1 monthly
hemb proxmox backup schedule="sat 02:00" keep=1,4,2   # change something
hemb proxmox backup now hemb-home                     # one guest (or all of them) at once
hemb proxmox backup off                               # take the job away; the backups stay
```

It is kept in `hemb.json` under `proxmox.backup`. HEMB makes one backup job in Proxmox, `hemb-guests` (Datacenter >
Backup), and never touches another. What it sets: the storage, the time, how many to keep, and which guests. The mode
(snapshot, so guests keep running), compression and notifications can be changed in Proxmox and stay that way, and a
job turned off there stays off (HEMB says so).

- **Which guests:** the ones HEMB made. They are put in the Proxmox pool `hemb` and the job backs up the pool, so a
  guest made later is covered without changing the job. A guest in a pool of your own is left there and reported.
  `all=yes` backs up every guest on the cluster instead, HEMB's own container included.
- **Where to:** any storage with "Backup" under Content: a NAS share (also one HEMB added, if it isn't read-only), a
  folder, a Proxmox Backup Server. HEMB warns about storage on the node itself: it is lost with the node's disk.
- **What isn't in them:** folders and drives passed into a container (the media library). The apps' settings and
  databases, on the guest's own disk, are.
- **Rights:** Proxmox lets only its administrator (`Sys.Modify` on `/`) change backup jobs, and the PVEAdmin role
  lacks that. HEMB tries with its token, then through its agent on a node (`POST /v1/pve/backup-job`, which can
  change only the job `hemb-guests`), and otherwise shows the `pvesh` command to run once in a node's Shell. The
  token needs nothing extra for the pool, the storage and `backup now`.

`hemb check` and the dashboard say when a guest's newest backup is more than a day overdue, with what the last run
ended with. The list is read at most once an hour, so a sleeping NAS isn't woken every minute.

### A Proxmox Backup Server

```bash
hemb proxmox backup server 192.168.1.60 --datastore main --user hemb@pbs
```

HEMB shows the server's certificate to compare (Dashboard > Show Fingerprint there), asks for the password (kept in
`secrets/proxmox-backup-server.password`, 0600, and given to Proxmox), and adds it as the storage `hemb-pbs`
(`--storage` for another name). The user, or an API token like `hemb@pbs!proxmox`, needs the **DatastorePowerUser**
role on the datastore: with DatastoreBackup alone, Proxmox can't remove old backups. It stores only what changed, so
HEMB keeps more there: 7 daily, 4 weekly, 6 monthly.

### Putting a guest back

In Proxmox: the guest > Backup > pick one > Restore (or the storage > Backups when the guest is gone; give it its old
ID). It comes back with its address and HEMB's agent, so HEMB finds it as before. A folder or drive passed into the
container may need passing in again: `hemb proxmox apply` checks that.

To confirm on a real cluster: the whole flow with a PVEAdmin token (the rights above were read from Proxmox's
source), the `pvesh` command, and a backup to a real Proxmox Backup Server.

## What stays the same

- HEMB is never in the data path: it calls the Proxmox API to create and check guests, then apps talk to each other.
- No outside Go modules: the client is plain `net/http` + `encoding/json`.
- HEMB never scans for Proxmox hosts; the person gives the address.

## Build order (small PRs)

1. This document. (done)
2. (done) `internal/proxmox`: API client (token, pinned certificate), read facts, the cluster-wide and per-node rules;
   `hemb proxmox connect|facts|node`. Read-only, tested with a fake API and fixtures (one of them a two-node
   cluster with an old CPU and a 100 Mb node).
3. (done) Catalog `guest` block + the planner (grouping, LXC/VM, node scoring, derived settings, reasons);
   `hemb proxmox plan|set`; re-derive on node change.
4. (done) Apply: templates, create/compare guests, agent bootstrap, pairing, so the one HEMB installs apps on every node.
5. (done) Wizard: what HEMB runs on, connect, node answers, review and change the plan, Install into guests.
6. (done) Shares for guests: Proxmox storage on every node, passed into the guests (above).
   (done) Drives on a node, HEMB's agent on the nodes, right-sizing HEMB's own container, sharing a node's drive
   on the network (Samba on the node).
7. (done) Home Assistant OS in a VM.
8. (done) Backups of the guests through vzdump, to any storage or a Proxmox Backup Server.
9. (done) USB sticks for Home Assistant's guest.
10. (done) Intel and AMD graphics for the media apps' containers.
11. Later: NVIDIA and whole graphics cards for virtual machines, migration with re-planned settings.

## Trying it on a real cluster

Step by step, with every command to type (the container for HEMB, the token, the fingerprint, the wizard):
[install-by-hand.md](install-by-hand.md).

The cloud workspace can't reach a home network, so each PR is tested with a fake Proxmox API. To try it for real,
from a machine on the same network as the cluster: create the token above, then run `hemb proxmox connect` and
`hemb proxmox facts`, and compare the output with the Proxmox web page.
