package proxmox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

// Drives on a node (docs/proxmox.md, "Drives on a node"): a USB stick or an old disk plugged into a node becomes the
// apps' library in the guests on that node. Proxmox's API can't mount a drive that already has files (its disk
// tools format), so HEMB's agent runs on the node too: it lists the drives, mounts the chosen one (never
// formatting it), and passes folders into containers, which Proxmox lets only root do.

// NodeAgent is what HEMB asks of its agent on a node.
type NodeAgent interface {
	Drives(ctx context.Context) ([]agent.Drive, error)
	MountDrive(ctx context.Context, req agent.MountRequest) (string, error)
	LXCMount(ctx context.Context, req agent.LXCMountRequest) (string, error)
	SMB(ctx context.Context) (agent.SMBState, error)
	ShareFolder(ctx context.Context, req agent.SMBShareRequest) (string, error)
	USB(ctx context.Context) ([]agent.USBDevice, error)
	GPUs(ctx context.Context) ([]agent.GPU, error)
	LXCDevice(ctx context.Context, req agent.LXCDeviceRequest) (string, error)
	SetBackupJob(ctx context.Context, req agent.BackupJob) (string, error)
}

// NodeHost is the paired machine that is HEMB's agent on that node ("" when there is none).
func NodeHost(cfg config.Config, node string) string {
	var hosts []string
	for h, m := range cfg.Machines {
		if m.ProxmoxNode == node && m.Paired() {
			hosts = append(hosts, h)
		}
	}
	sort.Strings(hosts)
	if len(hosts) == 0 {
		return ""
	}
	return hosts[0]
}

func (mk Maker) nodeAgent(cfg config.Config, node string) (NodeAgent, error) {
	h := NodeHost(cfg, node)
	if h == "" {
		return nil, fmt.Errorf("HEMB's agent isn't on %s yet (the setup wizard's Storage and Guests steps put it there)", node)
	}
	if mk.AgentFor != nil {
		return mk.AgentFor(cfg, h)
	}
	return agent.For(cfg, h)
}

// NodeKeyFiles are the one-time key for putting the agent on the nodes (one for the whole cluster: root's
// authorized_keys on a Proxmox node is shared by every node).
func NodeKeyFiles(state string) (private, public string) {
	return filepath.Join(state, "proxmox-node-key"), filepath.Join(state, "proxmox-node-key.pub")
}

// NodeKey makes the one-time key (or returns the one made before and not used yet) and the command the person runs
// in a node's Shell to let HEMB in once.
func NodeKey(state string) (public, command string, err error) {
	priv, pub := NodeKeyFiles(state)
	if b, err := os.ReadFile(pub); err == nil {
		public = string(b)
	} else {
		k, err := NewOneTimeKey("hemb-node-setup")
		if err != nil {
			return "", "", err
		}
		if err := os.MkdirAll(state, 0o700); err != nil {
			return "", "", err
		}
		if err := os.WriteFile(priv, k.Private, 0o600); err != nil {
			return "", "", err
		}
		if err := os.WriteFile(pub, []byte(k.Public), 0o600); err != nil {
			return "", "", err
		}
		public = k.Public
	}
	return public, "echo '" + public + "' >> /root/.ssh/authorized_keys", nil
}

// PairNode puts HEMB's agent on a node with the one-time key the person let in and pairs with it. Unless keepKey
// (more nodes to set up with it), it takes the key out again, from every node: they share the file.
func (mk Maker) PairNode(ctx context.Context, cfg *config.Config, n Node, state string, keepKey bool) (string, error) {
	if n.IP == "" {
		return "", fmt.Errorf("Proxmox doesn't say %s's address", n.Name)
	}
	priv, pub := NodeKeyFiles(state)
	public, err := os.ReadFile(pub)
	if err != nil {
		return "", errors.New("no one-time key yet: show the command first, and run it in the node's Shell")
	}
	b := Bootstrap{Addr: n.IP, KeyFile: priv, KnownHosts: filepath.Join(state, "proxmox_known_hosts"), Binary: mk.Binary,
		Run: mk.Run, Wait: mk.SSHWait, Port: mk.SSHPort, Node: true, Log: func(s string) { mk.log(n.Name, s) }}
	if b.Wait == 0 {
		b.Wait = 20 * PollEvery // the node is up: if the key isn't let in, say so soon
	}
	code, err := b.Do(ctx)
	if err != nil {
		return "", err
	}
	if cfg.Machines == nil {
		cfg.Machines = map[string]config.Machine{}
	}
	m := cfg.Machines[n.IP]
	m.Name, m.Platform, m.ProxmoxNode = "Proxmox node "+n.Name, "proxmox", n.Name
	cfg.Machines[n.IP] = m
	if _, _, err := agent.PairInto(ctx, cfg, n.IP, n.IP, config.DefaultAgentPort, code, mk.Pair); err != nil {
		return "", fmt.Errorf("pairing with its agent: %w", err)
	}
	if keepKey {
		mk.log(n.Name, "HEMB's agent runs on "+n.Name+" ("+n.IP+")")
		return n.IP, nil
	}
	if err := b.RemoveKey(ctx, string(public)); err != nil {
		mk.log(n.Name, fmt.Sprintf("couldn't take the one-time key out (%v): remove the hemb-node-setup line from /root/.ssh/authorized_keys", err))
	} else {
		_ = os.Remove(priv)
		_ = os.Remove(pub)
	}
	mk.log(n.Name, "HEMB's agent runs on "+n.Name+" ("+n.IP+"): it looks after the node's drives; no apps run there")
	return n.IP, nil
}

