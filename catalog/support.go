package catalog

import (
	"fmt"
	"sort"
	"strings"
)

// Support is how fully HEMB handles one program, read from its manifest: eight areas, each a level from 0 to 3.
// docs/APP_SUPPORT.md is generated from this (go test ./catalog -run TestSupportDoc -update), and the test fails
// when a manifest changes and the document doesn't, so the tracker can't drift from what the catalog does.
type Support struct {
	Setup        Level
	Settings     Level
	API          Level
	Removal      Level // Applies false: HEMB didn't install it, so there's nothing of HEMB's to remove
	Integration  Level
	Modify       Level // the module blueprint (docs/APP_MODULE.md): how changes reach the running app
	Update       Level // how it takes new versions
	Reinstall    Level // whether installing it again (or on another machine) keeps it as it was
	Routes       int   // connections to other programs, as either side
	AutoRoutes   int   // of those, ones HEMB makes itself
	ManualRoutes int   // ones the person makes by hand, following HEMB's instructions
}

// Level is one area's score and a few words on why.
type Level struct {
	N       int
	Applies bool
	Detail  string
}

func (l Level) cell() string {
	if !l.Applies {
		return "n/a"
	}
	if l.Detail == "" {
		return fmt.Sprint(l.N)
	}
	return fmt.Sprintf("%d · %s", l.N, l.Detail)
}

// SupportMax is the top level in every area.
const SupportMax = 3

// autoVerbs are the link verbs HEMB carries out itself (manual is the person's job).
var autoVerbs = map[string]bool{"http": true, "ha-integration": true, "ha-expose": true, "ha-address": true, "run": true, "template": true, "api-ensure": true}

func installs(c Component) bool {
	for _, s := range c.Install {
		if s.Verb == "install" {
			return true
		}
	}
	return false
}

// route is one connection: consumer's need met by provider.
type route struct {
	consumer, provider string
	need               Need
}

func (cat *Catalog) routes() []route {
	var out []route
	for _, c := range cat.List {
		for _, n := range c.Needs {
			for _, p := range cat.Providers(n.Kind, n.Protocol) {
				if p.ID != c.ID && (n.From == "" || p.ID == n.From) {
					out = append(out, route{c.ID, p.ID, n})
				}
			}
		}
	}
	return out
}

// linkKind says whether a route is made by HEMB ("auto"), by the person ("manual"), or has no link steps at all
// ("none": the two find each other, e.g. HA discovering a device, or nothing is written down yet).
func linkKind(n Need) string {
	if len(n.Link) == 0 {
		return "none"
	}
	for _, s := range n.Link {
		if !autoVerbs[s.Verb] {
			return "manual"
		}
	}
	return "auto"
}

// Support works out every component's levels.
func (cat *Catalog) Support() map[string]Support {
	routes := cat.routes()
	out := map[string]Support{}
	for _, c := range cat.List {
		var s Support
		s.Setup = setupLevel(c)
		onProvider := false // links other programs make inside this one, through its API (Prowlarr's apps)
		for _, r := range routes {
			if r.provider == c.ID {
				for _, st := range r.need.Link {
					onProvider = onProvider || (st.Verb == "api-ensure" && st.On == "provider")
				}
			}
		}
		s.Settings = settingsLevel(c, onProvider)
		s.API = apiLevel(c)

		haLinks := 0
		for _, r := range routes {
			if r.consumer != c.ID && r.provider != c.ID {
				continue
			}
			s.Routes++
			switch linkKind(r.need) {
			case "auto":
				s.AutoRoutes++
				if r.provider == c.ID {
					for _, st := range r.need.Link {
						if st.Verb == "ha-integration" {
							haLinks++
							break
						}
					}
				}
			case "manual":
				s.ManualRoutes++
			}
		}
		s.Integration = integrationLevel(s)
		s.Removal = removalLevel(c, haLinks)
		s.Modify, s.Update, s.Reinstall = modifyLevel(c), updateLevel(c), reinstallLevel(c)
		out[c.ID] = s
	}
	return out
}

