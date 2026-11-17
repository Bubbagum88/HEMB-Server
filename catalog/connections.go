package catalog

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
)

// Connection is a connection template: how one type of connection is made, checked and taken down, written once
// for every pair of programs it fits, instead of once per pair. "An *arr app uses a download client" is one
// template; Sonarr, Radarr and Lidarr with qBittorrent, Transmission, Deluge, SABnzbd and NZBGet are fifteen
// routes it covers.
//
// A template only ever describes how HEMB sets the two programs up to talk to each other directly, through their
// own APIs and Home Assistant's integrations, and how it checks that they still do. HEMB never sits between them:
// once a link is made, the programs talk without HEMB, and keep working if HEMB is stopped.
//
// A template applies to a component's need when the need has no link steps of its own, the need's kind (and
// protocol, if the template lists protocols) match, and the consumer matches the template's consumer selector.
// When the catalog loads, the template's steps are copied into each need it applies to, with {param.*} and
// {consumer.*} filled in, so the engine, apply and check see ordinary link, verify and undo steps.
type Connection struct {
	ID       string          `json:"id"`   // = the file name without .json
	Name     string          `json:"name"` // what the connection is, in plain words
	What     string          `json:"what"` // what the person gets from it
	Consumer Selector        `json:"consumer"`
	Need     NeedSelector    `json:"need"`
	Params   map[string]Vals `json:"params,omitempty"` // "*", a need protocol or a consumer id -> {param.name} values
	Connect  []Step          `json:"connect"`          // make the link (idempotent: check first, change only what differs)
	Verify   *Step           `json:"verify,omitempty"` // is the link in place? (lightweight: one call, no changes)
	Undo     []Step          `json:"undo,omitempty"`   // take the link down
	Notes    string          `json:"notes,omitempty"`
}

// Vals are a template's parameter values for one key.
type Vals map[string]string

// Selector picks the consumers a template applies to. Every field that's set must match.
type Selector struct {
	Tier     string   `json:"tier,omitempty"`
	Category string   `json:"category,omitempty"`
	Protocol string   `json:"protocol,omitempty"` // the consumer provides something over this protocol (arr)
	IDs      []string `json:"ids,omitempty"`
}

// NeedSelector picks the needs a template applies to.
type NeedSelector struct {
	Kind      string   `json:"kind"`
	Protocols []string `json:"protocols,omitempty"` // empty: any protocol of that kind
}

// Matches says whether the template applies to consumer c's need n.
func (t Connection) Matches(c Component, n Need) bool {
	if n.Kind != t.Need.Kind || (len(t.Need.Protocols) > 0 && !contains(t.Need.Protocols, n.Protocol)) {
		return false
	}
	sel := t.Consumer
	if sel.Tier != "" && sel.Tier != c.Tier {
		return false
	}
	if sel.Category != "" && sel.Category != c.Category {
		return false
	}
	if len(sel.IDs) > 0 && !contains(sel.IDs, c.ID) {
		return false
	}
	if sel.Protocol != "" {
		found := false
		for _, e := range c.Provides {
			found = found || e.Protocol == sel.Protocol
		}
		if !found {
			return false
		}
	}
	return true
}

// Connection returns a template by id.
func (cat *Catalog) Connection(id string) (Connection, bool) {
	for _, t := range cat.Connections {
		if t.ID == id {
			return t, true
		}
	}
	return Connection{}, false
}