// Drives mounts the chosen drives on their nodes, passes them into the guests HEMB made on those nodes, and shares
// them on the network from their node when asked (Samba, one login, the node's own network only). A guest on
// another node can't get a node's drive (it would see an empty folder): that comes back as a step for the person.
func (mk Maker) Drives(ctx context.Context, cfg *config.Config) (manual []string, err error) {
	if cfg.Proxmox == nil || len(cfg.Proxmox.Drives) == 0 {
		return nil, nil
	}
	puid, pgid := cfg.PUID, cfg.PGID
	if puid == 0 {
		puid = 1000
	}
	if pgid == 0 {
		pgid = 1000
	}
	f, err := Read(ctx, mk.Client)
	if err != nil {
		return nil, err
	}
	var hosts []string
	for h := range cfg.Machines {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	var via []config.ProxmoxShare // drives shared from their node, for guests on the other nodes
	login := map[string][2]string{}
	for _, d := range cfg.Proxmox.Drives {
		var away []string // guests on other nodes that get it
		ag, err := mk.nodeAgent(*cfg, d.Node)
		if err != nil {
			manual = append(manual, d.Node+": "+err.Error())
			continue
		}
		if d.Mounted == "" {
			msg, err := ag.MountDrive(ctx, agent.MountRequest{UUID: d.UUID, At: d.NodePath(), UID: IDMapBase + puid, GID: IDMapBase + pgid, ReadOnly: d.ReadOnly})
			if err != nil {
				return manual, fmt.Errorf("%s on %s: %w", d.Label, d.Node, err)
			}
			mk.log(d.Node, msg)
		}
		for _, h := range hosts {
			m := cfg.Machines[h]
			if m.ProxmoxGuest == "" || !d.ForGuest(m.ProxmoxGuest) {
				continue
			}
			var g *Guest
			for i := range f.Guests {
				if f.Guests[i].Name == m.ProxmoxGuest && f.Guests[i].Kind == "lxc" {
					g = &f.Guests[i]
				}
			}
			switch {
			case g == nil:
				continue
			case g.Node != d.Node && d.Share != "":
				away = append(away, g.Name) // through the network share, below
				continue
			case g.Node != d.Node:
				if len(d.Guests) > 0 { // asked for by name: say why it can't be done
					manual = append(manual, fmt.Sprintf("%s: it is on %s and the drive %s is plugged into %s; move the guest to %s (the Guests step) to give it the drive", g.Name, g.Node, d.Label, d.Node, d.Node))
				}
				continue
			}
			msg, err := ag.LXCMount(ctx, agent.LXCMountRequest{ID: g.ID, Source: d.NodePath(), MP: d.At, ReadOnly: d.ReadOnly})
			if err != nil {
				return manual, fmt.Errorf("%s: %w", g.Name, err)
			}
			mk.log(g.Name, msg)
			if d.Media && m.MediaDir != d.At {
				m.MediaDir = d.At
				cfg.Machines[h] = m
				mk.log(g.Name, "its apps' media library is "+d.At)
			}
		}
		if d.Share != "" {
			pass, _ := cfg.Secret(d.ShareSecret(), "password")
			msg, err := ag.ShareFolder(ctx, agent.SMBShareRequest{Name: d.Share, Path: d.NodePath(), User: d.ShareUser, Password: pass,
				GID: IDMapBase + pgid, ReadOnly: d.ReadOnly, Addr: NodeHost(*cfg, d.Node), Note: d.Label})
			if err != nil {
				return manual, fmt.Errorf("sharing %s on the network from %s: %w", d.Label, d.Node, err)
			}
			mk.log(d.Node, msg)
		}
		if len(away) == 0 {
			continue
		}
		pass, _ := cfg.Secret(d.ShareSecret(), "password")
		if pass == "" {
			manual = append(manual, fmt.Sprintf("%s: on another node than %s, so they get it through its network share \\\\%s\\%s; give HEMB the password of the login %s on the Storage step", strings.Join(away, ", "), d.Label, NodeHost(*cfg, d.Node), d.Share, d.ShareUser))
			continue
		}
		var others []string
		for _, n := range f.Nodes {
			if n.Name != d.Node {
				others = append(others, n.Name)
			}
		}
		v := d.ViaShare(NodeHost(*cfg, d.Node), others, away)
		via = append(via, v)
		login[v.StorageID()] = [2]string{d.ShareUser, pass}
		mk.log(d.Node, fmt.Sprintf("%s gets %s through the network share (Proxmox mounts it on %s)", strings.Join(away, ", "), d.Label, strings.Join(others, ", ")))
	}
	if len(via) > 0 {
		m, err := mk.sharesFor(ctx, cfg, via, func(s config.ProxmoxShare) (string, string) { l := login[s.StorageID()]; return l[0], l[1] })
		manual = append(manual, m...)
		if err != nil {
			return manual, err
		}
	}
	return manual, nil
}
