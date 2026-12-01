package proxmox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

// Shares for guests (docs/proxmox.md, "Shares"). HEMB's guests are unprivileged containers, which can't mount SMB
// or NFS themselves. So Proxmox mounts the share as storage on every node (/mnt/pve/<storage>), and each guest that
// needs it gets that folder as a mount point. Files keep flowing between the NAS and the apps; HEMB only sets it up.

// IDMapBase is where an unprivileged container's user 0 lands on the node: its user 1000 is the node's 101000.
const IDMapBase = 100000

// StorageForm is the request that adds a share as storage on every node. Files on an SMB share belong to the user
// the apps run as inside the guests (puid/pgid, shifted by IDMapBase), so they can read and write the library.
func StorageForm(s config.ProxmoxShare, puid, pgid int, user, pass string) url.Values {
	f := url.Values{"storage": {s.StorageID()}, "content": {"backup"}, "create-subdirs": {"0"}}
	var opts []string
	if s.Type() == "smb" {
		_, share, _ := strings.Cut(strings.TrimPrefix(s.Source, "//"), "/")
		f.Set("type", "cifs")
		f.Set("server", s.Server())
		f.Set("share", share)
		if user != "" {
			f.Set("username", user)
			f.Set("password", pass)
		}
		if s.SMBVersion != "" {
			f.Set("smbversion", s.SMBVersion)
		}
		opts = append(opts, fmt.Sprintf("uid=%d,gid=%d,file_mode=0664,dir_mode=0775", IDMapBase+puid, IDMapBase+pgid))
	} else {
		_, export, _ := strings.Cut(s.Source, ":/")
		f.Set("type", "nfs")
		f.Set("server", s.Server())
		f.Set("export", "/"+export)
	}
	if len(s.Nodes) > 0 {
		f.Set("nodes", strings.Join(s.Nodes, ","))
	}
	if s.ReadOnly {
		opts = append(opts, "ro")
	}
	if s.Options != "" {
		opts = append(opts, s.Options)
	}
	if len(opts) > 0 {
		f.Set("options", strings.Join(opts, ","))
	}
	return f
}

// HostPath is where every node mounts the share.
func HostPath(s config.ProxmoxShare) string { return "/mnt/pve/" + s.StorageID() }

func notFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && (ae.Status == http.StatusNotFound || strings.Contains(ae.Msg, "does not exist"))
}

// EnsureStorage adds the share as storage unless it is there; a storage of that ID pointing elsewhere is an error,
// never changed.
func (c *Client) EnsureStorage(ctx context.Context, s config.ProxmoxShare, puid, pgid int, user, pass string) (bool, error) {
	id := s.StorageID()
	var have struct {
		Type   string `json:"type"`
		Server string `json:"server"`
		Share  string `json:"share"`
		Export string `json:"export"`
	}
	err := c.Get(ctx, "/storage/"+url.PathEscape(id), &have)
	if err != nil && !notFound(err) {
		return false, err
	}
	want := StorageForm(s, puid, pgid, user, pass)
	if err == nil {
		if have.Type != want.Get("type") || !strings.EqualFold(have.Server, want.Get("server")) ||
			have.Share != want.Get("share") || strings.TrimSuffix(have.Export, "/") != strings.TrimSuffix(want.Get("export"), "/") {
			return false, fmt.Errorf("Proxmox already has a storage %s for something else (%s %s%s%s): give this share another storage ID", id, have.Type, have.Server, have.Share, have.Export)
		}
		return false, nil
	}
	if err := c.Post(ctx, "/storage", want, nil); err != nil {
		return false, fmt.Errorf("adding %s as Proxmox storage %s: %w", s.Source, id, err)
	}
	return true, nil
}

// NeedsRoot: Proxmox lets only root@pam pass a node's folder into a container. The Cmd is what to run on the node.
type NeedsRoot struct{ Cmd string }

func (e *NeedsRoot) Error() string {
	return "Proxmox lets only root pass a folder into a container: run on the node (its Shell in the web page): " + e.Cmd
}

var mpKey = regexp.MustCompile(`^mp(\d+)$`)

// EnsureMount gives a container the share's folder at s.At, unless it has it. added says the container must
// restart to see it.
func (c *Client) EnsureMount(ctx context.Context, node string, id int, s config.ProxmoxShare) (added bool, err error) {
	var conf map[string]any
	if err := c.Get(ctx, fmt.Sprintf("/nodes/%s/lxc/%d/config", url.PathEscape(node), id), &conf); err != nil {
		return false, err
	}
	used := map[int]bool{}
	var keys []string
	for k := range conf {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		m := mpKey.FindStringSubmatch(k)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		used[n] = true
		v, _ := conf[k].(string)
		src, opts, _ := strings.Cut(v, ",")
		for _, o := range strings.Split(opts, ",") {
			if o == "mp="+s.At {
				if src == HostPath(s) {
					return false, nil
				}
				return false, fmt.Errorf("CT %d already has %s at %s (%s): pick another folder for the share", id, src, s.At, k)
			}
		}
	}
	free := 0
	for used[free] {
		free++
	}
	val := HostPath(s) + ",mp=" + s.At
	if s.ReadOnly {
		val += ",ro=1"
	}
	key := "mp" + strconv.Itoa(free)
	err = c.do(ctx, http.MethodPut, fmt.Sprintf("/nodes/%s/lxc/%d/config", url.PathEscape(node), id), url.Values{key: {val}}, nil)
	var ae *APIError
	if errors.As(err, &ae) && (ae.Status == http.StatusForbidden || strings.Contains(strings.ToLower(ae.Msg), "root")) {
		return false, &NeedsRoot{Cmd: fmt.Sprintf("pct set %d -%s %s && pct reboot %d", id, key, val, id)}
	}
	return err == nil, err
}

