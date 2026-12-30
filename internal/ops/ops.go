// Package ops is what HEMB does with a plan: Apply installs what's marked for this machine and wires every
// route; Check tests every component and every route and says which link in a chain is broken.
package ops

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/probe"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// ListStacks lists the Compose projects on this machine (replaceable in tests).
var ListStacks = func(ctx context.Context) ([]stacks.Project, error) { return stacks.List(ctx, nil) }

type StepResult struct {
	Component string        `json:"component"`
	Label     string        `json:"label"`
	Outcome   verbs.Outcome `json:"outcome"`
}

// Apply installs local components, then runs each route's link steps.
func Apply(ctx context.Context, p *engine.Plan, r *verbs.Runner, progress func(StepResult)) []StepResult {
	var out []StepResult
	if r.SaveSecret == nil {
		r.SaveSecret = p.Cfg.SetSecret // a key a program makes during setup (Jellyfin's) is kept like any secret
	}
	emit := func(sr StepResult) {
		out = append(out, sr)
		if progress != nil {
			progress(sr)
		}
	}
	sharesOK := applyShares(ctx, p.Cfg, r, emit)  // this machine's NAS folders first: apps mustn't start on empty ones
	dockerWait, dockerOK := dockerGate(ctx, p, r) // asked once, not once per app
	down := map[string]string{}                   // paired machines found off in this apply
	for _, n := range p.Nodes {
		if ctx.Err() != nil { // stopped: nothing new is started, and what's left isn't reported as failed
			return out
		}
		mv, moving := PendingMove(p.Cfg, n.Component.ID)
		switch {
		case n.Instance.Install && moving: // moved, its data not copied yet: it would start empty (copydata.go)
			emit(StepResult{n.Component.ID, "install", waitsForCopy(mv)})
		case n.Instance.InstallsHere() && !sharesOK:
			emit(StepResult{n.Component.ID, "install", sharesWait})
		case n.Instance.InstallsHere() && !dockerOK && usesDocker(n.Component):
			emit(StepResult{n.Component.ID, "install", dockerWait})
		case n.Instance.InstallsHere():
			installNode(ctx, p, r, n, emit)
		case n.Instance.Install:
			installRemote(ctx, p, r, n, emit, down) // on a paired machine, through its agent (remote.go)
		}
	}
	var gate haGate // Home Assistant is backed up before its first change
	for _, rt := range p.Routes {
		if ctx.Err() != nil {
			return out
		}
		if rt.Provider == nil {
			emit(StepResult{rt.Consumer.Component.ID, "route " + rt.Name(), verbs.Outcome{Status: verbs.Manual,
				Detail: "nothing in this home provides " + rt.Need.Kind, Text: "Add one of: " + fmt.Sprint(rt.Candidates)}})
			continue
		}
		ep := rt.Endpoint
		vars := p.Vars(rt.Consumer, rt.Provider, &ep)
		// Reconcile: a link with a verify that names the exact object (api-ensure) is checked first, and left
		// alone when it's already in place. api-ensure link steps check before they change anything themselves.
		if v := rt.Need.Verify; v != nil && v.Verb == "api-ensure" && !r.DryRun {
			if o := r.Verify(ctx, rt.Consumer.Component, *v, vars); o.Status == verbs.Done {
				emit(StepResult{rt.Consumer.Component.ID, "link " + rt.Name(), verbs.Outcome{Status: verbs.Done, Detail: "already connected: " + o.Detail}})
				recordLink(p.Cfg, routeRecord(rt))
				continue
			}
		}
		allDone, automated := true, false
		for _, s := range rt.Need.Link {
			if !s.Applies(vars) {
				continue
			}
			if strings.HasPrefix(s.Verb, "ha-") && !gate.ready(ctx, p, r, emit) { // every ha- verb changes Home Assistant
				emit(StepResult{rt.Consumer.Component.ID, "link " + rt.Name(), verbs.Outcome{Status: verbs.Manual,
					Detail: "not linked: Home Assistant's backup didn't work", Text: "Fix the backup (above), then run apply again."}})
				allDone = false
				break
			}
			o := runStep(ctx, r, rt.Consumer.Component, s, "link "+rt.Name(), vars)
			emit(StepResult{rt.Consumer.Component.ID, "link " + rt.Name(), o})
			automated = automated || s.Verb != "manual"
			allDone = allDone && o.Status == verbs.Done
			if o.Status == verbs.Failed || o.Waits {
				break
			}
		}
		if allDone && automated && !r.DryRun {
			recordLink(p.Cfg, routeRecord(rt))
		}
	}
	if ctx.Err() != nil {
		return out
	}
	if p.Cfg.Voice.Active() && planHas(p, "home-assistant") && !gate.ready(ctx, p, r, emit) {
		emit(StepResult{"home-assistant", "voice pipeline", verbs.Outcome{Status: verbs.Manual,
			Detail: "not changed: Home Assistant's backup didn't work", Text: "Fix the backup (above), then run apply again."}})
	} else if sr, ok := applyVoice(ctx, p, r); ok {
		emit(sr)
	}
	if ctx.Err() == nil && planHas(p, "home-assistant") {
		applyHAPackages(ctx, p, r, &gate, emit)
	}
	return out
}

