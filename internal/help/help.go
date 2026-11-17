// Package help builds the "how do I…" guide for one home: the catalog's help topics, answered by the
// programs that are actually in this home, with their real addresses filled in, plus what could be added
// when nothing in the home does the job yet. The knowledge itself is catalog data (help/topics.json and
// each component's help entries); this package only selects and fills it in.
package help

import (
	"path/filepath"
	"sort"
	"strings"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/engine"
)

// Guide is the help for one home.
type Guide struct {
	Topics []Topic `json:"topics"`
	Apps   []App   `json:"apps"` // where each program in the home runs and where its settings are
}

// Topic is a catalog topic with this home's answers.
type Topic struct {
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	Area     string     `json:"area"`
	Intro    string     `json:"intro,omitempty"`
	Words    []string   `json:"words,omitempty"`
	Answers  []Answer   `json:"answers"`             // from programs in this home
	InHome   []Provider `json:"in_home,omitempty"`   // which program in this home does each kind the topic is about
	CouldAdd []string   `json:"could_add,omitempty"` // catalog programs that could, when the home has none
}

// Answer is one program's answer to a topic.
type Answer struct {
	App     string   `json:"app"`
	AppName string   `json:"app_name"`
	Host    string   `json:"host"`
	Where   string   `json:"where,omitempty"`
	URL     string   `json:"url,omitempty"`
	Steps   []string `json:"steps,omitempty"`
	Option  *Option  `json:"option,omitempty"`
}

// Option is an install option HEMB can change for this program, with its current value.
type Option struct {
	Name    string   `json:"name"`
	Label   string   `json:"label"`
	Type    string   `json:"type"`
	Help    string   `json:"help,omitempty"`
	Choices []string `json:"choices,omitempty"`
	Value   string   `json:"value"`
	Default string   `json:"default"`
	// Changeable: HEMB installed this program on this machine, so changing the option and applying it
	// takes effect. Otherwise Command still says how, on the machine that runs it.
	Changeable bool   `json:"changeable"`
	Command    string `json:"command"`
}

// Provider says which program in the home provides a kind.
type Provider struct {
	Kind    string `json:"kind"`
	App     string `json:"app"`
	AppName string `json:"app_name"`
	Host    string `json:"host"`
}

// App is where one program in the home lives.
type App struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Category     string `json:"category"`
	Host         string `json:"host"`
	Local        bool   `json:"local"`
	InstalledBy  string `json:"installed_by"` // "hemb" or "you" (HEMB connects to it)
	SettingsURL  string `json:"settings_url,omitempty"`
	SettingsNote string `json:"settings_note,omitempty"`
	Compose      string `json:"compose,omitempty"` // the compose file HEMB wrote, for programs it installed
}

// Build makes the guide for the home in the plan. A nil plan (not set up yet) still lists every topic,
// with what could be added.
func Build(p *engine.Plan, cat *catalog.Catalog) Guide {
	var nodes []*engine.Node
	if p != nil {
		nodes = p.Nodes
	}
	g := Guide{Topics: []Topic{}, Apps: []App{}}
	for _, n := range nodes {
		c := n.Component
		v := vars(p, n)
		a := App{ID: c.ID, Name: c.Name, Category: c.Category, Host: n.Host, Local: n.Instance.Local(), InstalledBy: "you",
			SettingsURL: link(c.Settings.URL, v), SettingsNote: engine.Expand(c.Settings.Note, v)}
		if n.Instance.Install {
			a.InstalledBy = "hemb"
			if p.Cfg.StackDir != "" {
				a.Compose = filepath.Join(p.Cfg.StackDir, c.ID, "compose.yaml")
			}
		}
		g.Apps = append(g.Apps, a)
	}
	for _, t := range cat.Topics {
		ht := Topic{ID: t.ID, Title: t.Title, Area: t.Area, Intro: t.Intro, Words: t.Words, Answers: []Answer{}}
		for _, n := range nodes {
			c := n.Component
			v := vars(p, n)
			for _, h := range c.Help {
				if h.Topic != t.ID {
					continue
				}
				u := h.URL
				if u == "" {
					u = c.Settings.URL
				}
				ans := Answer{App: c.ID, AppName: c.Name, Host: n.Host, Where: engine.Expand(h.Where, v), URL: link(u, v)}
				for _, s := range h.Steps {
					ans.Steps = append(ans.Steps, engine.Expand(s, v))
				}
				if h.Option != "" {
					ans.Option = option(p, n, h.Option, v)
				}
				ht.Answers = append(ht.Answers, ans)
			}
		}
		for _, k := range t.Kinds {
			found := false
			for _, n := range nodes {
				for _, e := range n.Component.Provides {
					if e.Kind == k {
						ht.InHome = append(ht.InHome, Provider{Kind: k, App: n.Component.ID, AppName: n.Component.Name, Host: n.Host})
						found = true
						break
					}
				}
			}
			if found {
				continue
			}
			for _, c := range cat.List {
				for _, e := range c.Provides {
					if e.Kind == k && !containsStr(ht.CouldAdd, c.Name) {
						ht.CouldAdd = append(ht.CouldAdd, c.Name)
						break
					}
				}
			}
		}
		g.Topics = append(g.Topics, ht)
	}
	// topics this home can act on come first; the catalog's order is kept otherwise
	sort.SliceStable(g.Topics, func(i, j int) bool {
		return len(g.Topics[i].Answers) > 0 && len(g.Topics[j].Answers) == 0
	})
	return g
}

