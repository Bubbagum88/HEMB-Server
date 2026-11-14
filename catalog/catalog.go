// Package catalog holds the component manifests: one folder per piece of software under components/,
// with a component.json (what it is, what it offers, what it needs, how to install and check it) and any
// files its install steps use (compose files, config templates). Adding software to HEMB means adding a
// folder here; no Go code.
package catalog

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

//go:embed components
var files embed.FS

// Component is one piece of software HEMB knows how to install, connect and check.
type Component struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Category string     `json:"category"` // voice, media, hub, home, backup, system, device
	What     string     `json:"what"`
	Homepage string     `json:"homepage,omitempty"`
	Requires Requires   `json:"requires,omitempty"`
	Provides []Endpoint `json:"provides,omitempty"`
	Needs    []Need     `json:"needs,omitempty"`
	Install  []Step     `json:"install,omitempty"` // empty: HEMB connects to it but doesn't install it
	Check    *Step      `json:"check,omitempty"`   // is it up? (a probe step)
	Settings Settings   `json:"settings,omitempty"`
	Identify *Identify  `json:"identify,omitempty"` // how hemb scan recognizes it on the network
	Notes    string     `json:"notes,omitempty"`

	dir string
}

type Requires struct {
	RAMMB  int      `json:"ram_mb,omitempty"`
	X86V2  bool     `json:"x86_v2,omitempty"` // needs a ~2012+ x86 CPU
	Arch   []string `json:"arch,omitempty"`   // amd64, arm64, arm (empty: any)
	Docker bool     `json:"docker,omitempty"`
}

// Endpoint is something a component offers to others, in a protocol others speak.
type Endpoint struct {
	Kind     string `json:"kind"`     // stt, tts, wake, mqtt, voice-hub, media-library, music, recipes, calendar, backups...
	Protocol string `json:"protocol"` // wyoming, http, mqtt, caldav, jellyfin...
	Port     int    `json:"port,omitempty"`
	Path     string `json:"path,omitempty"`
}

// Need is something a component uses from another; Link says how to connect the two.
type Need struct {
	Kind     string `json:"kind"`
	Protocol string `json:"protocol"`
	Optional bool   `json:"optional,omitempty"`
	Why      string `json:"why,omitempty"`
	Link     []Step `json:"link,omitempty"`   // steps that wire this consumer to the chosen provider
	Verify   *Step  `json:"verify,omitempty"` // consumer-side check that the link is in place
}

// Identify is how `hemb scan` tells this software apart from anything else answering on the same port:
// it asks in the given protocol and looks for words in the answer.
type Identify struct {
	Probe    string   `json:"probe"`              // http (page text), line (first text line), wyoming (service names), mqtt, esphome, tcp (port only: a guess)
	Port     int      `json:"port,omitempty"`     // default: the first port in provides
	Path     string   `json:"path,omitempty"`     // http: page to read
	Method   string   `json:"method,omitempty"`   // http: GET (default) or POST
	Body     string   `json:"body,omitempty"`     // http: JSON body to send (JSON-RPC pings); line: a line to send first
	Contains []string `json:"contains,omitempty"` // any of these in the answer (case-insensitive); empty: the protocol answering is enough
	Excludes []string `json:"excludes,omitempty"` // none of these
}

// IdentifyPort is the port scan looks at for this component (0: not scannable).
func (c Component) IdentifyPort() int {
	if c.Identify == nil {
		return 0
	}
	if c.Identify.Port != 0 {
		return c.Identify.Port
	}
	for _, e := range c.Provides {
		if e.Port != 0 {
			return e.Port
		}
	}
	return 0
}

// IdentifyProbes are the ways scan can ask "what are you?".
var IdentifyProbes = map[string]bool{"http": true, "line": true, "wyoming": true, "mqtt": true, "esphome": true, "tcp": true}

// Step is one action with one of HEMB's verbs. Fields are used per verb; {vars} are expanded first.
type Step struct {
	Verb    string            `json:"verb"`              // install, template, run, http, ha-integration, wait-for, test, manual
	File    string            `json:"file,omitempty"`    // install: compose file in the component folder; template: source file
	Dest    string            `json:"dest,omitempty"`    // template: where to write
	Cmd     []string          `json:"cmd,omitempty"`     // run
	Method  string            `json:"method,omitempty"`  // http
	URL     string            `json:"url,omitempty"`     // http, manual (the settings page to open)
	Body    string            `json:"body,omitempty"`    // http
	Expect  int               `json:"expect,omitempty"`  // http: status wanted (default: any 2xx)
	Domain  string            `json:"domain,omitempty"`  // ha-integration, probe ha-entry
	Data    map[string]string `json:"data,omitempty"`    // ha-integration form fields
	Probe   string            `json:"probe,omitempty"`   // test/wait-for/check: tcp, http, wyoming, mqtt, ha, ha-entry
	Host    string            `json:"host,omitempty"`    // probe target (default {host})
	Port    string            `json:"port,omitempty"`    // probe port (default {port})
	Path    string            `json:"path,omitempty"`    // http probe path
	Timeout int               `json:"timeout,omitempty"` // seconds
	Text    string            `json:"text,omitempty"`    // manual: what the person does
}