// installNode runs one app's install steps on this machine: its secrets, its folders, then each step in order.
func installNode(ctx context.Context, p *engine.Plan, r *verbs.Runner, n *engine.Node, emit func(StepResult)) {
	// before anything is made for it, passwords included: the program there may be one HEMB should connect to
	if o, ok := portsFree(ctx, r, n); !ok {
		emit(StepResult{n.Component.ID, "install", o})
		return
	}
	if !r.DryRun {
		for _, msg := range ensureSecrets(p.Cfg, n.Component) {
			emit(StepResult{n.Component.ID, "secret", verbs.Outcome{Status: verbs.Done, Detail: msg}})
		}
	}
	vars := p.Vars(n, nil, nil)
	if missing := missingSecrets(p.Cfg, n.Component, vars); len(missing) > 0 {
		emit(StepResult{n.Component.ID, "install", verbs.Outcome{Status: verbs.Manual,
			Detail: "waiting for: " + strings.Join(missing, ", "),
			Text:   "Set it, then run apply again: hemb options " + n.Component.ID + " " + missing[0] + "=..."}})
		return
	}
	// Its folders first, owned by the media user, so Docker doesn't make them as root (and before any
	// template step writes a file into one).
	if !r.DryRun && len(n.Component.Install) > 0 {
		// the ledger first, then the folders: a power cut in between must not lose which folders are HEMB's
		if plan, err := verbs.FoldersToMake(n.Component, vars); err == nil && len(plan) > 0 {
			if err := recordInstalled(p.Cfg, n.Component.ID, r.StackDir, plan); err != nil {
				emit(StepResult{n.Component.ID, "folders", verbs.Outcome{Status: verbs.Failed, Detail: "couldn't write the install ledger: " + err.Error()}})
				return
			}
		}
	}
	fo, made := r.Folders(ctx, n.Component, vars)
	if !r.DryRun && len(n.Component.Install) > 0 {
		if err := recordInstalled(p.Cfg, n.Component.ID, r.StackDir, made); err != nil && fo.Status == verbs.Done {
			fo = verbs.Outcome{Status: verbs.Failed, Detail: "couldn't write the install ledger: " + err.Error()}
		}
	}
	if fo.Status != verbs.Done || len(made) > 0 {
		emit(StepResult{n.Component.ID, "folders", fo})
	}
	if fo.Status == verbs.Failed {
		return
	}
	for i, s := range n.Component.Install {
		if !s.Applies(vars) {
			continue
		}
		label := fmt.Sprintf("install step %d (%s)", i+1, s.Verb)
		o := withLog(ctx, r, n, vars, runStep(ctx, r, n.Component, s, label, vars))
		emit(StepResult{n.Component.ID, label, o})
		if o.Status == verbs.Failed || o.Waits {
			break // later steps depend on earlier ones
		}
	}
}

