package web

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/paths"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// The wizard's "Where" step (docs/proxmox.md): connect to a Proxmox VE host or cluster, answer what its API can't
// tell, and review or change the plan of guests. Nothing but the token's secret is saved before Install, like every
// other answer in the wizard.

// wizProxmox is the Proxmox part of the wizard's answers.
type wizProxmox struct {
	Use         bool                           `json:"use"` // install apps in guests on the cluster
	URL         string                         `json:"url"`
	TokenID     string                         `json:"token_id"`
	Fingerprint string                         `json:"fingerprint"`
	Secret      string                         `json:"secret,omitempty"` // only on the way in
	SecretSet   bool                           `json:"secret_set"`
	Nodes       map[string]config.ProxmoxNode  `json:"nodes,omitempty"`
	Grouping    string                         `json:"grouping,omitempty"`
	Packing     string                         `json:"packing,omitempty"`
	Guests      map[string]config.ProxmoxGuest `json:"guests,omitempty"`
	// Shares are the NAS folders for the guests; the Storage step edits the media library's (media: true).
	Shares []config.ProxmoxShare `json:"shares,omitempty"`
	// Drives are drives on the nodes for the guests (the Storage step).
	Drives []config.ProxmoxDrive `json:"drives,omitempty"`
	// USB are the sticks for the guests (the Guests step).
	USB []config.ProxmoxUSB `json:"usb,omitempty"`
	// Graphics are the apps that use their node's Intel or AMD graphics (their gpu option); absent: as it was.
	Graphics []string `json:"graphics"`
	// ShareUser and SharePass are the media share's SMB login, only on the way in; ShareLoginSet says one is saved.
	ShareUser     string `json:"share_user,omitempty"`
	SharePass     string `json:"share_pass,omitempty"`
	ShareLoginSet bool   `json:"share_login_set"`
	// DriveSharePass is the password for the login of a drive shared from its node, only on the way in;
	// DriveShareSet says one is saved.
	DriveSharePass string `json:"drive_share_pass,omitempty"`
	DriveShareSet  bool   `json:"drive_share_set"`
	// Backup is Proxmox's nightly backup of the guests (the Backups step). BackupPass is the Proxmox Backup
	// Server's password, only on the way in; BackupPassSet says one is saved.
	Backup        *config.ProxmoxBackup `json:"backup,omitempty"`
	BackupPass    string                `json:"backup_pass,omitempty"`
	BackupPassSet bool                  `json:"backup_pass_set"`
}

// mediaShare is the share the Storage step edits.
func (w *wizProxmox) mediaShare() *config.ProxmoxShare {
	for i := range w.Shares {
		if w.Shares[i].Media {
			return &w.Shares[i]
		}
	}
	return nil
}

func wizProxmoxFrom(cfg config.Config) *wizProxmox {
	p := cfg.Proxmox
	if p == nil {
		return nil
	}
	w := &wizProxmox{Use: p.InGuests, URL: p.URL, TokenID: p.TokenID, Fingerprint: p.Fingerprint,
		SecretSet: cfg.ProxmoxSecret() != "", Nodes: p.Nodes, Grouping: p.Grouping, Packing: p.Packing, Guests: p.Guests, Shares: p.Shares, Drives: p.Drives, USB: p.USB, Backup: p.Backup}
	w.Graphics = []string{}
	for _, in := range cfg.Components {
		if in.Install && in.Vars["gpu"] == "intel-amd" {
			w.Graphics = append(w.Graphics, in.ID)
		}
	}
	_, w.BackupPassSet = cfg.Secret(config.BackupServerSecret, "password")
	if m := w.mediaShare(); m != nil {
		_, w.ShareLoginSet = cfg.Secret(m.SecretName(), "username")
	}
	for _, d := range p.Drives {
		if _, ok := cfg.Secret(d.ShareSecret(), "password"); ok && d.Share != "" {
			w.DriveShareSet = true
		}
	}
	return w
}

