# Installing HEMB by hand

This guide is for someone typing every step themselves: it gets HEMB onto a machine and running, up to the point
where HEMB's **setup wizard** in the browser takes over. Every command can be copied and pasted as it is. Where a
command has something you must change (an address, a number), it is set once at the top of the block, like
`IP=192.168.1.52/24`.

You don't need to know Go or Linux well. You do need:

- a terminal on the machine (a keyboard and screen, SSH, or the Proxmox web console), signed in as **root** (or
  put `sudo` in front of each command);
- the machine on your home network, with an address that doesn't change (see [Pick an address](#pick-an-address));
- about 1 GB of free disk for HEMB and its build tools, plus room for the apps you'll install later.

## Contents

1. [Which path is yours](#1-which-path-is-yours)
2. [Pick an address](#pick-an-address)
3. [Proxmox VE: make a container for HEMB](#3-proxmox-ve-make-a-container-for-hemb)
4. [Other machines: get a Linux system ready](#4-other-machines-get-a-linux-system-ready)
5. [Install HEMB](#5-install-hemb)
6. [Start HEMB at boot](#6-start-hemb-at-boot)
7. [Open the setup wizard](#7-open-the-setup-wizard)
8. [Proxmox VE: let HEMB use the cluster](#8-proxmox-ve-let-hemb-use-the-cluster)
9. [Updating HEMB later](#9-updating-hemb-later)
10. [When something goes wrong](#10-when-something-goes-wrong)

## 1. Which path is yours

HEMB is one program, `hemb`, that runs on a Linux machine. Its web page (port 8780) holds the setup wizard and,
afterwards, the dashboard. The apps it installs run in Docker, on that machine or on other machines HEMB manages.
There is always **one** HEMB: other machines and Proxmox guests only get a small helper (`hemb agent`), and HEMB
puts that in for you.

| Your machine | What to do |
|---|---|
| **Proxmox VE** host or cluster | Section 3 (a container for HEMB), then 5, 6, 7 and 8 |
| A PC, mini PC or old laptop with **Debian or Ubuntu** | Section 4, then 5, 6 and 7 |
| A **Raspberry Pi** (3, 4 or 5) | Section 4 with Raspberry Pi OS (64-bit is best), then 5, 6 and 7 |
| A **VM** on Hyper-V, VirtualBox, VMware/ESXi, Unraid or TrueNAS | Make a Debian 13 VM (section 4), then 5, 6 and 7 |
| A **NAS** (Synology, QNAP, TrueNAS, Unraid, OpenMediaVault) | Read [NAS](#a-nas) in section 4 first |
| Windows or Mac | Only for trying the page: HEMB installs apps on Linux. See [Windows or Mac](#windows-or-mac) |

There are two ways to get HEMB itself (section 5): **download a ready-made build** once a release is published, or
**build it from the source code**, which works today. Building takes a few minutes and one extra tool (Go).

## Pick an address

HEMB's page, and the apps it installs, are found by their address on your network, so the machine running HEMB
needs one that stays the same. Either:

- give it a **static address** that's outside the range your router hands out (check the router's DHCP settings;
  many routers hand out `.100` to `.200`, so something like `192.168.1.52` is usually free), or
- leave it on DHCP and add a **reservation** for it in the router, so it always gets the same one.

You'll also want your router's address (the **gateway**, often `192.168.1.1`) and your network's size (almost
always `/24`). On any Linux machine already on the network, `ip route | grep default` shows the gateway.

Before you use an address, check nothing answers on it (no reply is what you want):

```bash
ping -c 2 192.168.1.52
```

## 3. Proxmox VE: make a container for HEMB

HEMB runs well in a small **LXC container** (lighter than a VM). Do these steps on any one node, in its **Shell**
(the node in the Proxmox web page > Shell) or over SSH as root.

### 3a. Choose the numbers

Change these to suit your cluster, then paste the block. It only sets names for the next steps.

```bash
CTID=200                       # the container's ID: any free number (Proxmox shows used ones in the tree)
NODE=$(hostname)               # the node you're on; the container is made here
STORAGE=local-lvm              # where its disk goes: see the list from "pvesm status" below
DISK=32                        # disk size in GB: HEMB needs little, but "keep everything here" needs room for apps
RAM=2048                       # memory in MB
CORES=2
IP=192.168.1.52/24             # the address you picked, with /24
GW=192.168.1.1                 # your router
BRIDGE=vmbr0                   # the network bridge, almost always vmbr0
```

Not sure about `STORAGE` or `BRIDGE`? These list what this node has:

```bash
pvesm status                   # storages: use one whose Type is lvmthin, zfspool or dir (local-lvm, local-zfs...)
ip -br link | grep vmbr        # bridges
```

### 3b. Download the Debian 13 template

```bash
pveam update
TEMPLATE=$(pveam available --section system | awk '/debian-13-standard/ {print $2}' | sort -V | tail -1)
echo "$TEMPLATE"               # should print something like debian-13-standard_13.1-2_amd64.tar.zst
pveam download local "$TEMPLATE"
```

If `echo` prints nothing, run `pveam available --section system` and copy the newest `debian-13-standard...` name
by hand: `TEMPLATE=debian-13-standard_...tar.zst`.

### 3c. Create and start the container

```bash
pct create "$CTID" "local:vztmpl/$TEMPLATE" \
  --hostname hemb \
  --cores "$CORES" --memory "$RAM" --swap 512 \
  --rootfs "$STORAGE:$DISK" \
  --net0 "name=eth0,bridge=$BRIDGE,ip=$IP,gw=$GW" \
  --nameserver "$GW" \
  --unprivileged 1 \
  --features nesting=1,keyctl=1 \
  --onboot 1 \
  --tags hemb \
  --start 1
```

What the less obvious parts do:

- `--unprivileged 1`: the container's root is not the node's root. Safer, and what Proxmox recommends.
- `--features nesting=1,keyctl=1`: lets Docker run inside the container. You need it if HEMB will install apps
  in this same container ("Keep everything here" in the wizard). Only `root@pam` may set `keyctl`; you are root
  in the node's shell, so this works.
- `--onboot 1`: starts the container when the node starts, so HEMB comes back after a power cut.

Check it's running and has its address:

```bash
pct status "$CTID"             # status: running
pct exec "$CTID" -- ip -br addr show eth0
```

### 3d. Go inside it

```bash
pct enter "$CTID"
```

Your prompt changes to `root@hemb`. Everything in sections 4 to 7 happens **inside** this container. (`exit` takes
you back to the node.)

Inside, bring Debian up to date and add the tools the next steps use:

```bash
apt update && apt full-upgrade -y
apt install -y curl ca-certificates git openssh-client
```

`openssh-client` matters on Proxmox: when HEMB makes guests for your apps, it signs in to each new guest once over
SSH to put its helper there.

Then skip to [section 5](#5-install-hemb). (You don't need Docker in this container if you'll spread the apps over
the cluster; if you'll keep everything here, do [Docker](#docker) from section 4 too.)

**A VM instead of a container?** Make a Debian 13 VM in the web page (Create VM, the Debian netinst ISO, a static
address during install), then follow section 4. On an old CPU without SSE4.2 (Core 2 era), set the VM's
**CPU type to `kvm64`** (Hardware > Processors), or Debian won't boot: `qm set <vmid> --cpu kvm64`.

## 4. Other machines: get a Linux system ready

### Debian, Ubuntu or Raspberry Pi OS

Any 64-bit PC back to the Core 2 era works, and a Raspberry Pi 3, 4 or 5. Debian 13 (or 12), Ubuntu 24.04 or
newer, or Raspberry Pi OS (64-bit if your Pi supports it). Install it the normal way, give the machine its fixed
address (during install, or with a router reservation), then sign in and run:

```bash
sudo -i                        # become root; the rest of this guide assumes you are
apt update && apt full-upgrade -y
apt install -y curl ca-certificates git openssh-client
```

### Docker

HEMB installs apps as Docker containers, so the machine where apps will run needs **Docker with Compose v2**
(`docker compose`, not the old `docker-compose`). Docker's own install script handles Debian, Ubuntu and Raspberry
Pi OS:

```bash
curl -fsSL https://get.docker.com | sh
docker compose version         # should print "Docker Compose version v2..."
```

On Proxmox, when HEMB spreads apps over the cluster, it installs Docker in each guest it makes, so you can skip
this inside HEMB's own container.

### A VM on something else

On Hyper-V, VirtualBox, VMware/ESXi, Unraid or TrueNAS: make a VM with Debian 13, 2 cores, 2 GB RAM and 32 GB disk
or more. Set its network card to **bridged** (VirtualBox: "Bridged Adapter"; Hyper-V: an external virtual
switch), so it gets an address on your home network, not a private one behind the host. Then follow the Debian
steps above.

### A NAS

Running HEMB directly on a NAS's own system hasn't been tried yet, and most NAS systems make it awkward (TrueNAS
SCALE's system is read-only, Unraid's lives in memory, Synology and QNAP have no `apt`). For now, the reliable way
is a **small Debian VM on the NAS** (Synology Virtual Machine Manager, QNAP Virtualization Station, TrueNAS or
Unraid VMs), or HEMB on another machine. In the wizard, the Storage step and `hemb share add` then point the apps
at the NAS's shared folders ([machines.md](machines.md)).

### Windows or Mac

There are Windows and Mac builds, but they can only show the page, scan and check: installing apps happens on a
Linux server. To try HEMB on Windows, a Debian VM (Hyper-V or VirtualBox, bridged as above) is the better way.

## 5. Install HEMB

Pick **one** of the two ways. Both put the program at `/usr/local/bin/hemb`.

### 5a. From a published release (the short way)

Once a release is published on the GitHub Releases page, one line downloads the right build for the CPU, checks
it and installs it:

```bash
curl -fsSL https://github.com/Bubbagum88/HEMB-Server/releases/latest/download/install.sh | HEMB_NO_SETUP=1 bash
hemb version
```

`HEMB_NO_SETUP=1` skips the terminal setup questions, because the wizard in the browser asks the same things.

If there's no release yet, the download fails with "not found": use 5b.

### 5b. Build it from the source code

**Install Go.** HEMB needs Go 1.26 or newer. The `golang` package in Debian and Ubuntu is older than that, so get
Go from go.dev instead. This picks the newest version and the right build for your CPU:

```bash
ARCH=$(dpkg --print-architecture)            # amd64, arm64 or armhf
[ "$ARCH" = armhf ] && ARCH=armv6l           # Go calls 32-bit Raspberry Pi builds armv6l
GOV=$(curl -fsSL 'https://go.dev/VERSION?m=text' | head -1)
echo "$GOV for $ARCH"                        # like: go1.26.11 for amd64
curl -fsSL "https://go.dev/dl/$GOV.linux-$ARCH.tar.gz" -o /tmp/go.tgz
rm -rf /usr/local/go && tar -C /usr/local -xzf /tmp/go.tgz && rm /tmp/go.tgz
echo 'export PATH=$PATH:/usr/local/go/bin' > /etc/profile.d/go.sh
export PATH=$PATH:/usr/local/go/bin
go version
```

**Get the source code** into `/opt/hemb`:

```bash
git clone https://github.com/Bubbagum88/HEMB-Server.git /opt/hemb
```

**Build and install:**

```bash
cd /opt/hemb
go build -trimpath -ldflags "-s -w -X main.version=$(git describe --tags --always)" -o /tmp/hemb ./cmd/hemb
install -m 755 /tmp/hemb /usr/local/bin/hemb && rm /tmp/hemb
hemb version
```

On an old or small machine (a Core 2, a Raspberry Pi 3) the first build can take 5 to 10 minutes, and looks stuck
while it works. That's normal. The build runs on every 64-bit PC back to the Core 2 era.

> **Building on another computer instead.** If the machine is too small to build on, build on your own PC (with
> Go installed) and copy the program over. In PowerShell on Windows, in the source folder:
> `$env:GOOS="linux"; $env:GOARCH="amd64"; go build -o hemb ./cmd/hemb` (`arm64` for a 64-bit Pi), then
> `scp hemb root@192.168.1.52:/usr/local/bin/hemb` and, on the machine, `chmod 755 /usr/local/bin/hemb`.

## 6. Start HEMB at boot

HEMB's page runs as a system service, so it starts by itself after a restart or a power cut. It has to run as
root to install apps from the page. Paste this whole block:

```bash
hemb service install
systemctl status hemb --no-pager
```

(`hemb service install` writes `/etc/systemd/system/hemb.service`, the unit shown in
[power-cut-recovery.md](power-cut-recovery.md), and enables and starts it.)

`status` should say **active (running)**. HEMB keeps its settings in `/etc/hemb/` (`hemb.json`, and secrets in
`/etc/hemb/secrets/`, readable by root only) and its logs in `/var/lib/hemb/`.

If the machine runs a firewall (`ufw` on Ubuntu), let the page through: `ufw allow 8780/tcp`.

## 7. Open the setup wizard

The page asks for a key the first time, so you don't type a password; you open a **sign-in link** instead:

```bash
hemb link
```

It prints one or more links like `http://192.168.1.52:8780/?key=...`. Open the one with the machine's home address
in a browser on any computer or phone on your home network. The link signs that browser in and the key leaves the
address bar. Keep the link private: it is the password. (Run `hemb link` as root, the same as the service, so it
reads the same key.)

From here, **the wizard takes over**: what HEMB runs on, what the server is for, which apps, where your media is,
backups, Home Assistant, voice and passwords, then a review. Nothing is installed until you press **Install** on
the last page. Every answer can be changed later with **Change setup** on the dashboard: it opens on
the summary, you edit only the step you want (any step can be opened directly), and **Apply changes** sets up just
that change.

The first question is **What does HEMB run on?** Pick what's true; HEMB's guess only fills it in:

- *A computer of its own* for a PC, mini PC, laptop or Pi;
- *Proxmox VE* if you followed section 3 (then see section 8);
- *A VM or container elsewhere* or *A NAS* with which one.

## 8. Proxmox VE: let HEMB use the cluster

On Proxmox, the wizard asks **Where should the apps go?**

- **Keep everything here**: every app runs in Docker inside HEMB's own container. Simple; needs Docker in it
  (section 4) and the `nesting,keyctl` features from section 3c. Nothing more to do here.
- **Spread the apps over the cluster**: HEMB makes a container for each group of apps, on the node that suits it,
  and puts its helper inside. For this it needs an **API token**, made once in Proxmox as below.

### 8a. Make HEMB's user and API token

On any node's Shell (not inside HEMB's container):

```bash
pveum user add hemb@pve --comment "HEMB"
pveum acl modify / --users hemb@pve --roles PVEAdmin
pveum user token add hemb@pve hemb --privsep 0
```

The last command prints a table with a **value** like `1a2b3c4d-....`: that's the **secret**. Copy it now; Proxmox
never shows it again. (Lost it? `pveum user token remove hemb@pve hemb`, then the `token add` line again.)

What these do: `hemb@pve` is a Proxmox user only HEMB uses (it can't sign in to the web page; it has no password).
`PVEAdmin` on `/` lets it make containers on every node and storage. `--privsep 0` gives the token the same rights
as the user. If you'd rather HEMB only read and plan, use `--roles PVEAuditor`; the wizard then says it can plan
but not make guests, and you can change the role later and press **Read it again**.

The same can be done in the web page: Datacenter > Permissions > Users (Add), > Permissions (Add > User
Permission, path `/`, role PVEAdmin), > API Tokens (Add, untick **Privilege Separation**).

### 8b. The certificate fingerprint

Proxmox uses its own certificate, so HEMB shows you the one it sees and asks you to compare, before it sends the
token. Read the real one on the node:

```bash
openssl x509 -noout -fingerprint -sha256 -in /etc/pve/local/pve-ssl.pem
```

Or in the web page: the node > System > Certificates > `pve-ssl.pem` > the Fingerprint. (If you installed your own
certificate, it's the `pveproxy-ssl.pem` line, with
`openssl x509 -noout -fingerprint -sha256 -in /etc/pve/local/pveproxy-ssl.pem`.)

### 8c. In the wizard

On the **Where** page:

1. **Address of any node**: like `192.168.1.50` (HEMB adds `https://` and port 8006). Press **Check its
   certificate**.
2. Compare the fingerprint shown with the one from 8b, character by character in the first and last few groups.
   If they match, press **It matches**. If not, stop: you may have typed another machine's address.
3. **API token ID**: `hemb@pve!hemb`. **Token secret**: the value from 8a. Press **Connect**.
4. HEMB shows each node and what it read. Answer what Proxmox can't tell it: the node's network speed, whether it
   has a battery or UPS, how it comes back after a power cut, and the addresses HEMB may give new containers (pick
   a free range outside your router's DHCP range, like `192.168.1.55-192.168.1.63`).

Then go on through the wizard. Just before Review, the **Guests** page shows the containers HEMB plans, with the
reasons; change anything there. **Install** makes them and installs the apps inside.

The same from the terminal, inside HEMB's container, once the wizard is saved:

```bash
hemb proxmox connect 192.168.1.50 --token 'hemb@pve!hemb'    # shows the certificate, then asks for the secret
hemb proxmox facts                                         # what HEMB read from each node
hemb proxmox node pve2 link_mbps=100 battery=no            # answer what the API can't tell
hemb proxmox plan                                          # the guests it proposes, and why
hemb proxmox apply --dry-run                               # what would be made
```

More about how HEMB plans and makes guests: [proxmox.md](proxmox.md).

## 9. Updating HEMB later

Your settings in `/etc/hemb/` are kept by every update.

**Installed from a release (5a):** run the same line again.

```bash
curl -fsSL https://github.com/Bubbagum88/HEMB-Server/releases/latest/download/install.sh | bash
hemb version
```

It installs the new build and restarts the service.

**Built from source (5b):** one command fetches the newest code, builds it, checks the new build runs, puts it
in place and restarts the page. Your settings and apps aren't touched, and nothing is built when the code didn't
change. The dashboard's **Update HEMB** button does the same.

```bash
sudo hemb update                  # source in /opt/hemb (or the folder the last update used, or $HEMB_SRC)
sudo hemb update --src /home/me/hemb-server   # source somewhere else; remembered for next time
sudo hemb update --rollback       # go back to the build before the last update
```

On a small or old machine (512 MB of memory, a Core 2) the build takes a few minutes; under about 1.5 GB HEMB
builds one package at a time so it isn't stopped for lack of memory.

**Built on another computer:** copy the build over and put it in place the same way:

```bash
scp hemb root@192.168.1.52:/tmp/hemb          # from your PC, after building it there
sudo hemb update --file /tmp/hemb             # on the server: checks it runs here, keeps the old one, restarts
```

By hand, the same steps are:

```bash
cd /opt/hemb
git pull
go build -trimpath -ldflags "-s -w -X main.version=$(git describe --tags --always)" -o /tmp/hemb ./cmd/hemb
install -m 755 /tmp/hemb /usr/local/bin/hemb && rm /tmp/hemb
systemctl restart hemb
hemb version
```

If `go build` says the code needs a newer Go,
run the Go block from 5b again.

**On Proxmox**, you can do it from the node without entering the container (CT 200 here):

```bash
pct exec 200 -- hemb update
```

The helpers HEMB put in other guests (`hemb agent`) are separate copies; they keep working after HEMB updates.

### Moving to a new system drive or a new machine

After every change HEMB keeps a copy of its setup, with the passwords it made, in `.hemb-setup` inside the folder
with your apps' data (`/srv/hemb` unless you chose another). To rebuild:

1. Install HEMB again (step 5) and connect the drive with the apps' data, or restore that folder from your backup.
2. Open the setup wizard and pick **A rebuild**. If HEMB doesn't find the folder itself, write where it is.
3. Press **Use this setup**, check the Review page, then **Install**.

## 10. When something goes wrong

**The page doesn't open.**

```bash
systemctl status hemb --no-pager           # is it running?
journalctl -u hemb -n 50 --no-pager        # its last messages
ss -ltnp | grep 8780                       # is something listening on 8780?
```

The page only answers browsers on the home network (private addresses), so it won't open over the internet or a
phone's mobile data. To reach it from away, put this machine and the phone on a mesh VPN like Tailscale: while
this machine has a VPN address (100.64.0.0/10) itself, the page and the agents answer other machines on that VPN too. A firewall on the machine (`ufw allow 8780/tcp`) or between networks (a guest Wi-Fi) can
block it.

**The page asks for a key, or the link stopped working.** Run `hemb link` again (as root). If you deleted
`/etc/hemb/web-key`, a new key was made: old links no longer work.

**`go: go.mod requires go >= 1.26`** or **`go: command not found`.** The Go from Debian/Ubuntu is too old or Go
isn't on the path. Do the Go block in 5b, then check with `which go` (it should say `/usr/local/go/bin/go`).

**`git clone` says "Repository not found" or asks for a username.** Check the address for typos: it is
`https://github.com/Bubbagum88/HEMB-Server.git`. Cloning needs no GitHub account.

**Docker won't start inside the Proxmox container.** It needs nesting and keyctl. On the node:

```bash
pct set 200 --features nesting=1,keyctl=1
pct reboot 200
```

**The container's disk is full.** Grow it from the node (disks can grow, never shrink):

```bash
pct resize 200 rootfs +16G
```

**"Not connected: the certificate didn't match".** HEMB reached a host showing another certificate than the one
you confirmed. Check the address, and compare with 8b again. If you replaced Proxmox's certificate, connect again
and confirm the new one.

**"This token may only read".** Give it the role (on a node): `pveum acl modify / --users hemb@pve --roles
PVEAdmin`, then **Read it again** on the Where page.

**`hemb proxmox connect` says "no config ... run hemb setup".** Finish and save the wizard first; HEMB connects to
Proxmox after setup exists.

**The wizard says to run `sudo hemb apply` instead of installing.** The page isn't running as root: use the
service from section 6, not `hemb serve` started by hand as another user.

**A VM on an old CPU won't boot or crashes.** On CPUs without SSE4.2 (Core 2 era), set the VM's CPU type to
`kvm64`: `qm set <vmid> --cpu kvm64`.

**Everything else.** `hemb check` tests the machine (Docker, Compose, free space, safety) and every app and
connection, and names what's broken and where to fix it.
