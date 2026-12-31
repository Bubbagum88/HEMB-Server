package catalog

// The module blueprint (docs/APP_MODULE.md): the parts of a component.json that say how an app is modified,
// updated, reinstalled, removed and joined to the hubs, beside the parts that already existed (options, install,
// check, needs...). Every field here is optional; the blueprint test (module_test.go) says which apps still owe
// which answers.

import (
	"fmt"
	"sort"
	"strings"
)

// Integration is how this app joins one hub (Home Assistant, Music Assistant), written in the app's own module.
// When the catalog loads it becomes a need on the hub that only this app meets, so the engine, apply, check,
// remove and the links ledger treat it like any other link: {provider.*} is this app, {consumer.*} the hub.
type Integration struct {
	// Provides is the kind of this app's endpoint the hub uses (default: its first provides entry).
	Provides string `json:"provides,omitempty"`
	Why      string `json:"why"`
	Link     []Step `json:"link"`
	Verify   *Step  `json:"verify,omitempty"`
	Undo     []Step `json:"undo,omitempty"`
	// Voice: things a person can say once the link is made ("play The Matrix on the living room TV"), for the
	// voice wizard and the tracker. Only words; the sentences themselves live in the hub (home-assistant/packages).
	Voice []string `json:"voice,omitempty"`
}

// DataFolder is one folder of an app's data and what it holds, so backup, update, reinstall, moving to another
// machine and purge each know what to do with it.
type DataFolder struct {
	Path string `json:"path"` // like a volume line: {data_dir}/jellyfin/config
	// Is: state (settings, accounts, history: backed up, kept), database (a database's live files: dumped, never
	// copied while it runs), cache (rebuilt by the app: not backed up, deleted on purge), user (the person's own
	// files: backed up, never deleted by HEMB).
	Is      string   `json:"is"`
	Service string   `json:"service,omitempty"` // database: the compose service that runs it
	Dump    []string `json:"dump,omitempty"`    // database: the command, run in that service, that writes a dump to stdout
	Why     string   `json:"why,omitempty"`
}

// DataKinds are the values of data[].is.
var DataKinds = map[string]string{
	"state":    "settings, accounts and history: backed up, copied on a move, to the trash on purge",
	"database": "a database's live files: dumped (never copied while it runs), restored from the dump",
	"cache":    "rebuilt by the app: not backed up, left behind on a move, deleted on purge",
	"user":     "the person's own files: backed up, never deleted by HEMB",
}

// Update is how new versions of the app are taken.
type Update struct {
	// Policy: auto (patch versions without asking), ask (the default: HEMB says a new version is out and the person
	// says go), manual (the person applies it; HEMB shows what changed, for apps whose compose files change between
	// versions or whose database upgrades are one-way without care).
	Policy string `json:"policy"`
	// Before: what to do before updating: backup (the data block's backup), stop, or nothing.
	Before string `json:"before,omitempty"`
	// Path: versions an upgrade must stop at on the way.
	Path []UpdateStop `json:"path,omitempty"`
	// Notes: where the release notes are.
	Notes string `json:"notes,omitempty"`
}

// UpdateStop is a version an upgrade has to pass through.
type UpdateStop struct {
	From string `json:"from"` // the versions it applies to, like <10.10.7
	To   string `json:"to"`   // the version to stop at
	Why  string `json:"why"`
}

// UpdatePolicies and UpdateBefore are the values of update.policy and update.before.
var (
	UpdatePolicies = []string{"auto", "ask", "manual"}
	UpdateBefore   = []string{"", "backup", "stop"}
)

// ChangeKinds are the values of an option's change: how a new answer reaches the running app.
var ChangeKinds = map[string]string{
	"":         "recreate (the default)",
	"recreate": "the compose files are written again and the containers recreated",
	"restart":  "the containers are restarted (the files didn't change, the .env did)",
	"steps":    "the module's configure steps put it into the running app; no restart",
	"fixed":    "can't change after the first start: hemb options refuses, and says what to do instead",
}

// FixedOptions are the options of c that can't change once it's installed.
func (c Component) FixedOptions() []string {
	var out []string
	for _, o := range c.Options {
		if o.Change == "fixed" {
			out = append(out, o.Name)
		}
	}
	return out
}