// withGraphics is an app's answers with Intel or AMD graphics on or off. Another choice (nvidia) stays when it is off.
func withGraphics(vars map[string]string, on bool) map[string]string {
	if on == (vars["gpu"] == "intel-amd") {
		return vars
	}
	out := map[string]string{}
	for k, v := range vars {
		out[k] = v
	}
	delete(out, "gpu")
	if on {
		out["gpu"] = "intel-amd"
	}
	return out
}

// toConfig is what Install saves.
func (w *wizProxmox) toConfig() *config.Proxmox {
	return &config.Proxmox{URL: w.URL, TokenID: w.TokenID, Fingerprint: w.Fingerprint, InGuests: w.Use,
		Nodes: w.Nodes, Grouping: w.Grouping, Packing: w.Packing, Guests: w.Guests, Shares: w.Shares, Drives: w.Drives, Backup: w.Backup}
}

// haosGuest is the VM's name when HEMB makes Home Assistant OS.
const haosGuest = "haos"

// haosPlanned: Home Assistant goes in a VM in the plan of guests, not in a container.
func haosPlanned(cfg config.Config) bool {
	for _, g := range cfg.Proxmox.Guests {
		if g.Kind == "vm" && !g.Skip && slices.Contains(g.Apps, "home-assistant") {
			return true
		}
	}
	return false
}

// planHAOS puts Home Assistant in a VM of its own in the plan of guests (the Smart home step's "Make one for me").
// One that HEMB is linked to already isn't replaced: its data wouldn't come along.
func planHAOS(cfg *config.Config, old map[string]config.Instance) error {
	if !clusterMode(*cfg) {
		return errors.New("HEMB makes Home Assistant OS in a VM on Proxmox: connect to Proxmox on the Where step, or link the Home Assistant you have")
	}
	if in, ok := old["home-assistant"]; ok && !in.InstallsHere() {
		return errors.New("HEMB is linked to the Home Assistant at " + cfg.HA.URL + " already: keep that one, or take it out of HEMB first (hemb remove home-assistant)")
	}
	if haosPlanned(*cfg) {
		return nil
	}
	guests := map[string]config.ProxmoxGuest{}
	for k, v := range cfg.Proxmox.Guests {
		guests[k] = v
	}
	g := guests[haosGuest]
	g.Kind, g.Apps, g.Skip = "vm", []string{"home-assistant"}, false
	guests[haosGuest] = g
	cfg.Proxmox.Guests = guests
	return nil
}

// pmClient is the client for these answers; the secret is the one typed now or the one saved before.
func (s *Server) pmClient(cfg config.Config, w *wizProxmox) (*proxmox.Client, error) {
	if w == nil || w.URL == "" || w.Fingerprint == "" {
		return nil, errors.New("connect to Proxmox first")
	}
	secret := w.Secret
	if secret == "" {
		secret = cfg.ProxmoxSecret()
	}
	if secret == "" || w.TokenID == "" {
		return nil, errors.New("type the API token ID and its secret")
	}
	return &proxmox.Client{BaseURL: w.URL, TokenID: w.TokenID, Secret: secret, Fingerprint: w.Fingerprint}, nil
}

// handleProxmoxCheck: the certificate the host shows, to compare with the one on its own web page before the token
// is sent.
func (s *Server) handleProxmoxCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL          string `json:"url"`
		BackupServer string `json:"backup_server"` // a Proxmox Backup Server instead: its address
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if a := strings.TrimSpace(req.BackupServer); a != "" {
		req.URL = "https://" + net.JoinHostPort(a, proxmox.BackupServerPort)
	}
	u, err := proxmox.NormalizeURL(req.URL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	fp, err := proxmox.PeerFingerprint(ctx, u)
	if err != nil {
		http.Error(w, "can't reach "+u+": "+err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"url": u, "fingerprint": fp, "shown": proxmox.FormatFingerprint(fp)})
}

