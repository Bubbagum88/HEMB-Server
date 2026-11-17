package catalog

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
)

// Topic is one "how do I…" question people ask about their setup ("change the assistant's voice"). The
// answers live with the programs that hold the setting: each component lists the topics it answers in its
// help entries, so the help a home sees is built from the programs actually in it. A topic never has
// instructions of its own beyond a line of context; programs differ, and the program is the authority.
type Topic struct {
	ID    string   `json:"id"`              // lowercase-with-dashes
	Title string   `json:"title"`           // the question as a task: "Change the assistant's voice"
	Area  string   `json:"area"`            // voice, media, backup, home, system
	Words []string `json:"words,omitempty"` // other words people use for it, for search: "tts", "accent", "speak"
	Kinds []string `json:"kinds,omitempty"` // provides kinds it is about: help shows which program in the home provides each, and which could
	Intro string   `json:"intro,omitempty"` // one or two sentences of context
}

// HelpItem is one component's answer to a topic: where the setting is, in that program's own words, and
// the page to open. {vars} work as in steps ({host}, {ha_url}, {stack_dir}, option names...).
type HelpItem struct {
	Topic  string   `json:"topic"`
	Where  string   `json:"where,omitempty"`  // the place, in the program's words: "Settings > Voice assistants > your assistant"
	URL    string   `json:"url,omitempty"`    // the page to open (empty: the component's settings page, if it has one)
	Steps  []string `json:"steps,omitempty"`  // what to do there, one action each
	Option string   `json:"option,omitempty"` // an install option HEMB itself can change (hemb options, the dashboard's Help tab)
}

// HelpAreas are the groups the help page shows topics in.
var HelpAreas = map[string]bool{"voice": true, "media": true, "backup": true, "home": true, "system": true}

var topicID = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

func loadTopics(fsys fs.FS) ([]Topic, error) {
	b, err := fs.ReadFile(fsys, "help/topics.json")
	if err != nil {
		return nil, err
	}
	var doc struct {
		Topics []Topic `json:"topics"`
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("help/topics.json: %w", err)
	}
	return doc.Topics, nil
}

// Topic returns a help topic by id.
func (cat *Catalog) Topic(id string) (Topic, bool) {
	for _, t := range cat.Topics {
		if t.ID == id {
			return t, true
		}
	}
	return Topic{}, false
}

// Option returns one of the component's install options by name.
func (c Component) Option(name string) (Option, bool) {
	for _, o := range c.Options {
		if o.Name == name {
			return o, true
		}
	}
	return Option{}, false
}

func (cat *Catalog) validateHelp() []error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	kinds := map[string]bool{}
	for _, c := range cat.List {
		for _, e := range c.Provides {
			kinds[e.Kind] = true
		}
	}
	seen := map[string]bool{}
	for _, t := range cat.Topics {
		where := "help topic " + t.ID
		switch {
		case !topicID.MatchString(t.ID):
			bad("%s: id must be lowercase letters, digits and dashes", where)
		case seen[t.ID]:
			bad("%s: listed twice", where)
		case t.Title == "":
			bad("%s: needs a title", where)
		case !HelpAreas[t.Area]:
			bad("%s: unknown area %q", where, t.Area)
		}
		for _, k := range t.Kinds {
			if !kinds[k] {
				bad("%s: no component provides kind %q", where, k)
			}
		}
		seen[t.ID] = true
	}
	answered := map[string]bool{}
	for _, c := range cat.List {
		for i, h := range c.Help {
			where := fmt.Sprintf("%s: help[%d]", c.ID, i)
			if !seen[h.Topic] {
				bad("%s: unknown topic %q (add it to catalog/help/topics.json)", where, h.Topic)
			}
			answered[h.Topic] = true
			if h.Where == "" && len(h.Steps) == 0 && h.Option == "" {
				bad("%s: say where the setting is (where, steps or option)", where)
			}
			if h.URL != "" && !strings.HasPrefix(h.URL, "http://") && !strings.HasPrefix(h.URL, "https://") && !strings.HasPrefix(h.URL, "{") {
				bad("%s: url must be http(s):// or start with a {var} such as {ha_url}", where)
			}
			if h.Option != "" {
				o, ok := c.Option(h.Option)
				switch {
				case !ok:
					bad("%s: no option %q", where, h.Option)
				case o.Type == "secret" || o.Type == "path":
					bad("%s: option %q is a %s; help only changes plain settings", where, h.Option, o.Type)
				case len(c.Install) == 0:
					bad("%s: option %q on a component HEMB doesn't install", where, h.Option)
				}
			}
		}
	}
	for _, t := range cat.Topics {
		if !answered[t.ID] {
			bad("help topic %s: no component answers it", t.ID)
		}
	}
	return errs
}