// Setup: 0 HEMB doesn't install it (connects only, maybe with instructions), 1 installs it and the person does
// the first run in the program, 2 installs it with a starting config but some first-run steps are still the
// person's, 3 installs it ready to use.
func setupLevel(c Component) Level {
	if !installs(c) {
		if len(c.Install) > 0 {
			return Level{0, true, "connect only; install steps written out"}
		}
		return Level{0, true, "connect only"}
	}
	manual, seeded := 0, false
	for _, s := range c.Install {
		switch {
		case s.Verb == "manual" && s.When == "":
			manual++
		case s.Verb == "template":
			seeded = true
		}
	}
	switch {
	case manual == 0:
		return Level{3, true, "ready to use"}
	case seeded:
		return Level{2, true, "starting config; first run by hand"}
	default:
		return Level{1, true, "first run by hand"}
	}
}

// Settings (features and interface): 0 nothing known, 1 HEMB knows where its settings are, 2 HEMB can change
// install choices itself (hemb options) or walks the person through settings (help topics), 3 HEMB changes
// settings in the running program through its API.
func settingsLevel(c Component, onProvider bool) Level {
	var bits []string
	if n := len(c.Options); n > 0 {
		bits = append(bits, plural(n, "option"))
	}
	if n := len(c.Help); n > 0 {
		bits = append(bits, plural(n, "help topic"))
	}
	// HEMB changing the running program itself: an http or api-ensure step in its install, link steps that call
	// its API (Home Assistant's config flows, which HEMB starts for every integration it adds; api-ensure on the
	// consumer), or links other programs make inside it.
	apiChange := onProvider
	for _, s := range c.Install {
		apiChange = apiChange || s.Verb == "http" || s.Verb == "api-ensure"
	}
	for _, n := range c.Needs {
		for _, s := range n.Link {
			apiChange = apiChange || s.Verb == "http" || s.Verb == "ha-integration" || s.Verb == "ha-expose" || s.Verb == "ha-address" || (s.Verb == "api-ensure" && s.On != "provider")
		}
	}
	switch {
	case apiChange:
		return Level{3, true, strings.Join(append(bits, "API"), ", ")}
	case len(bits) > 0:
		return Level{2, true, strings.Join(bits, ", ")}
	case c.Settings.URL != "" || c.Settings.Note != "":
		return Level{1, true, "settings page"}
	}
	return Level{0, true, ""}
}

// signsInOtherwise lists programs HEMB signs in to some way other than a manifest login, and how.
var signsInOtherwise = map[string]string{
	"home-assistant": "signs in (long-lived token in hemb.json)",
}

// API (backend access): 0 nothing, 1 HEMB checks it's up, 2 HEMB recognizes it on the network (scan, adopting
// existing setups), 3 HEMB can sign in to its API (hemb login), or its protocol has no login to need
// (Wyoming, ESPHome: the check speaks the real protocol).
func apiLevel(c Component) Level {
	if how, ok := signsInOtherwise[c.ID]; ok {
		return Level{3, true, how}
	}
	switch {
	case c.Login != nil:
		return Level{3, true, "signs in (" + c.Login.Header + ")"}
	case c.Check != nil && noLoginProtocol(c):
		return Level{3, true, "own protocol, no login"}
	case c.Identify != nil && c.Identify.Probe != "tcp":
		return Level{2, true, "recognized by scan"}
	case c.Check != nil:
		return Level{1, true, "up check"}
	}
	return Level{0, true, ""}
}

// noLoginProtocol: everything it offers is over a protocol without logins.
func noLoginProtocol(c Component) bool {
	if len(c.Provides) == 0 {
		return false
	}
	for _, e := range c.Provides {
		if e.Protocol != "wyoming" && e.Protocol != "esphome" {
			return false
		}
	}
	return true
}

// Removal (takedown and cleanup): 1 the person can stop HEMB's Compose project (hemb-<id>) by hand, 2 HEMB
// removes it and keeps the data, 3 HEMB removes it, its links in other programs, and asks about the data.
// There is no remove command yet, so every installed program is at 1; Detail lists what stays behind.
func removalLevel(c Component, haLinks int) Level {
	if !installs(c) {
		return Level{}
	}
	var left []string
	for _, s := range c.Install {
		if s.Verb == "template" {
			left = append(left, "config file")
			break
		}
	}
	if haLinks > 0 {
		left = append(left, plural(haLinks, "HA entry"))
	}
	d := "by hand"
	if len(left) > 0 {
		d += "; leaves " + strings.Join(left, ", ")
	}
	return Level{1, true, d}
}