func vars(p *engine.Plan, n *engine.Node) map[string]string {
	v := p.Vars(n, nil, nil)
	v["ha_url"] = strings.TrimRight(v["ha_url"], "/")
	return v
}

// link expands a URL; one that still has a {var} in it (Home Assistant's address not known yet, say) or
// isn't a web address is dropped rather than shown broken.
func link(u string, v map[string]string) string {
	u = engine.Expand(u, v)
	if strings.Contains(u, "{") || !(strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")) {
		return ""
	}
	return u
}

func option(p *engine.Plan, n *engine.Node, name string, v map[string]string) *Option {
	o, ok := n.Component.Option(name)
	if !ok {
		return nil
	}
	// the default as it would be without this home's answer
	bare := *n
	bare.Instance.Vars = nil
	def := p.Vars(&bare, nil, nil)[name]
	val := v[name]
	return &Option{Name: o.Name, Label: o.Label, Type: o.Type, Help: o.Help, Choices: o.Choices, Value: val, Default: def,
		Changeable: n.Instance.Install && n.Instance.Local(),
		Command:    "hemb options " + n.Component.ID + " " + o.Name + "=<value>, then sudo hemb apply"}
}

// stop words left out of a search: "how do I change my voice" searches for "voice" (and "change").
var stop = map[string]bool{"how": true, "do": true, "i": true, "can": true, "you": true, "the": true, "a": true, "an": true,
	"to": true, "my": true, "is": true, "it": true, "of": true, "for": true, "in": true, "on": true, "what": true,
	"where": true, "change": true, "and": true, "or": true, "me": true, "with": true, "please": true, "want": true, "set": true}

// Search keeps the topics that match the words in q, best match first, leaving out those that match far
// worse than the best. An empty q keeps them all.
func Search(g Guide, q string) Guide {
	var words []string
	for _, w := range tokens(q) {
		if !stop[w] {
			words = append(words, w)
		}
	}
	if len(words) == 0 {
		return g
	}
	type scored struct {
		t     Topic
		score int
	}
	var hits []scored
	for _, t := range g.Topics {
		title := tokens(t.Title)
		tags := tokens(strings.Join(t.Words, " "))
		var body strings.Builder
		body.WriteString(strings.ToLower(t.Intro))
		for _, a := range t.Answers {
			body.WriteString(" " + strings.ToLower(a.AppName+" "+a.Where+" "+strings.Join(a.Steps, " ")))
		}
		score := 0
		for _, w := range words {
			switch {
			case matches(title, w):
				score += 3
			case matches(tags, w):
				score += 2
			case strings.Contains(body.String(), w):
				score++
			}
		}
		if score > 0 {
			hits = append(hits, scored{t, score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	out := Guide{Topics: []Topic{}, Apps: g.Apps}
	for _, h := range hits {
		if h.score*2 < hits[0].score {
			break // a word that only turns up in passing ("voice" in a step) isn't what was asked about
		}
		out.Topics = append(out.Topics, h.t)
	}
	return out
}

func tokens(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-')
	})
}

// matches: w is one of the words, or shares a stem with one ("mishearing" and "mishear", "voices" and "voice").
func matches(words []string, w string) bool {
	for _, x := range words {
		if x == w || len(x) >= 4 && len(w) >= 4 && (strings.HasPrefix(w, x) || strings.HasPrefix(x, w)) {
			return true
		}
	}
	return false
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