type NodeStatus struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Category string       `json:"category"`
	What     string       `json:"what"`
	Host     string       `json:"host"`
	Local    bool         `json:"local"`
	Install  bool         `json:"install"`
	Settings string       `json:"settings_url"`
	Note     string       `json:"settings_note"`
	Result   probe.Result `json:"result"`
	Checked  bool         `json:"checked"` // false: no check defined
	// Login: whether HEMB can use the program's API with the saved key (nil: no key saved, or no API login).
	Login *probe.Result `json:"login,omitempty"`
	// LoginHint: how to save one, for a program HEMB connects to that has an API login but no key yet.
	LoginHint string `json:"login_hint,omitempty"`
	// Docker: Docker's own record of the app's containers (restarts, memory kills, exit codes, health checks), for
	// apps HEMB installs on this machine when Docker answers. An app can answer its probe and still be unwell here.
	Docker *DockerHealth `json:"docker,omitempty"`
}

type Link struct {
	Label  string       `json:"label"`
	Result probe.Result `json:"result"`
}

type RouteStatus struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Protocol   string   `json:"protocol"`
	Consumer   string   `json:"consumer"`
	Provider   string   `json:"provider"`
	Optional   bool     `json:"optional"`
	OK         bool     `json:"ok"`
	Links      []Link   `json:"links"`
	BrokenAt   string   `json:"broken_at,omitempty"`
	FixURL     string   `json:"fix_url,omitempty"` // settings page of the side that's broken
	Why        string   `json:"why,omitempty"`
	Candidates []string `json:"candidates,omitempty"`
}

type Report struct {
	Time     time.Time     `json:"time"`
	Nodes    []NodeStatus  `json:"nodes"`
	Routes   []RouteStatus `json:"routes"`
	Host     []HostCheck   `json:"host"`               // this machine: Docker, free space, graphics
	Leftover []Leftover    `json:"leftover,omitempty"` // links HEMB made that nothing wants any more
	// LeftoverStacks are HEMB's own Compose projects and compose folders that no app in the config owns.
	LeftoverStacks []LeftoverStack `json:"leftover_stacks,omitempty"`
	// Recovery: will this machine come back by itself after a power cut, and did the other machines (recovery.go).
	Recovery *Recovery `json:"recovery,omitempty"`
	Warnings []string  `json:"warnings"`
	Unknown  []string  `json:"unknown"`
	// HABroken are Home Assistant's integrations that it has but can't set up (they point at a program that's
	// gone or moved), whether HEMB made them or not: hemb apply repairs the ones HEMB links.
	HABroken []ha.Entry `json:"ha_broken,omitempty"`
	// GuestBackups: how Proxmox's nightly backups of the guests stand (guest_backup.go).
	GuestBackups *proxmox.BackupState `json:"guest_backups,omitempty"`
}