// pmNode is one node as the page shows it.
type pmNode struct {
	Name     string              `json:"name"`
	Usable   bool                `json:"usable"`
	CPU      string              `json:"cpu"`
	Threads  int                 `json:"threads"`
	MemMB    int                 `json:"mem_mb"`
	BudgetMB int                 `json:"budget_mb"`
	CPUType  string              `json:"cpu_type"`
	VMs      bool                `json:"vms"`
	Votes    int                 `json:"votes"`
	Error    string              `json:"error,omitempty"`
	Storage  []string            `json:"storage"`
	Answers  config.ProxmoxNode  `json:"answers"`
	Findings []map[string]string `json:"findings"`
	Guests   []proxmox.Guest     `json:"guests,omitempty"`
}

func findingsJSON(fs []proxmox.Finding) []map[string]string {
	out := []map[string]string{}
	for _, f := range fs {
		out = append(out, map[string]string{"level": string(f.Level), "rule": f.Rule, "text": f.Text, "node": f.Node})
	}
	return out
}

func factsJSON(f proxmox.Facts, r proxmox.Rules, answers map[string]config.ProxmoxNode) map[string]any {
	var nodes []pmNode
	for i, n := range f.Nodes {
		nr := r.Nodes[i]
		pn := pmNode{Name: n.Name, Usable: nr.Usable, CPU: n.CPU.Model, Threads: n.CPU.Threads, MemMB: n.MemMB,
			BudgetMB: nr.BudgetMB, CPUType: nr.CPUType, VMs: nr.VMs, Votes: n.Votes, Error: n.Error, Storage: nr.Disks,
			Answers: answers[n.Name]}
		var mine []proxmox.Finding
		for _, x := range r.Findings {
			if x.Node == n.Name {
				mine = append(mine, x)
			}
		}
		pn.Findings = findingsJSON(mine)
		for _, g := range f.Guests {
			if g.Node == n.Name {
				pn.Guests = append(pn.Guests, g)
			}
		}
		nodes = append(nodes, pn)
	}
	var cluster []proxmox.Finding
	for _, x := range r.Findings {
		if x.Node == "" {
			cluster = append(cluster, x)
		}
	}
	return map[string]any{"version": f.Version, "cluster": f.Cluster, "quorate": f.Quorate, "can_create": f.CanCreate,
		"nodes": nodes, "findings": findingsJSON(cluster), "cpu_type": r.CPUType}
}

