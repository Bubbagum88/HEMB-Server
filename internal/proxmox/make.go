package proxmox

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

// Maker makes planned guests: the LXC container on its node, HEMB's agent inside it over a one-time SSH key, the
// pairing, and the guest's apps moved to it. The command line and the web page both use it.
type Maker struct {
	Client  *Client
	Run     Runner         // the ssh client (SSH; tests pass a fake)
	Binary  string         // this HEMB's executable, copied into the guest as its agent
	Pair    agent.PairFunc // agent.Pair (tests pass a fake)
	Version string         // this HEMB's version
	Log     func(guest, msg string)
	SSHWait time.Duration // how long to wait for the guest's SSH server (tests make it short)
	SSHPort string
	// AgentFor is the agent on a node (agent.For; tests pass a fake).
	AgentFor func(cfg config.Config, host string) (NodeAgent, error)
}

func (mk Maker) log(guest, msg string) {
	if mk.Log != nil {
		mk.Log(guest, msg)
	}
}

// PairedGuest is the machine HEMB made for that guest and paired with ("" when none).
func PairedGuest(cfg config.Config, guest string) string {
	for k, m := range cfg.Machines {
		if m.ProxmoxGuest == guest && m.Paired() {
			return k
		}
	}
	return ""
}

// AppsFor are the apps to place, with their figures worked out for their answers (vars by app ID).
func AppsFor(cat *catalog.Catalog, ids []string, vars map[string]map[string]string) ([]App, error) {
	var apps []App
	for _, id := range ids {
		c, ok := cat.Get(id)
		if !ok {
			return nil, fmt.Errorf("%s isn't in the catalog", id)
		}
		apps = append(apps, App{ID: c.ID, Name: c.Name, Category: c.Category, Req: c.Requires.For(c.Defaults(vars[id])), Guest: c.Guest})
	}
	return apps, nil
}

// ConfigApps are the apps in the config that the planner places: every component marked install, on this machine
// or in a guest HEMB made. Apps on other machines (a NAS, a paired laptop) stay where they are.
func ConfigApps(cfg config.Config, cat *catalog.Catalog) ([]App, error) {
	var ids []string
	vars := map[string]map[string]string{}
	for _, inst := range cfg.Components {
		if !inst.Install || !inst.Local() && cfg.Machines[inst.Host].ProxmoxGuest == "" {
			continue
		}
		ids = append(ids, inst.ID)
		vars[inst.ID] = inst.Vars
	}
	return AppsFor(cat, ids, vars)
}

// PlanConfig plans the config's apps with its Proxmox answers and choices.
func PlanConfig(cfg config.Config, f Facts, cat *catalog.Catalog) (Plan, error) {
	apps, err := ConfigApps(cfg, cat)
	if err != nil {
		return Plan{}, err
	}
	p := cfg.Proxmox
	if p == nil {
		p = &config.Proxmox{}
	}
	return MakePlan(Input{Facts: f, Answers: p.Nodes, Grouping: p.Grouping, Overrides: p.Guests, Apps: apps}), nil
}