// RebootLXC restarts a container and waits for it (a new mount point shows only after a restart).
func (c *Client) RebootLXC(ctx context.Context, node string, id int) error {
	return c.postTask(ctx, node, fmt.Sprintf("/nodes/%s/lxc/%d/status/reboot", url.PathEscape(node), id), url.Values{})
}

// Shares sets up cfg's Proxmox shares: storage on every node, then the folder in each guest HEMB made that gets
// it. Guests whose apps use it as their library get it as their media_dir (cfg changes; the caller saves it).
// What HEMB can't do itself (Proxmox lets only root pass a folder in) comes back as steps for the person.
func (mk Maker) Shares(ctx context.Context, cfg *config.Config) (manual []string, err error) {
	if cfg.Proxmox == nil || len(cfg.Proxmox.Shares) == 0 {
		return nil, nil
	}
	return mk.sharesFor(ctx, cfg, cfg.Proxmox.Shares, func(s config.ProxmoxShare) (string, string) {
		user, _ := cfg.Secret(s.SecretName(), "username")
		pass, _ := cfg.Secret(s.SecretName(), "password")
		return user, pass
	})
}

// sharesFor sets up these shares (login gives each one's SMB login).
func (mk Maker) sharesFor(ctx context.Context, cfg *config.Config, shares []config.ProxmoxShare, login func(config.ProxmoxShare) (string, string)) (manual []string, err error) {
	puid, pgid := cfg.PUID, cfg.PGID
	if puid == 0 {
		puid = 1000
	}
	if pgid == 0 {
		pgid = 1000
	}
	for _, s := range shares {
		user, pass := login(s)
		made, err := mk.Client.EnsureStorage(ctx, s, puid, pgid, user, pass)
		if err != nil {
			return manual, err
		}
		if made {
			mk.log(s.StorageID(), fmt.Sprintf("added %s as Proxmox storage %s: every node mounts it at %s", s.Source, s.StorageID(), HostPath(s)))
		}
	}
	f, err := Read(ctx, mk.Client)
	if err != nil {
		return manual, err
	}
	var hosts []string
	for h := range cfg.Machines {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	for _, h := range hosts {
		m := cfg.Machines[h]
		if m.ProxmoxGuest == "" {
			continue
		}
		var g *Guest
		for i := range f.Guests {
			if f.Guests[i].Name == m.ProxmoxGuest && f.Guests[i].Kind == "lxc" {
				g = &f.Guests[i]
			}
		}
		if g == nil {
			continue // not made yet, or gone: nothing to pass in
		}
		restart := false
		for _, s := range shares {
			if !s.ForGuest(g.Name) {
				continue
			}
			added, err := mk.Client.EnsureMount(ctx, g.Node, g.ID, s)
			var nr *NeedsRoot
			switch {
			case errors.As(err, &nr):
				// HEMB's agent on the node runs as root: it can do what the token may not
				ag, aerr := mk.nodeAgent(*cfg, g.Node)
				if aerr != nil {
					manual = append(manual, g.Name+": "+nr.Error())
					err = nr
					break
				}
				msg, merr := ag.LXCMount(ctx, agent.LXCMountRequest{ID: g.ID, Source: HostPath(s), MP: s.At, ReadOnly: s.ReadOnly})
				if merr != nil {
					return manual, fmt.Errorf("%s: %w", g.Name, merr)
				}
				mk.log(g.Name, msg) // the agent restarted it if it runs
				err = nil
			case err != nil:
				return manual, fmt.Errorf("%s: %w", g.Name, err)
			case added:
				restart = true
				mk.log(g.Name, fmt.Sprintf("%s is at %s in CT %d", s.Source, s.At, g.ID))
			}
			if err == nil && s.Media && m.MediaDir != s.At {
				m.MediaDir = s.At
				cfg.Machines[h] = m
				mk.log(g.Name, "its apps' media library is "+s.At)
			}
		}
		if restart && g.Status == "running" {
			mk.log(g.Name, fmt.Sprintf("restarting CT %d so it sees the new folder", g.ID))
			if err := mk.Client.RebootLXC(ctx, g.Node, g.ID); err != nil {
				return manual, err
			}
		}
	}
	return manual, nil
}