// applyModules folds each app's configure steps into its install steps (they run after them on every apply) and
// turns each app's integrations into needs on the hubs they name. It runs before the connection templates, so a
// hub need that a template also covers is still an error.
func (cat *Catalog) applyModules() error {
	var errs []string
	for ci := range cat.List {
		c := &cat.List[ci]
		if len(c.Configure) > 0 {
			c.Install = append(append([]Step(nil), c.Install...), c.Configure...)
		}
	}
	for _, c := range cat.List {
		hubs := make([]string, 0, len(c.Integrations))
		for h := range c.Integrations {
			hubs = append(hubs, h)
		}
		sort.Strings(hubs)
		for _, h := range hubs {
			in := c.Integrations[h]
			hi, ok := cat.byID[h]
			if !ok || h == c.ID {
				errs = append(errs, fmt.Sprintf("%s: integrations: %q isn't another program in the catalog", c.ID, h))
				continue
			}
			ep, ok := c.integrationEndpoint(in)
			if !ok {
				errs = append(errs, fmt.Sprintf("%s: integrations %s: provides %q isn't one of %s's provides", c.ID, h, in.Provides, c.ID))
				continue
			}
			hub := &cat.List[hi]
			for _, n := range hub.Needs {
				if n.Kind == ep.Kind && n.Protocol == ep.Protocol && (n.From == "" || n.From == c.ID) {
					errs = append(errs, fmt.Sprintf("%s: integrations %s: %s already has a need for %s/%s; one place per connection, so take it out of %s's module", c.ID, h, h, ep.Kind, ep.Protocol, h))
				}
			}
			hub.Needs = append(hub.Needs, Need{Kind: ep.Kind, Protocol: ep.Protocol, Optional: true, Why: in.Why,
				Link: in.Link, Verify: in.Verify, Undo: in.Undo, From: c.ID})
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("modules: %s", strings.Join(errs, "; "))
	}
	return nil
}

// integrationEndpoint is the endpoint of c an integration uses.
func (c Component) integrationEndpoint(in Integration) (Endpoint, bool) {
	for _, e := range c.Provides {
		if in.Provides == "" || e.Kind == in.Provides {
			return e, true
		}
	}
	return Endpoint{}, false
}

// validateModules checks the blueprint fields of every component.
func (cat *Catalog) validateModules() []error {
	var errs []error
	for _, c := range cat.List {
		bad := func(format string, a ...any) {
			errs = append(errs, fmt.Errorf("%s: %s", c.ID, fmt.Sprintf(format, a...)))
		}
		for h, in := range c.Integrations {
			if in.Why == "" || len(in.Link) == 0 {
				bad("integrations %s: why and link are required", h)
			}
		}
		if len(c.Configure) > 0 && !installs(c) {
			bad("configure: only for apps HEMB installs (it runs after the install steps)")
		}
		for _, o := range c.Options {
			if _, ok := ChangeKinds[o.Change]; !ok {
				bad("option %s: change must be recreate, restart, steps or fixed, not %q", o.Name, o.Change)
			}
		}
		for i, d := range c.Data {
			where := fmt.Sprintf("data[%d]", i)
			if DataKinds[d.Is] == "" {
				bad("%s: is must be state, database, cache or user, not %q", where, d.Is)
			}
			if !strings.HasPrefix(d.Path, "{") && !strings.HasPrefix(d.Path, "/") {
				bad("%s: path must start with a folder variable ({data_dir}/%s/...) or /", where, c.ID)
			}
			if (d.Is == "database") != (len(d.Dump) > 0 && d.Service != "") {
				bad("%s: a database needs service and dump (how to dump it while it runs); only a database has them", where)
			}
		}
		if u := c.Update; u != nil {
			if !contains(UpdatePolicies, u.Policy) {
				bad("update: policy must be auto, ask or manual, not %q", u.Policy)
			}
			if !contains(UpdateBefore, u.Before) {
				bad("update: before must be backup, stop or left out, not %q", u.Before)
			}
			for i, p := range u.Path {
				if p.From == "" || p.To == "" || p.Why == "" {
					bad("update: path[%d] needs from, to and why", i)
				}
			}
		}
		if (c.Update != nil || len(c.Data) > 0 || len(c.Remove) > 0) && !installs(c) {
			bad("update, data and remove are for apps HEMB installs")
		}
	}
	return errs
}

// BlueprintGaps lists the blueprint questions c doesn't answer yet (docs/APP_MODULE.md section 3), in plain words.
// Empty: the module is complete.
func (cat *Catalog) BlueprintGaps(c Component) []string {
	var gaps []string
	if installs(c) {
		if c.Data == nil { // "data": [] says it keeps nothing
			gaps = append(gaps, "data: which folders hold what (state, database, cache, user)")
		}
		if c.Update == nil {
			gaps = append(gaps, "update: its update policy")
		}
		for i, s := range c.Install {
			if s.Verb == "http" && s.Method != "" && s.Method != "GET" && s.Unless == nil && s.Already == 0 && s.When == "" {
				gaps = append(gaps, fmt.Sprintf("install[%d]: a first-run call without unless or already, so a reinstall would run it twice", i))
			}
		}
	}
	// Its links into the hubs belong in its own module: a hub need that only c can meet, written in the hub.
	// (Another app using it, like Jellyseerr using Jellyfin, keeps that need in its own module: it's the consumer.)
	for _, h := range cat.List {
		if h.ID == c.ID || h.Tier != "hub" {
			continue
		}
		for _, n := range h.Needs {
			if n.From != "" || n.Template != "" || len(n.Link) == 0 {
				continue
			}
			ps := cat.Providers(n.Kind, n.Protocol)
			if len(ps) == 1 && ps[0].ID == c.ID {
				gaps = append(gaps, fmt.Sprintf("integrations: its %s link (%s/%s) is still written in %s's module", h.Name, n.Kind, n.Protocol, h.ID))
			}
		}
	}
	return gaps
}
