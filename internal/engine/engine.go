// Package engine turns the config and the catalog into a plan: the components in this home, where each
// runs, and the routes between them (every need matched to a provider that speaks its protocol).
package engine

import (
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

type Node struct {
	Instance  config.Instance
	Component catalog.Component
	Host      string // resolved address (this machine's IP for local ones)
}

// Route connects one consumer need to one provider endpoint.
type Route struct {
	Consumer   *Node
	Need       catalog.Need
	Provider   *Node            // nil: nothing in this home provides it yet
	Endpoint   catalog.Endpoint // the provider's endpoint used
	Candidates []string         // catalog components that could provide it (for "add a piece")
	Choices    []string         // providers in this home that could serve it
}

func (r Route) Name() string {
	p := "(missing)"
	if r.Provider != nil {
		p = r.Provider.Component.Name
	}
	return fmt.Sprintf("%s → %s %s (%s)", p, r.Consumer.Component.Name, r.Need.Kind, r.Need.Protocol)
}

type Plan struct {
	Cfg      config.Config
	Nodes    []*Node
	Routes   []Route
	Warnings []string
	Unknown  []string // component ids in the config that aren't in the catalog
	Sys      sysinfo.Info
}

func Build(cfg config.Config, cat *catalog.Catalog, sys sysinfo.Info) *Plan {
	p := &Plan{Cfg: cfg, Sys: sys}
	for _, in := range cfg.Components {
		c, ok := cat.Get(in.ID)
		if !ok {
			p.Unknown = append(p.Unknown, in.ID)
			continue
		}
		host := in.Host
		u := in.ParsedURL()
		if u != nil {
			host = u.Hostname()
		}
		if in.Local() && u == nil {
			host = cfg.ServerIP
			if host == "" {
				host = "127.0.0.1"
			}
		}
		c.Provides = append([]catalog.Endpoint(nil), c.Provides...) // own copy: never change the shared catalog
		for i, e := range c.Provides {                              // a moved port applies everywhere this component is used
			if port, ok := in.Ports[e.Kind]; ok && port > 0 {
				c.Provides[i].Port = port
			}
		}
		if u != nil && u.Port() != "" && len(c.Provides) > 0 {
			if port, err := strconv.Atoi(u.Port()); err == nil {
				if _, moved := in.Ports[c.Provides[0].Kind]; !moved {
					c.Provides[0].Port = port
				}
			}
		} else if u != nil && len(c.Provides) > 0 && in.Ports[c.Provides[0].Kind] == 0 {
			if u.Scheme == "https" {
				c.Provides[0].Port = 443
			} else {
				c.Provides[0].Port = 80
			}
		}
		p.Nodes = append(p.Nodes, &Node{Instance: in, Component: c, Host: host})
	}
	for _, g := range installGroups(p.Nodes, cfg, sys) {
		p.Warnings = append(p.Warnings, fit(g.nodes, g.sys, g.where)...)
		p.Warnings = append(p.Warnings, clashes(g.nodes, cfg, g.where)...)
	}
	for _, n := range p.Nodes {
		for _, need := range n.Component.Needs {
			r := Route{Consumer: n, Need: need}
			for _, cand := range cat.Providers(need.Kind, need.Protocol) {
				if need.From == "" || cand.ID == need.From {
					r.Candidates = append(r.Candidates, cand.ID)
				}
			}
			var found []*Node
			for _, other := range p.Nodes {
				if other == n || (need.From != "" && other.Component.ID != need.From) {
					continue // a need from an app's integrations is met by that app only
				}
				if ep, ok := endpoint(other.Component, need.Kind, need.Protocol); ok {
					_ = ep
					found = append(found, other)
					r.Choices = append(r.Choices, other.Component.ID)
				}
			}
			pick := n.Instance.Use[need.Kind]
			if need.From != "" {
				pick = "" // use picks among programs of one kind; an integration's need has only its own app
			}
			for _, f := range found {
				if pick == "" || f.Component.ID == pick {
					r.Provider = f
					r.Endpoint, _ = endpoint(f.Component, need.Kind, need.Protocol)
					break
				}
			}
			if pick != "" && r.Provider == nil {
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s: use.%s = %q, but that isn't in this home", n.Component.ID, need.Kind, pick))
			}
			if r.Provider == nil && !need.Optional {
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s needs %s (%s): add one of %s", n.Component.Name, need.Kind, need.Protocol, strings.Join(r.Candidates, ", ")))
			}
			if r.Provider != nil || !need.Optional {
				p.Routes = append(p.Routes, r)
			}
		}
	}
	sort.SliceStable(p.Routes, func(i, j int) bool { return p.Routes[i].Consumer.Component.ID < p.Routes[j].Consumer.Component.ID })
	p.Warnings = append(p.Warnings, machineWarnings(p)...)
	return p
}

func endpoint(c catalog.Component, kind, protocol string) (catalog.Endpoint, bool) {
	for _, e := range c.Provides {
		if e.Kind == kind && e.Protocol == protocol {
			return e, true
		}
	}
	return catalog.Endpoint{}, false
}

// clashes warns about two programs HEMB installs on this machine wanting the same port, and about a
// download folder that isn't beside the library (moves would become slow copies).
func clashes(nodes []*Node, cfg config.Config, where string) []string {
	var w []string
	owner := map[int]*Node{}
	arr := false
	for _, n := range nodes {
		arr = arr || n.Component.Category == "downloads" || n.Component.Category == "automation"
		seen := map[int]bool{}
		for _, e := range n.Component.Provides {
			if e.Port == 0 || seen[e.Port] {
				continue
			}
			seen[e.Port] = true
			if other, ok := owner[e.Port]; ok {
				move := fmt.Sprintf("move %s with \"ports\": {\"%s\": <free port>} in its config entry", n.Component.Name, e.Kind)
				if n.Component.HostNetwork() {
					move = fmt.Sprintf("%s runs on the host's network, so HEMB can't move its port: move %s, or change the port in %s's own settings and then set \"ports\": {\"%s\": <that port>} to match", n.Component.Name, other.Component.Name, n.Component.Name, e.Kind)
				}
				w = append(w, fmt.Sprintf("%s and %s both want port %d on %s: %s", other.Component.Name, n.Component.Name, e.Port, where, move))
				continue
			}
			owner[e.Port] = n
		}
	}
	if arr && where == thisMachine && cfg.DownloadsDir != "" && filepath.Dir(filepath.Clean(cfg.DownloadsDir)) != filepath.Dir(filepath.Clean(cfg.MediaDir)) {
		w = append(w, fmt.Sprintf("downloads_dir (%s) and media_dir (%s) should share a parent folder on the same disk, so finished downloads move into the library instantly instead of being copied", cfg.DownloadsDir, cfg.MediaDir))
	}
	return w
}

// fit warns about components this machine can't run well, from each one's resource figures (catalog
// Requires, for the options it was given). Warnings only: the person decides.
func fit(nodes []*Node, sys sysinfo.Info, where string) []string {
	var w []string
	ram := SystemMB
	burst, burstBy := 0, ""
	for _, n := range nodes {
		c := n.Component
		req := c.Requires.For(c.Defaults(n.Instance.Vars))
		ram += req.RAMMB
		if extra := req.RAMPeakMB - req.RAMMB; extra > burst {
			burst, burstBy = extra, c.Name
		}
		if req.X86V2 && (where == thisMachine || sys.Probed) && !sys.X86V2() {
			w = append(w, fmt.Sprintf("%s needs a newer processor (x86-64-v2, about 2012 on) than %s%s", c.Name, phrase(where, "this one", "the one in %s"), x86Why(c, n.Instance.Vars)))
		}
		if len(req.Arch) > 0 && sys.Arch != "" && !contains(req.Arch, sys.Arch) {
			w = append(w, fmt.Sprintf("%s has no build for %s, the processor in %s (only %s)", c.Name, sys.Arch, where, strings.Join(req.Arch, ", ")))
		}
		if sys.RAMMB > 0 && req.MachineRAMMB > sys.RAMMB {
			w = append(w, fmt.Sprintf("%s's makers ask for a machine with at least %s of memory%s; %s %s", c.Name, GB(req.MachineRAMMB), optionNote(c, n.Instance.Vars), phrase(where, "this one has", "%s has"), GB(sys.RAMMB)))
		}
		if sys.Cores > 0 && req.Cores > sys.Cores {
			w = append(w, fmt.Sprintf("%s's makers ask for at least %d processor cores; %s %d", c.Name, req.Cores, phrase(where, "this machine has", "%s has"), sys.Cores))
		}
		if sys.Probed && req.SwapMB > sys.SwapMB {
			have := "none"
			if sys.SwapMB > 0 {
				have = GB(sys.SwapMB)
			}
			w = append(w, fmt.Sprintf("%s's makers ask for at least %s of swap, so a busy moment slows it down instead of stopping it; %s %s: add a swap file or zram", c.Name, GB(req.SwapMB), phrase(where, "this machine has", "%s has"), have))
		}
		if sys.Probed {
			w = append(w, GraphicsProblems(n, sys)...)
		}
	}
	if sys.RAMMB > 0 && ram > sys.RAMMB {
		w = append(w, fmt.Sprintf("the components installed %s typically need about %d MB; %s %d MB", phrase(where, "here", "on %s"), ram, phrase(where, "this machine has", "it has"), sys.RAMMB))
	} else if sys.RAMMB > 0 && (where == thisMachine || sys.Probed) && ram+burst > sys.RAMMB+sys.SwapMB {
		w = append(w, fmt.Sprintf("the components installed %s typically need about %d MB, and up to %d MB while %s is busy (scanning, indexing or transcoding); %s %d MB and %s of swap, so that can stop an app: add swap or memory, or pick fewer apps", phrase(where, "here", "on %s"), ram, ram+burst, burstBy, phrase(where, "this machine has", "it has"), sys.RAMMB, swapText(sys.SwapMB)))
	}
	return w
}

// phrase is the words for this machine, or the other machine's form with its name (when it has a %s for it).
func phrase(where, here, other string) string {
	if where == thisMachine {
		return here
	}
	if !strings.Contains(other, "%s") {
		return other
	}
	return fmt.Sprintf(other, where)
}

// SystemMB is the memory set aside for the system itself when adding up what the apps need.
const SystemMB = 600

// GB writes megabytes as gigabytes, the way people read them ("6 GB", "1.5 GB").
func GB(mb int) string {
	s := strconv.FormatFloat(float64(mb)/1024, 'f', 1, 64)
	return strings.TrimSuffix(s, ".0") + " GB"
}

func swapText(mb int) string {
	if mb <= 0 {
		return "no"
	}
	return GB(mb)
}

// optionNote names the option answers that raised a component's figures (", with Face recognition on").
func optionNote(c catalog.Component, answers map[string]string) string {
	vars := c.Defaults(answers)
	var on []string
	for _, w := range c.Requires.When {
		name, val, _ := strings.Cut(w.If, "=")
		if vars[name] != val {
			continue
		}
		o, _ := c.Option(name)
		switch {
		case o.Type == "bool" && val == "true":
			on = append(on, strings.ToLower(o.Label)+" on")
		case o.Type == "bool":
			on = append(on, strings.ToLower(o.Label)+" off")
		default:
			on = append(on, fmt.Sprintf("%s %s", strings.ToLower(o.Label), val))
		}
	}
	if len(on) == 0 {
		return ""
	}
	return " (with " + strings.Join(on, ", ") + ")"
}

// x86Why says which option needs the newer processor when the component itself doesn't, and how to avoid it.
func x86Why(c catalog.Component, answers map[string]string) string {
	if c.Requires.X86V2 {
		return ""
	}
	vars := c.Defaults(answers)
	for _, w := range c.Requires.When {
		name, val, _ := strings.Cut(w.If, "=")
		if w.X86V2 && vars[name] == val {
			o, _ := c.Option(name)
			return fmt.Sprintf(" for %s: set %s to something other than %s", strings.ToLower(o.Label), name, val)
		}
	}
	return ""
}

// GraphicsProblems says what's missing on this machine for the graphics choice a component was given
// (its "gpu" option): /dev/dri for intel-amd, the NVIDIA driver and Container Toolkit for nvidia.
func GraphicsProblems(n *Node, sys sysinfo.Info) []string {
	g := sys.Graphics
	switch OptionValue(n, "gpu") {
	case "intel-amd":
		if !g.DRI {
			return []string{fmt.Sprintf("%s is set to use Intel/AMD graphics, but this machine has no /dev/dri (in a VM or LXC, pass the graphics device through first; otherwise set gpu=none)", n.Component.Name)}
		}
		if len(g.RenderNodes) == 0 {
			return []string{fmt.Sprintf("%s is set to use Intel/AMD graphics, but /dev/dri has no render node (renderD128): the graphics driver isn't loaded", n.Component.Name)}
		}
	case "nvidia":
		var w []string
		if !g.NVIDIA {
			w = append(w, fmt.Sprintf("%s is set to use NVIDIA graphics, but the NVIDIA driver isn't loaded on this machine", n.Component.Name))
		}
		if !g.NVIDIAToolkit {
			w = append(w, fmt.Sprintf("%s is set to use NVIDIA graphics, but the NVIDIA Container Toolkit isn't installed: https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html", n.Component.Name))
		}
		return w
	}
	return nil
}

// OptionValue is a component's answer for one option: the instance's own value, else the option's default.
func OptionValue(n *Node, name string) string {
	if v, ok := n.Instance.Vars[name]; ok {
		return v
	}
	for _, o := range n.Component.Options {
		if o.Name == name {
			return o.Default
		}
	}
	return ""
}

// Vars are the values {placeholders} in steps expand to, for one node (and its route's provider, if any).
func (p *Plan) Vars(n *Node, provider *Node, ep *catalog.Endpoint) map[string]string {
	c := p.Cfg
	v := map[string]string{
		"server_name": c.ServerName, "server_ip": c.ServerIP, "tz": c.TZ,
		"puid": strconv.Itoa(c.PUID), "pgid": strconv.Itoa(c.PGID),
		"data_dir": c.DataDir, "media_dir": c.MediaDir, "stack_dir": c.StackDir,
		"downloads_dir": c.DownloadsDir, "library_root": filepath.Dir(c.MediaDir),
		"ha_url": c.HA.URL, "ha_host": hostOf(c.HA.URL),
		"render_gid": renderGID(p.Sys),
	}
	// Server practices that change every install (the install verb reads these; docs/practices.md).
	if size, files, on := c.Logs(); on {
		v["practices.log_max_size"], v["practices.log_max_file"] = size, strconv.Itoa(files)
	}
	for k, val := range c.Vars {
		v[k] = val
	}
	if n != nil {
		v["id"], v["host"] = n.Component.ID, n.Host
		v["scheme"], v["base_path"] = "http", ""
		if u := n.Instance.ParsedURL(); u != nil {
			v["scheme"], v["base_path"] = u.Scheme, strings.TrimRight(u.Path, "/")
		}
		if len(n.Component.Provides) > 0 && n.Component.Provides[0].Port > 0 {
			v["port"] = strconv.Itoa(n.Component.Provides[0].Port)
		}
		// Option values: the instance's answer, else the default (which may itself use {vars}).
		for _, o := range n.Component.Options {
			if o.Type == "secret" {
				if val, ok := c.Secret(n.Component.ID, o.Name); ok {
					v[SecretKey(o.Env)] = val
					v[catalog.SecretIsSet(o.Name)] = "yes"
				}
				continue
			}
			v[o.Name] = Expand(o.Default, v)
		}
		for k, val := range n.Instance.Vars {
			v[k] = val
		}
		p.apiVars(v, "", n)
	}
	if provider != nil {
		v["provider.id"], v["provider.name"], v["provider.host"] = provider.Component.ID, provider.Component.Name, provider.Host
		v["provider.scheme"], v["provider.base_path"] = "http", ""
		if u := provider.Instance.ParsedURL(); u != nil {
			v["provider.scheme"], v["provider.base_path"] = u.Scheme, strings.TrimRight(u.Path, "/")
		}
		if ep != nil {
			v["provider.port"] = strconv.Itoa(ep.Port)
			v["provider.path"] = ep.Path
		}
		// The provider's install answers, for links that need them (the admin user HEMB made in it).
		for _, o := range provider.Component.Options {
			if o.Type != "secret" {
				v["provider.opt."+o.Name] = OptionValue(provider, o.Name)
			}
		}
		p.apiVars(v, "provider.", provider)
	}
	return v
}

// apiVars adds what the api-ensure verb needs to use n's API: its login header, format and base path, and,
// under names no template can spell (SecretKey), its API key and its secret options for {secret:...} values.
func (p *Plan) apiVars(v map[string]string, prefix string, n *Node) {
	role := "consumer."
	if prefix != "" {
		role = prefix
	}
	for _, o := range n.Component.Options {
		if o.Type == "secret" {
			if val, ok := p.Cfg.Secret(n.Component.ID, o.Name); ok {
				v[SecretKey("secret:"+role+o.Name)] = val
			}
		}
	}
	l := n.Component.Login
	if l == nil {
		return
	}
	v[prefix+"login.header"], v[prefix+"login.format"], v[prefix+"login.base"] = l.Header, l.Format, l.Base
	v[prefix+"login.rpc"] = l.RPC
	if ss := l.Session; ss != nil {
		v[prefix+"login.session.path"], v[prefix+"login.session.body"] = ss.Path, ss.Body
		v[prefix+"login.session.header"], v[prefix+"login.session.token"] = ss.Header, ss.Token
		v[prefix+"login.session.token_header"] = ss.TokenHeader
		for name, field := range ss.Keep {
			v[prefix+"login.session.keep."+name] = field
		}
	}
	if key, ok := p.LoginKey(n); ok {
		v[SecretKey(prefix+"login.key")] = key
		v[SecretKey("secret:"+role+"login")] = key // {secret:consumer.login}: the program's API key, wherever it came from
	}
}

// LoginSecret is the name a program's API key is saved under by hemb login (secrets/<id>.login).
const LoginSecret = "login"

// LoginKey is the key HEMB uses for n's API: the generated secret its login names (passed to the program when
// HEMB installs it), else the key saved with hemb login.
func (p *Plan) LoginKey(n *Node) (string, bool) {
	l := n.Component.Login
	if l == nil {
		return "", false
	}
	if l.Secret != "" {
		if key, ok := p.Cfg.Secret(n.Component.ID, l.Secret); ok {
			return key, true
		}
	}
	return p.Cfg.Secret(n.Component.ID, LoginSecret)
}

// SecretKey is where a secret's value sits in the vars map: under a name no template can spell, so a
// secret only ever reaches the .env file the install verb writes, never an expanded file.
func SecretKey(env string) string { return "\x00env:" + env }

// Expand replaces {name} with vars[name]; unknown names stay as they are (so they're visible). It works inside
// JSON and YAML: {"a": {host}} expands the {host}.
func Expand(s string, vars map[string]string) string {
	if !strings.Contains(s, "{") {
		return s
	}
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '{')
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		j := strings.IndexByte(s[i:], '}')
		if j < 0 {
			b.WriteString(s)
			return b.String()
		}
		// a name never holds a brace: in nested text (a JSON template) the name starts at the last { before the }
		if k := strings.LastIndexByte(s[i:i+j], '{'); k > 0 {
			b.WriteString(s[:i+k])
			s, i, j = s[i+k:], 0, j-k
		}
		key := s[i+1 : i+j]
		if val, ok := vars[key]; ok && !strings.ContainsAny(key, " \n\t\"") {
			b.WriteString(s[:i])
			b.WriteString(val)
		} else {
			b.WriteString(s[:i+j+1])
		}
		s = s[i+j+1:]
	}
}

// renderGID is the group that may use the graphics render node on this machine, as read from the host. When
// it can't be read, 44 (the video group on Debian and Ubuntu) keeps the compose file valid; the plan has
// already warned that graphics won't work.
func renderGID(sys sysinfo.Info) string {
	if sys.Graphics.RenderGID > 0 {
		return strconv.Itoa(sys.Graphics.RenderGID)
	}
	return "44"
}

func hostOf(u string) string {
	pu, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return pu.Hostname()
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