// Check tests every component and route (in parallel; a slow machine doesn't hold up the rest).
func Check(ctx context.Context, p *engine.Plan, r *verbs.Runner) Report {
	rep := Report{Time: time.Now(), Warnings: p.Warnings, Unknown: p.Unknown, Leftover: Leftovers(p)}
	rep.Nodes = make([]NodeStatus, len(p.Nodes))
	rep.Routes = make([]RouteStatus, len(p.Routes))
	var wg sync.WaitGroup
	for i, n := range p.Nodes {
		wg.Add(1)
		go func(i int, n *engine.Node) {
			defer wg.Done()
			vars := p.Vars(n, nil, nil)
			ns := NodeStatus{ID: n.Component.ID, Name: n.Component.Name, Category: n.Component.Category, What: n.Component.What,
				Host: n.Host, Local: n.Instance.Local(), Install: n.Instance.Install,
				Settings: engine.Expand(n.Component.Settings.URL, vars), Note: engine.Expand(n.Component.Settings.Note, vars)}
			if n.Component.Check != nil {
				ns.Checked = true
				ns.Result = probe.Run(ctx, r.Target(*n.Component.Check, vars))
			}
			if l := n.Component.Login; l != nil {
				if t, ok := LoginTarget(p, r, n); ok {
					res := probe.Run(ctx, t)
					ns.Login = &res
				} else if !n.Instance.Install {
					ns.LoginHint = fmt.Sprintf("hemb login %s saves its API key (%s), so HEMB can set it up and check it through its API", n.Component.ID, l.Where)
				}
			}
			rep.Nodes[i] = ns
		}(i, n)
	}
	for i, rt := range p.Routes {
		wg.Add(1)
		go func(i int, rt engine.Route) {
			defer wg.Done()
			rep.Routes[i] = checkRoute(ctx, p, r, rt)
		}(i, rt)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		rep.Host = hostChecks(ctx, p)
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		rep.GuestBackups = guestBackups(ctx, p.Cfg, rep.Time)
	}()
	if r.HA.HasToken() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if entries, err := r.HA.Entries(ctx, ""); err == nil {
				for _, e := range entries {
					if e.Broken() {
						rep.HABroken = append(rep.HABroken, e)
					}
				}
			}
		}()
	}
	var projects []stacks.Project
	var stacksErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		projects, stacksErr = ListStacks(ctx) // Docker not answering: only the compose folders are looked at
		rep.LeftoverStacks = LeftoverStacks(p.Cfg, projects)
	}()
	wg.Wait()
	health := remoteDockerHealth(ctx, p.Cfg, rep.Nodes) // the apps on other machines, from their agents
	if stacksErr == nil {
		for id, h := range dockerHealth(p.Cfg, rep.Nodes, projects) {
			health[id] = h
		}
	} else {
		projects = nil
	}
	for id, h := range health {
		for i := range rep.Nodes {
			if rep.Nodes[i].ID == id {
				rep.Nodes[i].Docker = h
			}
		}
	}
	rep.Recovery = recovery(ctx, p, rep.Nodes, projects)
	return rep
}

// LoginTarget is the request that tests a node's saved API key; ok is false when it has no login or no key.
func LoginTarget(p *engine.Plan, r *verbs.Runner, n *engine.Node) (probe.Target, bool) {
	l := n.Component.Login
	if l == nil {
		return probe.Target{}, false
	}
	key, ok := p.LoginKey(n)
	if !ok {
		return probe.Target{}, false
	}
	value := key
	if l.Format != "" {
		value = strings.ReplaceAll(l.Format, "{key}", key)
	}
	t := r.Target(catalog.Step{Probe: "http", Path: l.Path}, p.Vars(n, nil, nil))
	t.Header, t.Login = map[string]string{l.Header: value}, true
	return t, true
}

// LoginSecret is the name a program's API key is saved under (secrets/<id>.login beside the config).
const LoginSecret = engine.LoginSecret