// Make makes one planned guest, or brings one HEMB made before in line. cfg gets the paired machine and the apps'
// new host; the caller saves it. state is HEMB's state folder (the one-time key file and known_hosts go there).
func (mk Maker) Make(ctx context.Context, cfg *config.Config, g GuestPlan, state string) error {

	if g.Exists != nil {
		// made before: bring the safe settings in line, and pair if that didn't happen
		if g.Exists.Node != g.Node {
			return fmt.Errorf("it already exists on %s, not %s: move it in Proxmox (Migrate), or plan it on %s", g.Exists.Node, g.Node, g.Exists.Node)
		}
		lc, err := mk.Client.LXCConfig(ctx, g.Node, g.Exists.ID)
		if err != nil {
			return err
		}
		if d := lc.Differences(g); len(d) > 0 {
			mk.log(g.Name, fmt.Sprintf("CT %d has %s; changing it", g.Exists.ID, strings.Join(d, ", ")))
			if err := mk.Client.UpdateLXC(ctx, g.Node, g.Exists.ID, g); err != nil {
				return err
			}
		}
		if PairedGuest(*cfg, g.Name) == "" {
			return fmt.Errorf("CT %d exists but its agent isn't paired. In its Console in Proxmox run: sudo hemb agent code, then here: hemb machine pair <its address> <code>", g.Exists.ID)
		}
		return nil
	}

	key, err := NewOneTimeKey("hemb-setup-" + g.Name)
	if err != nil {
		return err
	}
	keyFile := filepath.Join(state, "proxmox-setup-"+g.Name+".key")
	if err := os.WriteFile(keyFile, key.Private, 0o600); err != nil {
		return err
	}
	defer os.Remove(keyFile)

	mk.log(g.Name, fmt.Sprintf("getting the LXC template on %s", g.Node))
	tmpl, err := mk.Client.EnsureTemplate(ctx, g.Node, g.Templates)
	if err != nil {
		return err
	}
	id, err := mk.Client.NextID(ctx)
	if err != nil {
		return err
	}
	mk.log(g.Name, fmt.Sprintf("creating CT %d on %s", id, g.Node))
	spec := LXCSpec{ID: id, Template: tmpl, Plan: g, SSHKey: key.Public}
	if err := mk.Client.CreateLXC(ctx, spec); err != nil {
		// Proxmox lets only root@pam set some feature flags (keyctl): an API token gets nesting alone
		if !strings.Contains(strings.ToLower(err.Error()), "feature") || !slices.Contains(g.Features, "keyctl=1") {
			return err
		}
		spec.Plan.Features = slices.DeleteFunc(slices.Clone(g.Features), func(s string) bool { return s == "keyctl=1" })
		if err := mk.Client.CreateLXC(ctx, spec); err != nil {
			return err
		}
		mk.log(g.Name, fmt.Sprintf("Proxmox allows only root to turn on keyctl, so CT %d has nesting only. Docker usually runs fine; if it fails with keyring errors, run on %s: pct set %d --features nesting=1,keyctl=1", id, g.Node, id))
	}
	addr, err := mk.Client.LXCAddress(ctx, g.Node, id)
	if err != nil {
		return err
	}
	host := addr.String()
	b := Bootstrap{Addr: host, KeyFile: keyFile, KnownHosts: filepath.Join(state, "proxmox_known_hosts"),
		Binary: mk.Binary, Run: mk.Run, Wait: mk.SSHWait, Port: mk.SSHPort,
		Log: func(s string) { mk.log(g.Name, s) }}
	code, err := b.Do(ctx)
	if err != nil {
		return err
	}
	if cfg.Machines == nil {
		cfg.Machines = map[string]config.Machine{}
	}
	m := cfg.Machines[host]
	m.Name, m.Platform, m.ProxmoxGuest = g.Name, "linux", g.Name
	cfg.Machines[host] = m
	m, facts, err := agent.PairInto(ctx, cfg, host, host, config.DefaultAgentPort, code, mk.Pair)
	if err != nil {
		return fmt.Errorf("pairing with its agent: %w", err)
	}
	if facts.Version != mk.Version && facts.Version != "dev" && mk.Version != "dev" && mk.Version != "" {
		mk.log(g.Name, "its agent runs HEMB "+facts.Version+" and this one "+mk.Version+"; installs need the same version on both")
	}
	if err := b.RemoveKey(ctx, key.Public); err != nil {
		mk.log(g.Name, fmt.Sprintf("couldn't take the one-time key out (%v): remove the hemb-setup line from /root/.ssh/authorized_keys in it", err))
	}
	var moved []string
	for i, inst := range cfg.Components {
		if inst.Install && inst.Local() && slices.Contains(g.Apps, inst.ID) {
			cfg.Components[i].Host = host
			moved = append(moved, inst.ID)
		}
	}
	mk.log(g.Name, fmt.Sprintf("ready at %s (CT %d on %s), paired: %s", host, id, g.Node, m.Facts()))
	if len(moved) > 0 {
		mk.log(g.Name, fmt.Sprintf("%s now install there; a copy already running on this machine keeps running until you stop it", strings.Join(moved, ", ")))
	}
	return nil
}

// ClusterMode: apps are installed in guests on the cluster instead of onto this machine (the wizard's "Where").
func ClusterMode(cfg config.Config) bool {
	return cfg.Proxmox != nil && cfg.Proxmox.InGuests && cfg.Proxmox.URL != ""
}

// Waiting splits off the apps that would install on this machine although they belong in a guest that isn't made
// yet: in cluster mode nothing lands here by mistake. run is cfg without them; waiting lists them.
func Waiting(cfg config.Config) (run config.Config, waiting []string) {
	run = cfg
	if !ClusterMode(cfg) {
		return run, nil
	}
	run.Components = nil
	for _, inst := range cfg.Components {
		if inst.InstallsHere() {
			waiting = append(waiting, inst.ID)
			continue
		}
		run.Components = append(run.Components, inst)
	}
	return run, waiting
}