func loadConnections(fsys fs.FS) ([]Connection, error) {
	entries, err := fs.ReadDir(fsys, "connections")
	if err != nil {
		return nil, err
	}
	var out []Connection
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		file := path.Join("connections", e.Name())
		b, err := fs.ReadFile(fsys, file)
		if err != nil {
			return nil, err
		}
		var t Connection
		dec := json.NewDecoder(strings.NewReader(string(b)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&t); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if t.ID != strings.TrimSuffix(e.Name(), ".json") {
			return nil, fmt.Errorf("%s: id %q must match its file name", file, t.ID)
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// applyConnections copies each template's steps into the needs it applies to. A need that spells out its own
// link steps keeps them, but may not also match a template (one way of doing a connection, not two), and a need
// may match only one template.
func (cat *Catalog) applyConnections() error {
	var errs []string
	for ci := range cat.List {
		c := &cat.List[ci]
		for ni := range c.Needs {
			n := &c.Needs[ni]
			var matched []Connection
			for _, t := range cat.Connections {
				if t.Matches(*c, *n) {
					matched = append(matched, t)
				}
			}
			switch {
			case len(matched) == 0:
				continue
			case len(matched) > 1:
				errs = append(errs, fmt.Sprintf("%s needs %s/%s: matches templates %s and %s; narrow one of them", c.ID, n.Kind, n.Protocol, matched[0].ID, matched[1].ID))
				continue
			case len(n.Link) > 0 || n.Verify != nil || len(n.Undo) > 0:
				errs = append(errs, fmt.Sprintf("%s needs %s/%s: has its own steps but template %s covers it; remove link, verify and undo from the need", c.ID, n.Kind, n.Protocol, matched[0].ID))
				continue
			}
			t := matched[0]
			fill, err := t.filler(*c, *n)
			if err != nil {
				errs = append(errs, err.Error())
				continue
			}
			n.Template = t.ID
			n.Link = fillSteps(t.Connect, fill)
			n.Undo = fillSteps(t.Undo, fill)
			if t.Verify != nil {
				v := fillStep(*t.Verify, fill)
				n.Verify = &v
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("connection templates: %s", strings.Join(errs, "; "))
	}
	return nil
}

var paramRef = regexp.MustCompile(`\{(param|consumer)\.[a-z_]+\}`)

// filler returns the replacer for one consumer and need: {param.x} from the template's params ("*", then the
// need's protocol, then the consumer's id, later ones winning), {consumer.id} and {consumer.name}. Every
// {param.x} the template uses must have a value for every need it applies to.
func (t Connection) filler(c Component, n Need) (*strings.Replacer, error) {
	vals := map[string]string{}
	for _, key := range []string{"*", n.Protocol, c.ID} {
		for k, v := range t.Params[key] {
			vals[k] = v
		}
	}
	pairs := []string{"{consumer.id}", jsonText(c.ID), "{consumer.name}", jsonText(c.Name)}
	for k, v := range vals {
		pairs = append(pairs, "{param."+k+"}", jsonText(v))
	}
	r := strings.NewReplacer(pairs...)
	var steps []Step
	steps = append(steps, t.Connect...)
	steps = append(steps, t.Undo...)
	if t.Verify != nil {
		steps = append(steps, *t.Verify)
	}
	b, _ := json.Marshal(steps)
	if left := paramRef.FindAllString(r.Replace(string(b)), -1); len(left) > 0 {
		return nil, fmt.Errorf("template %s for %s needs %s/%s: no value for %s (add it to params under \"*\", %q or %q)",
			t.ID, c.ID, n.Kind, n.Protocol, strings.Join(left, ", "), n.Protocol, c.ID)
	}
	return r, nil
}

// jsonText is v as it sits inside a JSON string, so a value with quotes can't break the step it fills.
func jsonText(v string) string {
	b, _ := json.Marshal(v)
	return string(b[1 : len(b)-1])
}

func fillSteps(steps []Step, r *strings.Replacer) []Step {
	if steps == nil {
		return nil
	}
	out := make([]Step, len(steps))
	for i, s := range steps {
		out[i] = fillStep(s, r)
	}
	return out
}

// fillStep fills every text field of a step at once, by way of its JSON, so a field added to Step later is
// covered without touching this.
func fillStep(s Step, r *strings.Replacer) Step {
	b, _ := json.Marshal(s)
	var out Step
	if err := json.Unmarshal([]byte(r.Replace(string(b))), &out); err != nil {
		return s
	}
	return out
}

// validateConnections checks the templates themselves: plain words for people, a selector that says something,
// steps with known verbs, and a template that applies to at least one need in the catalog (a template nothing
// uses is dead weight).
func (cat *Catalog) validateConnections() []error {
	var errs []error
	used := map[string]int{}
	for _, c := range cat.List {
		for _, n := range c.Needs {
			if n.Template != "" {
				used[n.Template]++
			}
		}
	}
	for _, t := range cat.Connections {
		bad := func(format string, a ...any) {
			errs = append(errs, fmt.Errorf("connection %s: %s", t.ID, fmt.Sprintf(format, a...)))
		}
		if t.Name == "" || t.What == "" {
			bad("name and what are required")
		}
		if t.Need.Kind == "" {
			bad("need.kind is required")
		}
		sel := t.Consumer
		if sel.Tier == "" && sel.Category == "" && sel.Protocol == "" && len(sel.IDs) == 0 {
			bad("consumer: give at least one of tier, category, protocol or ids")
		}
		if sel.Tier != "" && Tiers[sel.Tier] == "" {
			bad("consumer: unknown tier %q", sel.Tier)
		}
		if sel.Category != "" && !Categories[sel.Category] {
			bad("consumer: unknown category %q", sel.Category)
		}
		if len(t.Connect) == 0 {
			bad("connect: no steps")
		}
		if used[t.ID] == 0 {
			bad("applies to no need in the catalog")
		}
		if linkAutomated(t.Connect) && !hasHAIntegration(t.Connect) && !SelfChecking(t.Connect) {
			if t.Verify == nil {
				bad("connect is automatic, so it needs verify (how check tells the link is still in place)")
			}
			if len(t.Undo) == 0 {
				bad("connect is automatic, so it needs undo (how remove takes the link down)")
			}
		}
	}
	return errs
}

// linkAutomated says whether HEMB carries out any of the steps itself (anything but manual).
func linkAutomated(steps []Step) bool {
	for _, s := range steps {
		if s.Verb != "manual" {
			return true
		}
	}
	return false
}

// hasHAIntegration: a link made through a Home Assistant integration is taken down by removing that config
// entry, which HEMB can do for any integration, so it needs no undo steps of its own.
func hasHAIntegration(steps []Step) bool {
	for _, s := range steps {
		if s.Verb == "ha-integration" {
			return true
		}
	}
	return false
}