// Modify: 0 nothing HEMB can change, 1 install options that HEMB applies by recreating the app, 2 the options
// say how each change lands (change) or HEMB changes the login through the API, 3 configure steps keep settings
// right inside the running app on every apply.
func modifyLevel(c Component) Level {
	if !installs(c) {
		return Level{}
	}
	declared := c.Account != nil && len(c.Account.Change) > 0
	for _, o := range c.Options {
		declared = declared || o.Change != ""
	}
	switch {
	case len(c.Configure) > 0:
		return Level{3, true, plural(len(c.Configure), "configure step")}
	case declared:
		return Level{2, true, "how changes land"}
	case len(c.Options) > 0:
		return Level{1, true, "options re-applied"}
	}
	return Level{0, true, "nothing to change"}
}

// Update: 0 no update policy, 1 a policy, 2 a policy and what to do first (backup, stop) or a manual policy with
// its release notes, 3 that and its data described, so a backup before the update knows what to keep.
func updateLevel(c Component) Level {
	if !installs(c) {
		return Level{}
	}
	u := c.Update
	switch {
	case u == nil:
		return Level{0, true, "no policy"}
	case c.Data != nil && len(c.Data) == 0:
		return Level{3, true, u.Policy + ", keeps nothing"}
	case u.Before == "" && !(u.Policy == "manual" && u.Notes != ""):
		return Level{1, true, u.Policy}
	case c.Data == nil:
		return Level{2, true, u.Policy}
	}
	return Level{3, true, u.Policy + ", data known"}
}

// Reinstall: 1 a first-run call would run twice, 2 safe to run again but its data isn't described (so it can't
// be moved or restored), 3 safe to run again and its data described.
func reinstallLevel(c Component) Level {
	if !installs(c) {
		return Level{}
	}
	for _, s := range c.Install {
		if s.Verb == "http" && s.Method != "" && s.Method != "GET" && s.Unless == nil && s.Already == 0 && s.When == "" {
			return Level{1, true, "a first-run call runs twice"}
		}
	}
	if c.Data == nil {
		return Level{2, true, "data not described"}
	}
	if len(c.Data) == 0 {
		return Level{3, true, "keeps nothing"}
	}
	return Level{3, true, "data known"}
}

