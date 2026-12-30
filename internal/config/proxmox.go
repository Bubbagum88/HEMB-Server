package config

import (
	"fmt"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Proxmox is how HEMB reaches a Proxmox VE host or cluster, and what the person told it about each node that the
// API can't tell (docs/proxmox.md). The token's secret is kept beside the config (ProxmoxSecret), never here.
type Proxmox struct {
	URL         string `json:"url"`         // https://192.168.1.50:8006
	TokenID     string `json:"token_id"`    // hemb@pve!hemb
	Fingerprint string `json:"fingerprint"` // the node's certificate, confirmed by the person at connect
	// Nodes are the person's answers per node, by node name.
	Nodes map[string]ProxmoxNode `json:"nodes,omitempty"`
	// InGuests: apps HEMB installs go into the planned guests on the cluster (made by hemb proxmox apply, or by the
	// web page's Install), not onto the machine HEMB runs on. The wizard sets it when the person chooses the cluster.
	InGuests bool `json:"in_guests,omitempty"`
	// Grouping is how the planner puts apps into guests: purpose (the default: one guest each for home, voice,
	// media and files), one (a single guest for everything) or each (one guest per app).
	Grouping string `json:"grouping,omitempty"`
	// Packing is how much memory the planner leaves spare: comfortable (the default: room in RAM for the apps'
	// peaks and a margin for the host) or tight (the apps' everyday use in RAM, peaks in swap, a small host margin:
	// for old machines where every megabyte counts; busy apps may slow down while they swap).
	Packing string `json:"packing,omitempty"`
	// Guests are the person's changes to the proposed guests, by guest name. Only what they chose is kept;
	// everything else is worked out again on every plan, from the node the guest is on.
	Guests map[string]ProxmoxGuest `json:"guests,omitempty"`
	// Shares are NAS folders (a router's USB stick, a NAS) for the apps in HEMB's guests. Unprivileged containers
	// can't mount SMB or NFS themselves, so Proxmox mounts each one as storage on every node and HEMB passes that
	// folder into the guests (docs/proxmox.md, "Shares").
	Shares []ProxmoxShare `json:"shares,omitempty"`
	// Drives are drives plugged into a node (a USB stick, a memory card, an old disk) for the apps in the guests on
	// that node. HEMB's agent on the node mounts them; it never formats one (docs/proxmox.md, "Drives on a node").
	Drives []ProxmoxDrive `json:"drives,omitempty"`
	// USB are sticks plugged into a node (Zigbee, Z-Wave) for one guest there.
	USB []ProxmoxUSB `json:"usb,omitempty"`
	// Backup is the nightly backup of whole guests, made by Proxmox; nil when HEMB doesn't look after one.
	Backup *ProxmoxBackup `json:"backup,omitempty"`
}

// ProxmoxDrive is one drive on a node, by its filesystem ID so it is found again whatever device name it gets.
type ProxmoxDrive struct {
	Node   string `json:"node"`
	UUID   string `json:"uuid"`
	Label  string `json:"label,omitempty"`  // what it is called, to show people
	FSType string `json:"fstype,omitempty"` // as found: exfat, ext4...
	// Mounted is where it was already mounted on the node (by hand or by Proxmox) when it was chosen: HEMB uses it
	// there and writes no mount of its own. Empty: HEMB mounts it at /mnt/hemb/<Name()>.
	Mounted string `json:"mounted,omitempty"`
	At      string `json:"at"` // where the apps see it in each guest: /mnt/media
	// ReadOnly: the apps can't change or delete what's on it.
	ReadOnly bool `json:"read_only,omitempty"`
	// Guests get it (only guests on the same node can); empty means every guest HEMB made on that node.
	Guests []string `json:"guests,omitempty"`
	// Media: it is the apps' media library, so those guests' media_dir is At.
	Media bool `json:"media,omitempty"`
	// Share is the name it is shared under on the network by Samba on its node (\\<node>\<share>), "" for not
	// shared. ShareUser is the one login that may use it; its password is kept beside the config. A share that
	// was already there (made by hand) is kept as it is.
	Share     string `json:"share,omitempty"`
	ShareUser string `json:"share_user,omitempty"`
}

// ViaShare is how guests on the other nodes get a drive shared from its node: Proxmox mounts the drive's network
// share on those nodes (addr is its node's address), like any share for guests.
func (d ProxmoxDrive) ViaShare(addr string, others, guests []string) ProxmoxShare {
	id := "hemb-" + strings.ToLower(d.Node+"-"+d.Share)
	if len(id) > 31 {
		id = id[:31]
	}
	return ProxmoxShare{Share: Share{Source: "//" + addr + "/" + d.Share, At: d.At, ReadOnly: d.ReadOnly},
		Storage: strings.TrimRight(id, "-_."), Guests: guests, Media: d.Media, Nodes: others}
}

// ShareSecret is where the share's password is kept beside the config (secrets/<ShareSecret>.password).
func (d ProxmoxDrive) ShareSecret() string {
	return "proxmox-smb-" + strings.ToLower(d.Node) + "-" + strings.ToLower(d.Share)
}

var smbShareName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,30}$`)
var smbUser = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

var driveName = regexp.MustCompile(`[^a-z0-9_.-]+`)

// Name is the drive's folder name on the node: its label, or its filesystem ID.
func (d ProxmoxDrive) Name() string {
	n := strings.Trim(driveName.ReplaceAllString(strings.ToLower(d.Label), "-"), "-._")
	if n == "" {
		n = strings.ToLower(d.UUID)
	}
	if len(n) > 40 {
		n = n[:40]
	}
	return n
}

// NodePath is where the drive is mounted on its node.
func (d ProxmoxDrive) NodePath() string {
	if d.Mounted != "" {
		return d.Mounted
	}
	return "/mnt/hemb/" + d.Name()
}

// ForGuest says whether the guest gets this drive.
func (d ProxmoxDrive) ForGuest(name string) bool {
	return len(d.Guests) == 0 || slices.Contains(d.Guests, name)
}

// ProxmoxShare is one share for guests: where it is (Source, like //192.168.1.231/usb), where the apps see it in
// each guest (At), and which guests get it.
type ProxmoxShare struct {
	Share
	// Storage is its Proxmox storage ID; every node mounts it at /mnt/pve/<storage>. Empty: made from At
	// (/mnt/media -> hemb-media).
	Storage string `json:"storage,omitempty"`
	// SMBVersion is the SMB protocol version for Proxmox (2.0, 2.1, 3, 3.0, 3.11); empty lets it pick. Old routers'
	// USB sharing may only speak 2.0, or even 1.0 (which Proxmox doesn't offer: turn on SMB 2 in the router).
	SMBVersion string `json:"smb_version,omitempty"`
	// Guests get it; empty means every guest HEMB made.
	Guests []string `json:"guests,omitempty"`
	// Media: it is the apps' media library, so those guests' media_dir is At.
	Media bool `json:"media,omitempty"`
	// Nodes mount it; empty means every node.
	Nodes []string `json:"nodes,omitempty"`
}

var storageID = regexp.MustCompile(`^[a-z][a-z0-9_.-]{1,30}$`)

// StorageID is Storage, or the ID made from At.
func (s ProxmoxShare) StorageID() string {
	if s.Storage != "" {
		return s.Storage
	}
	id := "hemb" + strings.ReplaceAll(path.Clean(s.At), "/", "-")
	id = strings.ReplaceAll(id, "-mnt-", "-")
	if len(id) > 31 {
		id = id[:31]
	}
	return strings.ToLower(id)
}

// SecretName is where its SMB login is kept beside the config.
func (s ProxmoxShare) SecretName() string { return ShareSecretName("proxmox", s.Share) }

// ForGuest says whether the guest gets this share.
func (s ProxmoxShare) ForGuest(name string) bool {
	return len(s.Guests) == 0 || slices.Contains(s.Guests, name)
}

func (p *Proxmox) validateShares() []string {
	if p == nil {
		return nil
	}
	var plain []Share
	var errs []string
	ids := map[string]bool{}
	for _, s := range p.Shares {
		plain = append(plain, s.Share)
		id := s.StorageID()
		switch {
		case !storageID.MatchString(id):
			errs = append(errs, "proxmox share "+s.Source+": storage must be a Proxmox storage ID like hemb-media (lower case, 2 to 31 letters, digits, - _ .)")
		case ids[id]:
			errs = append(errs, "proxmox share "+s.Source+": storage "+id+" is used by two shares")
		}
		ids[id] = true
		if s.SMBVersion != "" && !slices.Contains([]string{"2.0", "2.1", "3", "3.0", "3.11", "default"}, s.SMBVersion) {
			errs = append(errs, "proxmox share "+s.Source+": smb_version is 2.0, 2.1, 3, 3.0 or 3.11")
		}
	}
	errs = append(errs, validateShares("proxmox: ", plain)...)
	at := map[string]bool{}
	for _, s := range p.Shares {
		at[path.Clean(s.At)] = true
	}
	for _, d := range p.Drives {
		bad := func(f string) { errs = append(errs, "proxmox drive "+d.Label+" ("+d.UUID+") on "+d.Node+": "+f) }
		switch {
		case d.Node == "" || d.UUID == "":
			bad("node and uuid are needed")
		case !strings.HasPrefix(d.At, "/mnt/") && !strings.HasPrefix(d.At, "/srv/"):
			bad("at must be a folder under /mnt or /srv, like /mnt/media")
		case at[path.Clean(d.At)]:
			bad(d.At + " is used twice")
		case d.Mounted != "" && !strings.HasPrefix(d.Mounted, "/mnt/") && !strings.HasPrefix(d.Mounted, "/media/"):
			bad("mounted must be under /mnt or /media")
		case d.Share != "" && (!smbShareName.MatchString(d.Share) || strings.EqualFold(d.Share, "global") || strings.EqualFold(d.Share, "homes")):
			bad("share is a name of letters, digits, - and _, like media")
		case d.Share != "" && !smbUser.MatchString(d.ShareUser):
			bad("share_user is a login name of lowercase letters, digits, - and _")
		}
		at[path.Clean(d.At)] = true
	}
	return errs
}

// ProxmoxGuest is what the person changed about one guest in the plan. Zero values mean "let the planner decide".
type ProxmoxGuest struct {
	Node    string   `json:"node,omitempty"`
	Kind    string   `json:"kind,omitempty"` // lxc or vm
	Cores   int      `json:"cores,omitempty"`
	RAMMB   int      `json:"ram_mb,omitempty"`
	DiskGB  int      `json:"disk_gb,omitempty"`
	Storage string   `json:"storage,omitempty"` // a storage ID on its node
	Bridge  string   `json:"bridge,omitempty"`
	Address string   `json:"address,omitempty"` // 192.168.1.56/24, or dhcp
	Apps    []string `json:"apps,omitempty"`    // apps moved into this guest from wherever the planner put them
	Skip    bool     `json:"skip,omitempty"`    // don't make this guest (its apps stay where they are)
}

// ProxmoxGroupings are the values of grouping.
var ProxmoxGroupings = []string{"purpose", "one", "each"}

// ProxmoxPackings are the values of packing.
var ProxmoxPackings = []string{"comfortable", "tight"}

// SetProxmoxGuest sets one change to a guest from key=value; an empty value removes it. apps takes a comma-separated
// list; +id adds one app and -id takes it out again.
func (p *Proxmox) SetProxmoxGuest(guest, key, value string) error {
	if p.Guests == nil {
		p.Guests = map[string]ProxmoxGuest{}
	}
	g := p.Guests[guest]
	num := func(what string) (int, error) {
		if value == "" {
			return 0, nil
		}
		v, err := strconv.Atoi(value)
		if err != nil || v <= 0 {
			return 0, fmt.Errorf("%s is a whole number above 0, not %q", what, value)
		}
		return v, nil
	}
	var err error
	switch key {
	case "node":
		g.Node = value
	case "kind":
		if value != "" && value != "lxc" && value != "vm" {
			return fmt.Errorf("kind is lxc or vm, not %q", value)
		}
		g.Kind = value
	case "cores":
		g.Cores, err = num("cores")
	case "ram_mb":
		g.RAMMB, err = num("ram_mb")
	case "disk_gb":
		g.DiskGB, err = num("disk_gb")
	case "storage":
		g.Storage = value
	case "bridge":
		g.Bridge = value
	case "address":
		if value != "" && value != "dhcp" {
			if _, perr := netip.ParsePrefix(value); perr != nil {
				return fmt.Errorf("address is like 192.168.1.56/24, or dhcp, not %q", value)
			}
		}
		g.Address = value
	case "apps":
		switch {
		case strings.HasPrefix(value, "+"):
			if id := value[1:]; !contains(g.Apps, id) {
				g.Apps = append(g.Apps, id)
			}
		case strings.HasPrefix(value, "-"):
			var keep []string
			for _, a := range g.Apps {
				if a != value[1:] {
					keep = append(keep, a)
				}
			}
			g.Apps = keep
		default:
			g.Apps = nil
			for _, a := range strings.Split(value, ",") {
				if a = strings.TrimSpace(a); a != "" {
					g.Apps = append(g.Apps, a)
				}
			}
		}
	case "skip":
		switch strings.ToLower(value) {
		case "", "no", "false":
			g.Skip = false
		case "yes", "true":
			g.Skip = true
		default:
			return fmt.Errorf("skip is yes or no, not %q", value)
		}
	default:
		return fmt.Errorf("unknown key %q (node, kind, cores, ram_mb, disk_gb, storage, bridge, address, apps, skip)", key)
	}
	if err != nil {
		return err
	}
	if g.Node == "" && g.Kind == "" && g.Cores == 0 && g.RAMMB == 0 && g.DiskGB == 0 && g.Storage == "" &&
		g.Bridge == "" && g.Address == "" && len(g.Apps) == 0 && !g.Skip {
		delete(p.Guests, guest)
	} else {
		p.Guests[guest] = g
	}
	return nil
}

// ProxmoxNode is what the Proxmox API can't tell about a node.
type ProxmoxNode struct {
	// LinkMbps is the node's network speed (100, 1000, 2500...); 0 = not asked yet.
	LinkMbps int `json:"link_mbps,omitempty"`
	// Battery: nil = not asked yet; false = it stops on every power cut (an old laptop without a battery, a
	// desktop without a UPS).
	Battery *bool `json:"battery,omitempty"`
	// PowerOn is how to turn it back on after a power cut (same meaning as machines.<host>.power_on).
	PowerOn string `json:"power_on,omitempty"`
	// Role is the person's own preference: main (important guests go here), spare, or test (nothing important).
	Role string `json:"role,omitempty"`
	// AddressPool is the addresses guests on this node may take, outside the router's DHCP range, like
	// 192.168.1.52-192.168.1.63; empty = guests get their address from DHCP.
	AddressPool string `json:"address_pool,omitempty"`
}

// ProxmoxRoles a node can have.
var ProxmoxRoles = []string{"main", "spare", "test"}

// ProxmoxSecret is the API token's secret (secrets/proxmox.token).
func (c Config) ProxmoxSecret() string {
	v, _ := c.Secret("proxmox", "token")
	return v
}

// SetProxmoxSecret keeps it beside the config, mode 0600.
func (c Config) SetProxmoxSecret(v string) error { return c.SetSecret("proxmox", "token", v) }

// SetProxmoxNode sets one answer about a node from key=value; an empty value removes it.
func (p *Proxmox) SetProxmoxNode(node, key, value string) error {
	if p.Nodes == nil {
		p.Nodes = map[string]ProxmoxNode{}
	}
	n := p.Nodes[node]
	switch key {
	case "link_mbps":
		if value == "" {
			n.LinkMbps = 0
			break
		}
		v, err := strconv.Atoi(strings.TrimSuffix(strings.ToLower(value), "mbps"))
		if err != nil || v <= 0 {
			return fmt.Errorf("link_mbps is the network speed in Mb/s, like 100 or 1000, not %q", value)
		}
		n.LinkMbps = v
	case "battery":
		switch strings.ToLower(value) {
		case "":
			n.Battery = nil
		case "yes", "true", "y", "1", "ups":
			t := true
			n.Battery = &t
		case "no", "false", "n", "0":
			f := false
			n.Battery = &f
		default:
			return fmt.Errorf("battery is yes or no, not %q", value)
		}
	case "power_on":
		n.PowerOn = value
	case "role":
		if value != "" && !contains(ProxmoxRoles, value) {
			return fmt.Errorf("role is one of %s, not %q", strings.Join(ProxmoxRoles, ", "), value)
		}
		n.Role = value
	case "address_pool":
		n.AddressPool = value
	default:
		return fmt.Errorf("unknown key %q (link_mbps, battery, power_on, role, address_pool)", key)
	}
	if n == (ProxmoxNode{}) {
		delete(p.Nodes, node)
	} else {
		p.Nodes[node] = n
	}
	return nil
}

// NodeNames in order.
func (p Proxmox) NodeNames() []string {
	var s []string
	for k := range p.Nodes {
		s = append(s, k)
	}
	sort.Strings(s)
	return s
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