// handleProxmoxConnect reads the cluster with the token and keeps its secret beside the config (the only thing
// saved before Install: the page never gets it back).
func (s *Server) handleProxmoxConnect(w http.ResponseWriter, r *http.Request) {
	var req wizProxmox
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	cfg, _, err := s.loadConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	c, err := s.pmClient(cfg, &req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	f, err := proxmox.Read(ctx, c)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if req.Secret != "" {
		if err := cfg.For(s.who(r)).SetProxmoxSecret(req.Secret); err != nil {
			http.Error(w, "couldn't save the token's secret: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	fj := factsJSON(f, proxmox.Apply(f, req.Nodes), req.Nodes)
	fj["self"] = s.selfGuest(f)
	if t, err := proxmox.BackupTargets(ctx, c); err == nil {
		fj["backup_targets"] = t
	}
	writeJSON(w, fj)
}

// pmGuest is one planned guest as the page shows it.
type pmGuest struct {
	Name     string              `json:"name"`
	Kind     string              `json:"kind"`
	USB      bool                `json:"usb,omitempty"` // it can use a Zigbee or Z-Wave stick
	GPU      []string            `json:"gpu,omitempty"` // its apps that can use Intel or AMD graphics
	Node     string              `json:"node"`
	Apps     []string            `json:"apps"`
	Cores    int                 `json:"cores"`
	RAMMB    int                 `json:"ram_mb"`
	DiskGB   int                 `json:"disk_gb"`
	Storage  string              `json:"storage"`
	Bridge   string              `json:"bridge"`
	Address  string              `json:"address"`
	CPUType  string              `json:"cpu_type,omitempty"`
	Why      []string            `json:"why"`
	Problems []map[string]string `json:"problems"`
	Chosen   []string            `json:"chosen"`
	Blocked  bool                `json:"blocked"`
	Exists   *proxmox.Guest      `json:"exists,omitempty"`
	Image    string              `json:"image,omitempty"` // Home Assistant OS: a VM from a ready-made disk
	Ready    string              `json:"ready,omitempty"` // the paired machine, when it is made already
}

// handleProxmoxPlan plans the apps chosen in the wizard with the answers so far. Nothing is saved.
func (s *Server) handleProxmoxPlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Proxmox *wizProxmox                  `json:"proxmox"`
		Apps    []string                     `json:"apps"`
		Vars    map[string]map[string]string `json:"vars,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	cfg, _, err := s.loadConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	c, err := s.pmClient(cfg, req.Proxmox)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	f, err := proxmox.Read(ctx, c)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	ids := req.Apps
	for _, in := range cfg.Components {
		if m := cfg.Machines[in.Host]; m.ProxmoxGuest != "" && m.Appliance() {
			ids = append(ids, in.ID) // a VM HEMB made stays in the plan, though the app in it is only linked
		}
	}
	apps, err := proxmox.AppsFor(s.Catalog, s.withVoice(ids), req.Vars)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pm := req.Proxmox
	p := proxmox.MakePlan(proxmox.Input{Facts: f, Answers: pm.Nodes, Grouping: pm.Grouping, Packing: pm.Packing, Overrides: pm.Guests, Apps: apps})
	proxmox.Conflicts(cfg, &p)
	writeJSON(w, planJSON(cfg, f, p, s.Catalog))
}

// withVoice is the apps as the page sends them; the voice engines the Voice step adds are planned with them once
// Install has saved them, so here only the apps listed count.
func (s *Server) withVoice(ids []string) []string {
	var out []string
	for _, id := range ids {
		if _, ok := s.Catalog.Get(id); ok && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func planJSON(cfg config.Config, f proxmox.Facts, p proxmox.Plan, cat *catalog.Catalog) map[string]any {
	guests := []pmGuest{}
	for _, g := range p.Guests {
		image := ""
		if g.Image != nil {
			image = g.Image.Name
		}
		g.Problems = slices.DeleteFunc(slices.Clone(g.Problems), func(f proxmox.Finding) bool { return f.Rule == "usb" || f.Rule == "gpu" && g.Kind == "lxc" }) // the page has boxes for these
		var gpu []string
		for _, id := range g.Apps {
			if c, ok := cat.Get(id); ok && g.Kind == "lxc" && proxmox.TakesGraphics(c) {
				gpu = append(gpu, id)
			}
		}
		guests = append(guests, pmGuest{GPU: gpu, Image: image, Name: g.Name, Kind: g.Kind, Node: g.Node, Apps: g.Apps, Cores: g.Cores, RAMMB: g.RAMMB,
			DiskGB: g.DiskGB, Storage: g.Storage, Bridge: g.Bridge, Address: g.Address, CPUType: g.CPUType, Why: g.Why,
			Problems: findingsJSON(g.Problems), Chosen: g.Chosen, Blocked: g.Blocked(), Exists: g.Exists,
			Ready: proxmox.PairedGuest(cfg, g.Name), USB: slices.Contains(g.Devices, "usb")})
	}
	nodes := []string{}
	for i, n := range f.Nodes {
		if p.Rules.Nodes[i].Usable {
			nodes = append(nodes, n.Name)
		}
	}
	skipped := p.Skipped
	if skipped == nil {
		skipped = []string{}
	}
	return map[string]any{"guests": guests, "skipped": skipped, "findings": findingsJSON(p.Findings), "nodes": nodes,
		"can_create": f.CanCreate}
}

// detectRunsOn is what HEMB runs on (host, lxc, qemu or ""); tests replace it.
var detectRunsOn = func() string { return proxmox.Detect("/") }

// clusterMode: Install puts apps into guests on the cluster instead of onto this machine.
func clusterMode(cfg config.Config) bool { return proxmox.ClusterMode(cfg) }

// newMaker is the proxmox.Maker for the web page; tests replace it.
var newMaker = func(c *proxmox.Client, log func(guest, msg string)) (proxmox.Maker, error) {
	bin, err := os.Executable()
	if err != nil {
		return proxmox.Maker{}, err
	}
	return proxmox.Maker{Client: c, Run: proxmox.SSH, Binary: bin, Pair: agent.Pair, Log: log}, nil
}

// guestLimit bounds making one guest: a container template's download, and Docker's packages inside it.
const guestLimit = time.Hour

// runCluster makes the guests the plan needs (each step checks first, so guests made before are only compared),
// then installs every app: in their guests through their agents. Apps whose guest couldn't be made wait; they are
// never installed on this machine instead.
func (s *Server) runCluster(ctx context.Context, progress func(ops.StepResult)) []ops.StepResult {
	var out []ops.StepResult
	emit := func(comp, label string, st verbs.Status, detail string) {
		sr := ops.StepResult{Component: comp, Label: label, Outcome: verbs.Outcome{Status: st, Detail: detail}}
		out = append(out, sr)
		progress(sr)
	}
	cfg, err := config.Load(s.ConfigPath)
	if err != nil {
		emit("hemb", "config", verbs.Failed, err.Error())
		return out
	}
	cfg = cfg.For(events.From(ctx))
	p := cfg.Proxmox
	c := &proxmox.Client{BaseURL: p.URL, TokenID: p.TokenID, Secret: cfg.ProxmoxSecret(), Fingerprint: p.Fingerprint}
	f, err := proxmox.Read(ctx, c)
	if err != nil {
		emit("proxmox", "read the cluster", verbs.Failed, err.Error())
		return out
	}
	plan, err := proxmox.PlanConfig(cfg, f, s.Catalog)
	if err != nil {
		emit("proxmox", "plan", verbs.Failed, err.Error())
		return out
	}
	making := ctx // the guest being made, for its live progress
	mk, err := newMaker(c, func(guest, msg string) { live.Say(making, msg); emit(guest, msg, verbs.Done, "") })
	if err != nil {
		emit("proxmox", "plan", verbs.Failed, err.Error())
		return out
	}
	mk.Version = s.Version
	mk.NeedsYou = func(guest, msg string) { emit(guest, "finish by hand", verbs.Manual, msg) }
	guestOf := map[string]string{}
	for _, g := range plan.Guests {
		for _, a := range g.Apps {
			guestOf[a] = g.Name
		}
	}
	for _, g := range plan.Guests {
		if ctx.Err() != nil { // stopped: a guest cut off half-way is finished the next time
			return out
		}
		if proxmox.PairedGuest(cfg, g.Name) != "" && g.Exists != nil && !proxmox.Unfinished(paths.State(s.ConfigPath), g.Name) {
			continue
		}
		if why, waits := proxmox.WaitsForNode(f, g); waits {
			emit(g.Name, "make the guest", verbs.Manual, why)
			continue
		}
		var why string
		switch {
		case g.Blocked():
			var reasons []string
			for _, x := range g.Problems {
				if x.Level == proxmox.Block {
					reasons = append(reasons, x.Text)
				}
			}
			why = "can't be made as planned: " + strings.Join(reasons, "; ")
		case g.Kind == "vm" && g.Image == nil:
			why = "is a VM, and HEMB makes those only for apps that come as a whole system (Home Assistant OS)"
		case !f.CanCreate:
			why = "can't be made: the Proxmox token may only read (give hemb@pve the PVEAdmin role on /)"
		}
		if why == "" {
			gctx, end := live.Begin(ctx, g.Name, "make the guest", "making "+g.Name+" on "+g.Node, live.Limits{Total: guestLimit})
			making = gctx
			err := mk.Make(gctx, &cfg, g, paths.State(s.ConfigPath))
			limit := end()
			making = ctx
			if err != nil && ctx.Err() != nil {
				why = "was stopped before it was finished; running setup again finishes it"
			} else if err != nil && limit != nil {
				why = "isn't finished: " + limit.Error()
			} else if err != nil {
				why = err.Error()
			} else if err := cfg.Save(s.ConfigPath); err != nil {
				why = err.Error()
			}
		}
		if why != "" {
			emit(g.Name, "make the guest", verbs.Failed, g.Name+" "+why)
		}
	}
	if ctx.Err() != nil {
		return out
	}
	// shares: storage on every node, then the folder in each guest (unprivileged containers can't mount them)
	sctx, end := live.Begin(ctx, "proxmox", "shares", "sharing the media folders with the guests", live.Limits{Total: guestLimit})
	manual, err := mk.Shares(sctx, &cfg)
	if err == nil {
		var more []string
		more, err = mk.Drives(sctx, &cfg)
		manual = append(manual, more...)
	}
	if limit := end(); err != nil && limit != nil {
		err = limit
	}
	if err == nil {
		err = cfg.Save(s.ConfigPath)
	}
	for _, m := range manual {
		guest, text, _ := strings.Cut(m, ": ")
		emit(guest, "share folder", verbs.Manual, text)
	}
	if err != nil {
		emit("proxmox", "shares", verbs.Failed, err.Error())
	}
	if len(cfg.Proxmox.USB) > 0 {
		uctx, end := live.Begin(ctx, "proxmox", "usb sticks", "handing the USB sticks to their guests", live.Limits{Total: 10 * time.Minute})
		manual, err := mk.USB(uctx, &cfg, s.Catalog)
		if limit := end(); err != nil && limit != nil {
			err = limit
		}
		if err == nil {
			err = cfg.Save(s.ConfigPath)
		}
		for _, m := range manual {
			guest, text, _ := strings.Cut(m, ": ")
			emit(guest, "usb stick", verbs.Manual, text)
		}
		if err != nil {
			emit("proxmox", "usb sticks", verbs.Failed, err.Error())
		}
	}
	gctx, endGraphics := live.Begin(ctx, "proxmox", "graphics", "lending the nodes' graphics to the media apps", live.Limits{Total: 10 * time.Minute})
	manual, err = mk.Graphics(gctx, &cfg, s.Catalog)
	if limit := endGraphics(); err != nil && limit != nil {
		err = limit
	}
	if err == nil {
		err = cfg.Save(s.ConfigPath)
	}
	for _, m := range manual {
		guest, text, _ := strings.Cut(m, ": ")
		emit(guest, "graphics", verbs.Manual, text)
	}
	if err != nil {
		emit("proxmox", "graphics", verbs.Failed, err.Error())
	}
	// the guests' nightly backup, made by Proxmox: after the guests and shares, which it covers and may use
	if cfg.Proxmox.Backup != nil {
		bctx, end := live.Begin(ctx, "proxmox", "guest backups", "setting up the guests' nightly backup", live.Limits{Total: 10 * time.Minute})
		manual, err := mk.Backups(bctx, cfg)
		if limit := end(); err != nil && limit != nil {
			err = limit
		}
		for _, m := range manual {
			emit("proxmox", "guest backups", verbs.Manual, strings.TrimPrefix(m, "guest backups: "))
		}
		if err != nil {
			emit("proxmox", "guest backups", verbs.Failed, err.Error())
		}
	}
	// install: apps in paired guests through their agents. An app still on this machine has no guest yet (it
	// couldn't be made, or the person skipped it): it waits, so nothing lands on this machine by mistake.
	run, waiting := proxmox.Waiting(cfg)
	for _, id := range waiting {
		where := "its guest " + guestOf[id]
		if guestOf[id] == "" {
			where = "a guest (its guest is skipped in the plan)"
		}
		emit(id, "install", verbs.Manual, "waits for "+where)
	}
	eng := engine.Build(run, s.Catalog, sysinfo.Read())
	r := verbs.New(ha.New(cfg.HA.URL, cfg.Token()), cfg.StackDir, false)
	out = append(out, ops.Apply(ctx, eng, r, progress)...)
	return out
}