type Settings struct {
	URL  string `json:"url,omitempty"`  // the component's own settings page
	Note string `json:"note,omitempty"` // where settings live when there's no page
}

// File returns a file from the component's folder (a compose file or template).
func (c Component) File(name string) ([]byte, error) {
	if strings.Contains(name, "..") || strings.HasPrefix(name, "/") {
		return nil, fmt.Errorf("%s: bad file name %q", c.ID, name)
	}
	return files.ReadFile(path.Join(c.dir, name))
}

type Catalog struct {
	List []Component
	byID map[string]int
}

// Load reads every components/*/component.json.
func Load() (*Catalog, error) {
	return load(files)
}

func load(fsys fs.FS) (*Catalog, error) {
	dirs, err := fs.ReadDir(fsys, "components")
	if err != nil {
		return nil, err
	}
	cat := &Catalog{byID: map[string]int{}}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		dir := path.Join("components", d.Name())
		b, err := fs.ReadFile(fsys, path.Join(dir, "component.json"))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", dir, err)
		}
		var c Component
		dec := json.NewDecoder(strings.NewReader(string(b)))
		dec.DisallowUnknownFields() // a typo in a field name is an error, not silently ignored
		if err := dec.Decode(&c); err != nil {
			return nil, fmt.Errorf("%s/component.json: %w", dir, err)
		}
		c.dir = dir
		if c.ID != d.Name() {
			return nil, fmt.Errorf("%s: id %q must match its folder name", dir, c.ID)
		}
		if _, dup := cat.byID[c.ID]; dup {
			return nil, fmt.Errorf("duplicate component id %q", c.ID)
		}
		cat.byID[c.ID] = len(cat.List)
		cat.List = append(cat.List, c)
	}
	sort.Slice(cat.List, func(i, j int) bool { return cat.List[i].ID < cat.List[j].ID })
	for i, c := range cat.List {
		cat.byID[c.ID] = i
	}
	return cat, nil
}

func (cat *Catalog) Get(id string) (Component, bool) {
	i, ok := cat.byID[id]
	if !ok {
		return Component{}, false
	}
	return cat.List[i], true
}

// Providers lists the components that offer kind over protocol.
func (cat *Catalog) Providers(kind, protocol string) []Component {
	var out []Component
	for _, c := range cat.List {
		for _, e := range c.Provides {
			if e.Kind == kind && e.Protocol == protocol {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

var Verbs = map[string]bool{"install": true, "template": true, "run": true, "http": true, "ha-integration": true,
	"wait-for": true, "test": true, "manual": true}

var Probes = map[string]bool{"tcp": true, "http": true, "wyoming": true, "mqtt": true, "esphome": true, "ha": true, "ha-entry": true}

// Validate checks every manifest: known verbs and probes, files that exist, needs someone can meet.
func (cat *Catalog) Validate() []error {
	var errs []error
	bad := func(c Component, format string, a ...any) {
		errs = append(errs, fmt.Errorf("%s: %s", c.ID, fmt.Sprintf(format, a...)))
	}
	checkStep := func(c Component, where string, s Step) {
		if !Verbs[s.Verb] {
			bad(c, "%s: unknown verb %q", where, s.Verb)
		}
		if (s.Verb == "test" || s.Verb == "wait-for") && !Probes[s.Probe] {
			bad(c, "%s: unknown probe %q", where, s.Probe)
		}
		if s.Verb == "install" || s.Verb == "template" {
			if _, err := c.File(s.File); err != nil {
				bad(c, "%s: file %q missing", where, s.File)
			}
		}
		if s.Verb == "manual" && s.Text == "" {
			bad(c, "%s: manual step without text", where)
		}
		if s.Verb == "ha-integration" && s.Domain == "" {
			bad(c, "%s: ha-integration without domain", where)
		}
	}
	for _, c := range cat.List {
		if c.Name == "" || c.What == "" || c.Category == "" {
			bad(c, "name, what and category are required")
		}
		for i, s := range c.Install {
			checkStep(c, fmt.Sprintf("install[%d]", i), s)
		}
		if c.Check != nil {
			if !Probes[c.Check.Probe] {
				bad(c, "check: unknown probe %q", c.Check.Probe)
			}
		}
		if c.Identify != nil {
			if !IdentifyProbes[c.Identify.Probe] {
				bad(c, "identify: unknown probe %q", c.Identify.Probe)
			}
			if m := c.Identify.Method; m != "" && m != "GET" && m != "POST" {
				bad(c, "identify: method must be GET or POST")
			}
			if c.IdentifyPort() == 0 {
				bad(c, "identify: no port (set identify.port or a port in provides)")
			}
		}
		for _, e := range c.Provides {
			if e.Kind == "" || e.Protocol == "" {
				bad(c, "provides: kind and protocol are required")
			}
		}
		for _, n := range c.Needs {
			if len(cat.Providers(n.Kind, n.Protocol)) == 0 {
				bad(c, "needs %s/%s but no component provides it", n.Kind, n.Protocol)
			}
			for i, s := range n.Link {
				checkStep(c, fmt.Sprintf("needs %s link[%d]", n.Kind, i), s)
			}
			if n.Verify != nil && !Probes[n.Verify.Probe] {
				bad(c, "needs %s verify: unknown probe %q", n.Kind, n.Verify.Probe)
			}
		}
	}
	return errs
}