// Integration: 0 no connections, 1 connections exist but the person makes them, 2 HEMB makes some, 3 HEMB
// makes all of them.
func integrationLevel(s Support) Level {
	if s.Routes == 0 {
		return Level{0, true, "none"}
	}
	d := fmt.Sprintf("%d of %d auto", s.AutoRoutes, s.Routes)
	switch {
	case s.AutoRoutes == s.Routes:
		return Level{3, true, d}
	case s.AutoRoutes > 0:
		return Level{2, true, d}
	}
	return Level{1, true, d}
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	if strings.HasSuffix(word, "y") {
		return fmt.Sprintf("%d %sies", n, strings.TrimSuffix(word, "y"))
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// levels are the areas in the order the tracker shows them.
func (s Support) levels() []Level {
	return []Level{s.Setup, s.Settings, s.API, s.Removal, s.Integration, s.Modify, s.Update, s.Reinstall}
}

func (s Support) score() (got, max int) {
	for _, l := range s.levels() {
		if l.Applies {
			got += l.N
			max += SupportMax
		}
	}
	return got, max
}

// SupportMarkdown is the generated part of docs/APP_SUPPORT.md: totals, the per-program table, and the lists
// of the most common gaps.
func (cat *Catalog) SupportMarkdown() string {
	sup := cat.Support()
	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }

	installed, auto, manual, routes := 0, 0, 0, 0
	areas := []string{"Setup", "Settings", "API", "Removal", "Integration", "Modify", "Update", "Reinstall"}
	counts := map[string]*[SupportMax + 1]int{}
	for _, a := range areas {
		counts[a] = &[SupportMax + 1]int{}
	}
	for _, c := range cat.List {
		s := sup[c.ID]
		if installs(c) {
			installed++
		}
		for i, l := range s.levels() {
			if l.Applies {
				counts[areas[i]][l.N]++
			}
		}
	}
	for _, r := range cat.routes() {
		routes++
		switch linkKind(r.need) {
		case "auto":
			auto++
		case "manual":
			manual++
		}
	}

	p("%d programs in the catalog, %d of them installed by HEMB. %d connections between programs: %d made by HEMB, %d by hand, %d with no link steps.\n\n",
		len(cat.List), installed, routes, auto, manual, routes-auto-manual)
	p("| Area | Level 0 | Level 1 | Level 2 | Level 3 |\n|---|---|---|---|---|\n")
	for _, a := range areas {
		n := counts[a]
		p("| %s | %d | %d | %d | %d |\n", a, n[0], n[1], n[2], n[3])
	}

	tierRank := map[string]int{}
	for i, t := range TierOrder {
		tierRank[t] = i
	}
	list := append([]Component(nil), cat.List...)
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Tier != list[j].Tier {
			return tierRank[list[i].Tier] < tierRank[list[j].Tier]
		}
		if list[i].Category != list[j].Category {
			return list[i].Category < list[j].Category
		}
		return list[i].ID < list[j].ID
	})
	p("\n## Every program, by tier\n")
	for _, tier := range TierOrder {
		var rows []Component
		for _, c := range list {
			if c.Tier == tier {
				rows = append(rows, c)
			}
		}
		p("\n### %s%s\n\n%s%s.", strings.ToUpper(tier[:1]), tier[1:], strings.ToUpper(Tiers[tier][:1]), Tiers[tier][1:])
		if len(rows) == 0 {
			p(" None in the catalog yet.\n")
			continue
		}
		p("\n\n| Program | Category | Setup | Settings | API | Removal | Integration | Modify | Update | Reinstall | Score |\n|---|---|---|---|---|---|---|---|---|---|---|\n")
		for _, c := range rows {
			s := sup[c.ID]
			got, max := s.score()
			p("| %s (`%s`) | %s |", c.Name, c.ID, c.Category)
			for _, l := range s.levels() {
				p(" %s |", l.cell())
			}
			p(" %d/%d |\n", got, max)
		}
	}

	p("\n## Connection templates\n\n")
	p("One template per type of connection (catalog/connections/), covering every pair of programs it fits. ")
	p("Connections not listed here are written out in the consumer's own manifest.\n\n")
	p("| Template | Consumer → provider | Routes | Made by |\n|---|---|---|---|\n")
	for _, t := range cat.Connections {
		n, pairs := 0, map[string]bool{}
		made := "hand"
		for _, r := range cat.routes() {
			if r.need.Template != t.ID {
				continue
			}
			n++
			c, _ := cat.Get(r.consumer)
			pr, _ := cat.Get(r.provider)
			pairs[c.Tier+" → "+pr.Tier] = true
			if linkKind(r.need) == "auto" {
				made = "HEMB"
			}
		}
		var tiers []string
		for k := range pairs {
			tiers = append(tiers, k)
		}
		sort.Strings(tiers)
		p("| %s (`%s`) | %s | %d | %s |\n", t.Name, t.ID, strings.Join(tiers, ", "), n, made)
	}

	p("\n## Worklist order\n\n")
	p("Programs that most others depend on come first (connections, either side), then the lowest score. ")
	p("This is the computed order; the hand-written order above it wins where they differ.\n\n")
	order := append([]Component(nil), list...)
	sort.SliceStable(order, func(i, j int) bool {
		si, sj := sup[order[i].ID], sup[order[j].ID]
		if si.Routes != sj.Routes {
			return si.Routes > sj.Routes
		}
		gi, mi := si.score()
		gj, mj := sj.score()
		return gi*mj < gj*mi // lower share of the maximum first
	})
	for i, c := range order {
		s := sup[c.ID]
		got, max := s.score()
		p("%d. [%s](#%s): %d/%d, %s\n", i+1, c.Name, c.ID, got, max, plural(s.Routes, "connection"))
	}

	p("\n## Per program: gaps and variations\n\n")
	p("Each program's gaps (what stands between it and level 3 in each area) and the ways it can be set up. ")
	p("Variations are the same four for every program: installed by HEMB in Docker (with its hardware and ")
	p("add-on choices), an existing Compose stack HEMB adopts, an existing install somewhere else (another ")
	p("machine, a NAS, a native install) that HEMB connects to by address, and a native install by HEMB, ")
	p("which no program has yet.\n")
	for _, c := range list {
		p("\n### %s\n\n", c.Name)
		p("<a id=\"%s\"></a>`%s` · %s · %s · %s\n\n", c.ID, c.ID, c.Tier, c.Category, c.What)
		gaps := cat.gaps(c, sup[c.ID])
		if len(gaps) == 0 {
			p("Gaps: none.\n")
		} else {
			p("Gaps:\n")
			for _, g := range gaps {
				p("- %s\n", g)
			}
		}
		p("\nVariations:\n")
		for _, v := range variations(c) {
			p("- %s\n", v)
		}
	}
	return b.String()
}