func checkRoute(ctx context.Context, p *engine.Plan, r *verbs.Runner, rt engine.Route) RouteStatus {
	rs := RouteStatus{Name: rt.Name(), Kind: rt.Need.Kind, Protocol: rt.Need.Protocol, Consumer: rt.Consumer.Component.Name,
		Optional: rt.Need.Optional, Why: rt.Need.Why, Candidates: rt.Candidates}
	consumerVars := p.Vars(rt.Consumer, nil, nil)
	if rt.Provider == nil {
		rs.BrokenAt = "nothing provides " + rt.Need.Kind
		return rs
	}
	rs.Provider = rt.Provider.Component.Name
	ep := rt.Endpoint
	vars := p.Vars(rt.Consumer, rt.Provider, &ep)
	providerVars := p.Vars(rt.Provider, nil, nil)
	// The provider answering in its own protocol, then each check that the consumer is set up to use it. All
	// read-only and one call each: check never changes anything, and never sits between the two programs.
	type link struct {
		label string
		run   func() probe.Result
		fix   string
	}
	answers := link{fmt.Sprintf("%s answers (%s on %s:%d)", rt.Provider.Component.Name, ep.Protocol, rt.Provider.Host, ep.Port),
		func() probe.Result { return probe.Run(ctx, r.Target(engine.ProbeFor(ep), vars)) },
		engine.Expand(rt.Provider.Component.Settings.URL, providerVars)}
	if c := rt.Provider.Component; c.Tier == "service" && c.Check != nil && rt.Provider.Instance.Local() {
		// a cloud service (an AI agent's API) has no address in the home: its own check names where it answers
		check := *c.Check
		answers.label = fmt.Sprintf("%s answers (%s)", c.Name, check.Host)
		answers.run = func() probe.Result { return probe.Run(ctx, r.Target(check, providerVars)) }
	}
	links := []link{answers}
	for _, v := range rt.Need.VerifySteps() {
		v := v
		links = append(links, link{fmt.Sprintf("%s is connected to it", rt.Consumer.Component.Name), func() probe.Result {
			o := r.Verify(ctx, rt.Consumer.Component, v, vars)
			switch o.Status {
			case verbs.Done:
				return probe.Result{OK: true, Detail: o.Detail}
			case verbs.Manual: // no API key yet: the link can't be read, which isn't the same as broken
				return probe.Result{OK: true, Detail: "not checked: " + strings.TrimPrefix(o.Detail, "can't check: ")}
			}
			return probe.Result{Detail: o.Detail}
		}, engine.Expand(rt.Consumer.Component.Settings.URL, consumerVars)})
	}
	rs.OK = true
	for _, l := range links {
		if !rs.OK { // an earlier link is broken: testing this one would only add noise
			rs.Links = append(rs.Links, Link{Label: l.label, Result: probe.Result{Detail: "not checked: fix the step above first"}})
			continue
		}
		res := l.run()
		rs.Links = append(rs.Links, Link{Label: l.label, Result: res})
		if !res.OK {
			rs.OK, rs.BrokenAt, rs.FixURL = false, l.label, l.fix
		}
	}
	return rs
}

// missingSecrets lists required secrets the person hasn't set yet, among those their answers ask for (a secret
// with when: notify=ntfy is only required when notify is ntfy).
func missingSecrets(cfg config.Config, c catalog.Component, vars map[string]string) []string {
	var out []string
	for _, o := range c.Options {
		if o.Type == "secret" && o.Required && o.Applies(vars) {
			if _, ok := cfg.Secret(c.ID, o.Name); !ok {
				out = append(out, o.Name)
			}
		}
	}
	return out
}

// ensureSecrets makes the secrets a component generates for itself (database passwords) the first time
// it's installed, and never changes them afterwards.
func ensureSecrets(cfg config.Config, c catalog.Component) []string {
	var msgs []string
	for _, o := range c.Options {
		if o.Type != "secret" || !o.Generate {
			continue
		}
		if _, ok := cfg.Secret(c.ID, o.Name); ok {
			continue
		}
		if err := cfg.SetSecret(c.ID, o.Name, randomSecret()); err != nil {
			msgs = append(msgs, "couldn't save "+o.Name+": "+err.Error())
			continue
		}
		msgs = append(msgs, "made a new "+o.Label+" in "+cfg.SecretPath(c.ID, o.Name))
	}
	return msgs
}

// randomSecret: 32 letters and digits (some programs choke on symbols in connection strings).
func randomSecret() string {
	const set = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	limit := 256 - 256%len(set) // reject bytes past the last full round, so every character is equally likely
	out := make([]byte, 0, 32)
	buf := make([]byte, 64)
	for len(out) < 32 {
		if _, err := rand.Read(buf); err != nil {
			panic(err)
		}
		for _, c := range buf {
			if int(c) < limit && len(out) < 32 {
				out = append(out, set[int(c)%len(set)])
			}
		}
	}
	return string(out)
}

// planHas says whether a component is in the plan.
func planHas(p *engine.Plan, id string) bool {
	for _, n := range p.Nodes {
		if n.Component.ID == id {
			return true
		}
	}
	return false
}
