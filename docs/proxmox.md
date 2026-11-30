# Proxmox VE

Status: reading facts (`hemb proxmox connect|facts|node`) and planning (`hemb proxmox plan|set|grouping`) are built;
creating guests is next. The plan for letting HEMB create and look after guests (LXC containers and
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
  plus headroom, and the plan warns when peaks (`ram_peak_mb`) don't fit.
- `link_mbps < 1000`: avoid for media libraries, big downloads and backups targets; moving guests to or from it is
  slow when storage is local.
- `battery: no`: avoid for guests marked important (Home Assistant, the HEMB controller, backups).
- Storage: guest disks go on storage with `images`/`rootdir` content and room for `disk_mb` + growth; templates and
  ISOs on `vztmpl`/`iso` storage. Shared storage (NFS, Ceph) means a move doesn't copy the disk.

**Per app (catalog data, not Go)** — apps don't all install the same way. A new `guest` block in `component.json`
says what the app needs from the guest it lands in; most apps need nothing new (Docker in an LXC is the default):

```json
"guest": {
  "kind": "vm",                     // lxc (default) | vm | either
  "why": "Home Assistant OS is a whole operating system",
  "image": "haos-qcow2",            // for appliances: a disk image instead of a template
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

The wizard shows the plan as a list of guests with their apps and reasons. Every field can be changed: drag an app
to another guest, pick another node, switch LXC/VM, change cores/RAM/disk/storage/address, or leave an app out.
A change is saved as an override in `hemb.json`:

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

## 5. Apply

Each step is idempotent (check first, change only what differs):

1. **Template / image**: download the LXC template (`POST /nodes/{node}/aplinfo`) or VM image only if missing.
2. **Create the guest** (`POST /nodes/{node}/lxc` or `/qemu`) with the derived settings, an unused ID from
   `GET /cluster/nextid`, `onboot=1`, and a tag `hemb` so HEMB only ever touches guests it made or was told to adopt.
   A guest that already exists with that name is compared, not recreated; differences are shown, and only safe ones
   (RAM, cores, start on boot) are changed without asking.
3. **Start it** and wait until it answers.
4. **Install the agent inside**: the Proxmox API can't run commands inside a guest, so HEMB puts a one-time SSH key
   into the guest when creating it (`ssh-public-keys` for LXC, cloud-init for VMs), runs the agent installer with a
   fresh pairing code over the system `ssh` client, then removes the key. If that isn't possible, it is a `manual`
   step: "open the guest's Console in Proxmox and paste this one line".
5. **Pair and install apps**: the guest becomes an ordinary `machines` entry (platform `linux`, paired agent), and
   apps install through the agent exactly as on any other machine ([machines.md](machines.md)). Appliances (Home
   Assistant OS) get no agent; HEMB connects to them as it does today.

`hemb remove` of a guest HEMB created stops and deletes it only after asking, and backups (if configured) run first.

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
4. Apply: templates, create/compare guests, agent bootstrap, pairing, so the one HEMB installs apps on every node.
5. Wizard step: review and change the plan (web).
6. Later: passthrough (GPU, USB) from the device lists, backups through vzdump/PBS, migration with re-planned settings.

## Trying it on a real cluster

The cloud workspace can't reach a home network, so each PR is tested with a fake Proxmox API. To try it for real,
from a machine on the same network as the cluster: create the token above, then run `hemb proxmox connect` and
`hemb proxmox facts`, and compare the output with the Proxmox web page.
