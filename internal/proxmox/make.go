package proxmox

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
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
	// NeedsYou hears what only the person can do once a guest is made; nil: it goes to Log.
	NeedsYou func(guest, msg string)
	SSHWait  time.Duration // how long to wait for the guest's SSH server (tests make it short)
	SSHPort  string
	// AgentFor is the agent on a node (agent.For; tests pass a fake).
	AgentFor func(cfg config.Config, host string) (NodeAgent, error)
}

func (mk Maker) log(guest, msg string) {
	if mk.Log != nil {
		mk.Log(guest, msg)
	}
}

func (mk Maker) needsYou(guest, msg string) {
	if mk.NeedsYou != nil {
		mk.NeedsYou(guest, msg)
		return
	}
	mk.log(guest, "needs you: "+msg)
}

// PairedGuest is the machine HEMB made for that guest and finished: paired with its agent, or a whole system of its
// own (Home Assistant OS) that needs none ("" when none).
func PairedGuest(cfg config.Config, guest string) string {
	for k, m := range cfg.Machines {
		if m.ProxmoxGuest == guest && (m.Paired() || m.Appliance()) {
			return k
		}
	}
	return ""
}

// Unfinished: HEMB's record of making the guest is still there, so Make has something left to do (finish it, or take
// out the one-time key or the uploaded disk a cut left behind).
func Unfinished(state, guest string) bool {
	_, ok := ReadRecord(state, guest)
	return ok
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
		m := cfg.Machines[inst.Host]
		own := m.ProxmoxGuest != "" && m.Appliance() // it came with the VM HEMB made: still in the plan
		if !own && (!inst.Install || !inst.Local() && m.ProxmoxGuest == "") {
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
	plan := MakePlan(Input{Facts: f, Answers: p.Nodes, Grouping: p.Grouping, Packing: p.Packing, Overrides: p.Guests, Apps: apps})
	Conflicts(cfg, &plan)
	return plan, nil
}

// Make makes one planned guest, or brings one HEMB made before in line, or finishes one HEMB started and didn't
// finish (a power cut, a crash: the record in the state folder says which container and keeps its one-time key).
// cfg gets the paired machine and the apps' new host, and is saved as soon as the agent is paired. state is
// HEMB's state folder (the record, the one-time key and known_hosts go there).
func (mk Maker) Make(ctx context.Context, cfg *config.Config, g GuestPlan, state string) error {
	if g.Kind == "vm" {
		return mk.makeVM(ctx, cfg, g, state)
	}
	if g.Exists != nil {
		// made before: bring the safe settings in line, and pair if that didn't happen
		if g.Exists.Node != g.Node {
			return fmt.Errorf("it already exists on %s, not %s: move it in Proxmox (Migrate), or plan it on %s", g.Exists.Node, g.Node, g.Exists.Node)
		}
		if PairedGuest(*cfg, g.Name) == "" {
			return mk.resume(ctx, cfg, g, state)
		}
		// a cut right after pairing can leave the record, and the one-time key in the guest: take both out
		if rec, ok := ReadRecord(state, g.Name); ok && rec.hasKey() && mk.Run != nil {
			b := Bootstrap{Addr: PairedGuest(*cfg, g.Name), KeyFile: rec.KeyFile, KnownHosts: filepath.Join(state, "proxmox_known_hosts"),
				Run: mk.Run, Port: mk.SSHPort}
			// "Permission denied": the key no longer signs in, so it is out already (a cut came right after)
			if err := b.RemoveKey(ctx, rec.Public); err != nil && !strings.Contains(err.Error(), "Permission denied") {
				mk.log(g.Name, fmt.Sprintf("couldn't take the one-time setup key out yet (%v); HEMB tries again next time", err))
			} else {
				forget(state, g.Name)
			}
		} else {
			forget(state, g.Name)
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
		return nil
	}

	key, err := NewOneTimeKey("hemb-setup-" + g.Name)
	if err != nil {
		return err
	}
	rec := GuestRecord{Name: g.Name, Node: g.Node, Phase: PhaseCreating, KeyFile: keyPath(state, g.Name), Public: key.Public, Started: time.Now().UTC()}
	if err := atomicfile.Write(rec.KeyFile, key.Private, 0o600); err != nil {
		return err
	}

	mk.log(g.Name, fmt.Sprintf("getting the LXC template on %s", g.Node))
	tmpl, err := mk.Client.EnsureTemplate(ctx, g.Node, g.Templates)
	if err != nil {
		return err
	}
	if rec.ID, err = mk.Client.NextID(ctx); err != nil {
		return err
	}
	// written before the create request: if HEMB stops while Proxmox makes it, the next run knows it's HEMB's
	if err := writeRecord(state, rec); err != nil {
		return err
	}
	mk.log(g.Name, fmt.Sprintf("creating CT %d on %s", rec.ID, g.Node))
	spec := LXCSpec{ID: rec.ID, Template: tmpl, Plan: g, SSHKey: key.Public}
	if err := mk.Client.CreateLXC(ctx, spec); err != nil {
		// Proxmox lets only root@pam set some feature flags (keyctl): an API token gets nesting alone
		if !strings.Contains(strings.ToLower(err.Error()), "feature") || !slices.Contains(g.Features, "keyctl=1") {
			return err
		}
		spec.Plan.Features = slices.DeleteFunc(slices.Clone(g.Features), func(s string) bool { return s == "keyctl=1" })
		if err := mk.Client.CreateLXC(ctx, spec); err != nil {
			return err
		}
		mk.log(g.Name, fmt.Sprintf("Proxmox allows only root to turn on keyctl, so CT %d has nesting only. Docker usually runs fine; if it fails with keyring errors, run on %s: pct set %d --features nesting=1,keyctl=1", rec.ID, g.Node, rec.ID))
	}
	rec.Phase = PhaseCreated
	if err := writeRecord(state, rec); err != nil {
		return err
	}
	return mk.finish(ctx, cfg, g, rec, state)
}

// resume finishes a container that exists but isn't paired: when HEMB's record names it and its key is still
// there, from where it stopped; otherwise it says how to pair it by hand or undo it.
func (mk Maker) resume(ctx context.Context, cfg *config.Config, g GuestPlan, state string) error {
	id := g.Exists.ID
	rec, ok := ReadRecord(state, g.Name)
	switch {
	case ok && rec.ID == id && rec.Node == g.Node && rec.hasKey():
	case ok && rec.ID == id && rec.Node == g.Node:
		return fmt.Errorf("CT %d is HEMB's, but its one-time setup key is gone, so HEMB can't finish it. Make it again: hemb proxmox undo %s (it holds nothing yet), then apply again", id, g.Name)
	default:
		return fmt.Errorf("CT %d exists but its agent isn't paired, and HEMB has no record of making it. In its Console in Proxmox run: sudo hemb agent code, then here: hemb machine pair <its address> <code>. If HEMB made it and it holds nothing: hemb proxmox undo %s --force", id, g.Name)
	}
	mk.log(g.Name, fmt.Sprintf("CT %d was started by HEMB and not finished; finishing it", id))
	if err := mk.Client.waitUnlocked(ctx, "lxc", g.Node, id); err != nil {
		return err
	}
	if run, err := mk.Client.running(ctx, "lxc", g.Node, id); err != nil {
		return err
	} else if !run {
		mk.log(g.Name, fmt.Sprintf("starting CT %d", id))
		if err := mk.Client.StartLXC(ctx, g.Node, id); err != nil {
			return err
		}
	}
	return mk.finish(ctx, cfg, g, rec, state)
}

// finish takes a created container to paired: its address, the agent over SSH with the one-time key, the pairing,
// the apps moved to it and the config saved; only then the key is taken out and the record dropped.
func (mk Maker) finish(ctx context.Context, cfg *config.Config, g GuestPlan, rec GuestRecord, state string) error {
	actx, cancel := context.WithTimeout(ctx, AddressWait)
	addr, err := mk.Client.LXCAddress(actx, g.Node, rec.ID)
	cancel()
	if err != nil {
		return err
	}
	host := addr.String()
	b := Bootstrap{Addr: host, KeyFile: rec.KeyFile, KnownHosts: filepath.Join(state, "proxmox_known_hosts"),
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
		mk.log(g.Name, "its agent runs HEMB "+facts.Version+" and this one "+mk.Version+"; installs need the same version on both: hemb machine update "+host)
	}
	var moved []string
	for i, inst := range cfg.Components {
		if inst.Install && inst.Local() && slices.Contains(g.Apps, inst.ID) {
			cfg.Components[i].Host = host
			moved = append(moved, inst.ID)
		}
	}
	if cfg.Path() != "" {
		if err := cfg.Save(cfg.Path()); err != nil {
			return err
		}
	}
	rec.Phase = PhasePaired
	_ = writeRecord(state, rec)
	// the key goes from the guest first, then from here: with it kept here, a failure is tried again next time
	if err := b.RemoveKey(ctx, rec.Public); err != nil {
		mk.log(g.Name, fmt.Sprintf("couldn't take the one-time setup key out yet (%v); HEMB tries again next time", err))
	} else {
		forget(state, g.Name)
	}
	mk.log(g.Name, fmt.Sprintf("ready at %s (CT %d on %s), paired: %s", host, rec.ID, g.Node, m.Facts()))
	if len(moved) > 0 {
		mk.log(g.Name, fmt.Sprintf("%s now install there; a copy already running on this machine keeps running until you stop it", strings.Join(moved, ", ")))
	}
	return nil
}

// Undo removes a guest HEMB made that isn't finished, so it can be made again: only one tagged hemb that HEMB's
// record names (or any tagged hemb with force, for one made before records existed). A paired guest may hold
// apps and data, so it's never undone here.
func (mk Maker) Undo(ctx context.Context, cfg config.Config, f Facts, guest, state string, force bool) error {
	var g *Guest
	for i := range f.Guests {
		if f.Guests[i].Name == guest {
			g = &f.Guests[i]
		}
	}
	rec, ok := ReadRecord(state, guest)
	if g == nil {
		if ok && rec.Image != "" { // the VM wasn't made, but its disk was uploaded
			return mk.dropImage(ctx, rec, state)
		}
		forget(state, guest)
		return fmt.Errorf("there is no guest called %s on the cluster (nothing to undo)", guest)
	}
	if !hasTag(*g, "hemb") {
		return fmt.Errorf("%s (%d) wasn't made by HEMB, so HEMB won't remove it", guest, g.ID)
	}
	if PairedGuest(cfg, guest) != "" {
		return fmt.Errorf("%s is paired and may hold apps and their data: remove it in Proxmox if you mean to", guest)
	}
	if !force && (!ok || rec.ID != g.ID || rec.Node != g.Node) {
		return fmt.Errorf("HEMB has no record of making %s %d: if you are sure it holds nothing, run with --force", kindName(g.Kind), g.ID)
	}
	if err := mk.Client.waitUnlocked(ctx, g.Kind, g.Node, g.ID); err != nil {
		return err
	}
	if run, err := mk.Client.running(ctx, g.Kind, g.Node, g.ID); err != nil {
		return err
	} else if run {
		mk.log(guest, fmt.Sprintf("stopping %s %d", kindName(g.Kind), g.ID))
		if err := mk.Client.power(ctx, g.Kind, g.Node, g.ID, "stop"); err != nil {
			return err
		}
	}
	mk.log(guest, fmt.Sprintf("removing %s %d from %s", kindName(g.Kind), g.ID, g.Node))
	if err := mk.Client.destroy(ctx, g.Kind, g.Node, g.ID); err != nil {
		return err
	}
	if ok {
		return mk.dropImage(ctx, rec, state)
	}
	forget(state, guest)
	return nil
}

// WaitsForNode: the guest was made before on a node that is offline now (switched off, no power, its network
// down). It isn't an error: it and its apps wait for the node, and the other guests go on. The text says so.
func WaitsForNode(f Facts, g GuestPlan) (string, bool) {
	if g.Exists == nil {
		return "", false
	}
	for _, n := range f.Nodes {
		if n.Name == g.Exists.Node && !n.Online {
			return fmt.Sprintf("waits for %s, which is offline: %s (%s %d) and its apps carry on when it's back", n.Name, g.Name, kindName(g.Exists.Kind), g.Exists.ID), true
		}
	}
	return "", false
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