// gaps lists, in plain words, what keeps each area of c below level 3.
func (cat *Catalog) gaps(c Component, s Support) []string {
	var out []string
	switch s.Setup.N {
	case 0:
		out = append(out, "Setup: HEMB doesn't install it; it only connects to one that's running.")
	case 1, 2:
		for _, st := range c.Install {
			if st.Verb == "manual" && st.When == "" {
				out = append(out, "Setup: first run by hand: \""+firstSentence(st.Text)+"\"")
			}
		}
	}
	switch s.Settings.N {
	case 0, 1:
		out = append(out, "Settings: no install options or help topics yet.")
	case 2:
		out = append(out, "Settings: HEMB doesn't change settings in the running program yet.")
	}
	if s.API.N < 3 {
		if hasHTTP(c) {
			out = append(out, "API: no login in the manifest, so HEMB can't call its API.")
		} else {
			out = append(out, "API: HEMB checks it but can't sign in.")
		}
	}
	if s.Removal.Applies {
		out = append(out, "Removal: "+s.Removal.Detail+" (no remove command yet).")
	}
	for _, r := range cat.routes() {
		if r.consumer != c.ID && r.provider != c.ID {
			continue
		}
		k := linkKind(r.need)
		if k == "auto" {
			continue
		}
		other, dir := r.provider, "uses"
		if r.provider == c.ID {
			other, dir = r.consumer, "used by"
		}
		what := "connection made by hand"
		if k == "none" {
			what = "no link steps written"
		}
		out = append(out, fmt.Sprintf("Integration: %s `%s` (%s/%s): %s.", dir, other, r.need.Kind, r.need.Protocol, what))
	}
	for _, g := range cat.BlueprintGaps(c) {
		out = append(out, "Module: "+g+".")
	}
	return out
}

func variations(c Component) []string {
	var out []string
	if installs(c) {
		v := "Docker, installed by HEMB: yes"
		var choices []string
		for _, o := range c.Options {
			if len(o.Overlay) > 0 {
				vals := make([]string, 0, len(o.Overlay))
				for val := range o.Overlay {
					vals = append(vals, val)
				}
				sort.Strings(vals)
				choices = append(choices, o.Name+" ("+strings.Join(vals, ", ")+")")
			}
		}
		if len(choices) > 0 {
			v += "; extra compose files for " + strings.Join(choices, ", ")
		}
		out = append(out, v+".")
		out = append(out, "Existing Compose stack (hemb stacks): yes, recognized by its image.")
	} else {
		out = append(out, "Docker, installed by HEMB: no.")
		out = append(out, "Existing Compose stack (hemb stacks): no, the catalog has no image for it.")
	}
	elsewhere := "Existing install elsewhere (by address): HEMB checks it"
	if c.Identify != nil {
		elsewhere += " and scan recognizes it"
	}
	if c.Login != nil {
		elsewhere += "; hemb login lets HEMB sign in"
	} else if _, ok := signsInOtherwise[c.ID]; ok {
		elsewhere += "; HEMB signs in with its token"
	}
	out = append(out, elsewhere+".")
	out = append(out, "Native install by HEMB: no.")
	return out
}

func firstSentence(s string) string {
	if i := strings.Index(s, ". "); i > 0 {
		return s[:i+1]
	}
	return s
}

func hasHTTP(c Component) bool {
	for _, e := range c.Provides {
		if e.Protocol != "wyoming" && e.Protocol != "mqtt" && e.Protocol != "esphome" && e.Protocol != "tcp" {
			return true
		}
	}
	return false
}
