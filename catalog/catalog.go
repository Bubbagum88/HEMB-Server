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
	"regexp"
	"sort"
	"strings"
)

var (
	optName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	envName = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
)

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

//go:embed components help connections voice devices migrate
var files embed.FS

// Component is one piece of software HEMB knows how to install, connect and check.
type Component struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Category string     `json:"category"` // what it's about: one of Categories
	Tier     string     `json:"tier"`     // the role it plays in the home: one of Tiers
	What     string     `json:"what"`
	Homepage string     `json:"homepage,omitempty"`
	Requires Requires   `json:"requires,omitempty"`
	Profile  string     `json:"profile,omitempty"` // priority profile (one of Profiles); empty = normal
	Provides []Endpoint `json:"provides,omitempty"`
	Needs    []Need     `json:"needs,omitempty"`
	Install  []Step     `json:"install,omitempty"` // empty: HEMB connects to it but doesn't install it
	// ConnectFirst: the setup wizards connect to the one the person already has (it has its own step, like
	// Home Assistant's Smart home step) instead of offering to install it; hemb add <id> or the dashboard's
	// Install button installs it.
	ConnectFirst bool       `json:"connect_first,omitempty"`
	Folders      []Folder   `json:"folders,omitempty"` // folders to make before it starts, beyond its own bind mounts
	Check        *Step      `json:"check,omitempty"`   // is it up? (a probe step)
	Settings     Settings   `json:"settings,omitempty"`
	Login        *Login     `json:"login,omitempty"`    // how HEMB signs in to its API (for one HEMB didn't install, too)
	Account      *Account   `json:"account,omitempty"`  // the person's login in the program, as the Logins tab shows and changes it
	Identify     *Identify  `json:"identify,omitempty"` // how hemb scan recognizes it on the network
	Options      []Option   `json:"options,omitempty"`  // choices made when installing it (folders, hardware, accounts)
	Help         []HelpItem `json:"help,omitempty"`     // how to change things in it, one entry per help topic it answers
	Network      Network    `json:"network,omitempty"`  // how its container is networked (default: Docker's bridge)
	Transfer     *Transfer  `json:"transfer,omitempty"` // how hemb migrate reads and writes its libraries, users and watch history
	// BootUnits are the systemd units that bring it back after a power cut, for a program that runs as a system
	// service instead of in Docker (the Echo speech bridge). hemb check tests that each is enabled, on the machine
	// it runs on when that is HEMB's own.
	BootUnits []string `json:"boot_units,omitempty"`
	Notes     string   `json:"notes,omitempty"`
	// Guest is what it needs from a Proxmox guest, when it differs from Docker in a shared LXC container (guest.go).
	Guest *Guest `json:"guest,omitempty"`

	// The module blueprint (module.go, docs/APP_MODULE.md).
	// Configure: settings HEMB keeps right inside the running app (api-ensure steps), run after install on every apply.
	Configure []Step `json:"configure,omitempty"`
	// Integrations: how this app joins each hub, keyed by the hub's id (home-assistant, music-assistant).
	Integrations map[string]Integration `json:"integrations,omitempty"`
	// Data: its data folders and what each holds (backup, update, reinstall, move, purge).
	Data []DataFolder `json:"data,omitempty"`
	// Update: how it takes new versions.
	Update *Update `json:"update,omitempty"`
	// Remove: steps for what lives outside its containers (a file it put in another program, a system unit).
	Remove []Step `json:"remove,omitempty"`

	dir string
}

// Folder is a host folder HEMB makes before a component starts. Every folder a component bind-mounts under
// {data_dir}, {media_dir}, {downloads_dir} or {library_root} is made anyway (owned by the media user, mode 2775);
// a Folder entry adds one the compose files don't mount (a library subfolder), one that may sit elsewhere (a
// folder the person chose), or gives a mounted one another owner.
type Folder struct {
	Path string `json:"path"` // with {vars}, like a volume line
	// Owner: "" for the media user ({puid}:{pgid}); "image" for a folder the image sets up as its own user (a
	// database's data folder: made empty and left to it); or a fixed "uid:gid" an image runs as ("1000:1000").
	Owner string `json:"owner,omitempty"`
	When  string `json:"when,omitempty"` // only for some answers, like a step's when
}

// Applies says whether the folder is wanted with these vars.
func (f Folder) Applies(vars map[string]string) bool { return applies(f.When, vars) }

// Login is how a program's API takes a key or token, so HEMB can talk to it however it was installed. The
// key itself is never in the catalog or hemb.json: hemb login <id> saves it beside the config, like a secret.
type Login struct {
	Header string `json:"header"`           // the header that carries it: X-Api-Key, Authorization, ...
	Format string `json:"format,omitempty"` // the header's value, with {key} for the key (default: just the key)
	Path   string `json:"path"`             // an API call that needs the key: 2xx means the key works
	Where  string `json:"where"`            // where the person makes or finds the key, in the program's own words
	Base   string `json:"base,omitempty"`   // the API's base path, put before an api-ensure step's paths (/api/v3)
	Secret string `json:"secret,omitempty"` // a generated secret option that is the key, passed to the program at install

	// RPC is the one call a program takes every command on, as {"command", "args"} (Music Assistant: /api). An
	// api-ensure step's paths are then commands (/config/providers) and their ?query the arguments.
	RPC string `json:"rpc,omitempty"`

	// Session signs in with a user and password when HEMB has no key yet (Jellyfin before its API key exists):
	// the token from the answer is used as the key for that run. A step's save can then keep a real key.
	Session *Session `json:"session,omitempty"`
}

// Session is a sign-in call that answers with a token.
type Session struct {
	Path   string `json:"path"`             // the sign-in call, from the program's root (/Users/AuthenticateByName)
	Body   string `json:"body"`             // JSON, or form fields (a=b&c=d); {secret:consumer.<option>} for the password
	Header string `json:"header,omitempty"` // the login header's value for the sign-in itself (Jellyfin: the client's name)
	Token  string `json:"token"`            // the answer's field holding the token (AccessToken; user.accessToken for a nested one)

	// Keep names fields of the sign-in answer that later calls need, as {session.<name>} (Audiobookshelf's API
	// keys belong to a user: "keep": {"user_id": "user.id"}). Dotted paths reach into nested objects.
	Keep map[string]string `json:"keep,omitempty"`

	// TokenHeader is the header a session token goes in when the program wants it somewhere other than the login
	// header (Immich: API keys in x-api-key, session tokens in x-immich-session-token). Sent as is, no format.
	TokenHeader string `json:"token_header,omitempty"`
}

// Unless skips a step when the program already says it's done: a GET of url whose JSON field equals a value.
type Unless struct {
	URL    string `json:"url"`
	Field  string `json:"field"`
	Equals string `json:"equals"`
}

// Network is how a component's container reaches the home network. Bridge (the default) publishes only the
// listed ports, and a port can be moved. Host mode is for programs that find or announce devices by broadcast
// or multicast (DLNA, Squeezebox players, Cast, Plex's GDM), which a Docker bridge doesn't pass; their ports
// can't be moved by HEMB, only in the program's own settings.
type Network struct {
	Mode string `json:"mode,omitempty"` // "" or "bridge", or "host"
	Why  string `json:"why,omitempty"`  // host: what needs it, in plain words
}

// HostNetwork reports whether the component runs on the host's network.
func (c Component) HostNetwork() bool { return c.Network.Mode == "host" }

// Requires is what a component needs from the machine it runs on. The memory, processor, disk and graphics
// figures are the per-app resource table of docs/container-practices.md section 5, kept as data so the plan and
// the setup wizard can add them up; docs/APP_RESOURCES.md is generated from them. Memory figures are the app's
// own share (all its containers), added to the other apps'; MachineRAMMB is upstream's whole-machine minimum.
type Requires struct {
	RAMMB  int      `json:"ram_mb,omitempty"` // typical use, idle to light, all of the app's containers
	X86V2  bool     `json:"x86_v2,omitempty"` // needs a ~2012+ x86 CPU
	Arch   []string `json:"arch,omitempty"`   // amd64, arm64, arm (empty: any)
	Docker bool     `json:"docker,omitempty"`

	RAMPeakMB    int    `json:"ram_peak_mb,omitempty"`    // during a scan, index, transcode or model load
	RAMLimitMB   *int   `json:"ram_limit_mb,omitempty"`   // safe hard limit if memory limits are ever on; 0 = never limit this app; unset = not decided
	MachineRAMMB int    `json:"machine_ram_mb,omitempty"` // upstream's minimum for the whole machine, when it gives one
	SwapMB       int    `json:"swap_mb,omitempty"`        // swap upstream asks for
	CPU          string `json:"cpu,omitempty"`            // idle, light, burst or heavy: how much processor it uses while working
	Cores        int    `json:"cores,omitempty"`          // upstream's minimum processor cores, when it gives one
	DiskMB       int    `json:"disk_mb,omitempty"`        // app state at first start, beside {data_dir}/<id>
	Grows        string `json:"grows,omitempty"`          // what makes its state bigger over time, in plain words
	GPU          string `json:"gpu,omitempty"`            // none, optional, recommended or required
	Source       string `json:"source,omitempty"`         // where the figures come from (upstream page, or "estimate")

	// When holds figures that depend on an option's value (Immich's machine learning, Whisper's model).
	// Every entry whose condition holds is laid over the figures above, in order.
	When []ResourceWhen `json:"when,omitempty"`
}

// ResourceWhen is a set of resource figures that replace the base ones when an option has a value.
type ResourceWhen struct {
	If           string `json:"if"` // like "machine_learning=true" (an option of the component)
	RAMMB        int    `json:"ram_mb,omitempty"`
	RAMPeakMB    int    `json:"ram_peak_mb,omitempty"`
	MachineRAMMB int    `json:"machine_ram_mb,omitempty"`
	DiskMB       int    `json:"disk_mb,omitempty"`
	Cores        int    `json:"cores,omitempty"`
	CPU          string `json:"cpu,omitempty"`
	X86V2        bool   `json:"x86_v2,omitempty"`
}

// CPULevels and GPUNeeds are the words a manifest's cpu and gpu figures use.
var (
	CPULevels = []string{"idle", "light", "burst", "heavy"}
	GPUNeeds  = []string{"none", "optional", "recommended", "required"}
)

// Profiles are the priority profiles of docs/container-practices.md section 4.1: who wins when apps want the
// processor or memory at the same time. Only data for now; nothing applies them to containers yet.
var Profiles = map[string]string{
	"interactive": "people wait on it: voice, the MQTT broker, Music Assistant",
	"streaming":   "plays to a screen or speaker while someone watches or listens",
	"normal":      "everything else (Docker's default weight)",
	"background":  "batch work that can wait: transcoders, backups, photo indexing",
}

// For gives the figures for these option values (each option's answer, or its default): the base figures with
// every matching When entry laid over them.
func (r Requires) For(vars map[string]string) Requires {
	out := r
	out.When = nil
	for _, w := range r.When {
		if !applies(w.If, vars) {
			continue
		}
		if w.RAMMB > 0 {
			out.RAMMB = w.RAMMB
		}
		if w.RAMPeakMB > 0 {
			out.RAMPeakMB = w.RAMPeakMB
		}
		if w.MachineRAMMB > 0 {
			out.MachineRAMMB = w.MachineRAMMB
		}
		if w.DiskMB > 0 {
			out.DiskMB = w.DiskMB
		}
		if w.Cores > 0 {
			out.Cores = w.Cores
		}
		if w.CPU != "" {
			out.CPU = w.CPU
		}
		out.X86V2 = out.X86V2 || w.X86V2
	}
	if out.RAMPeakMB < out.RAMMB {
		out.RAMPeakMB = out.RAMMB
	}
	return out
}

// Defaults are the component's option defaults, as For takes them, with the given answers laid over them.
func (c Component) Defaults(answers map[string]string) map[string]string {
	v := map[string]string{}
	for _, o := range c.Options {
		if o.Type != "secret" {
			v[o.Name] = o.Default
		}
	}
	for k, a := range answers {
		v[k] = a
	}
	return v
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
	Undo     []Step `json:"undo,omitempty"`   // steps that take the link down again (hemb remove, a provider swapped)

	// Template is the connection template the link, verify and undo steps came from (catalog/connections/),
	// filled in when the catalog loads; empty for a need that spells out its own steps.
	Template string `json:"-"`
	// From is the one app that meets this need, when it came from that app's integrations (module.go).
	From string `json:"-"`
}

// Tiers are the roles a program plays in a home, from the bottom of the stack up. Connection templates match on
// them, and the docs group programs by them.
var Tiers = map[string]string{
	"platform":    "what everything else runs on: a hypervisor, a NAS system, Home Assistant OS",
	"hub":         "ties the other programs together: Home Assistant, the MQTT broker, Music Assistant",
	"service":     "a program people use directly: media servers, photos, files, recipes, voice services",
	"acquisition": "fetches media for the services: download clients, the *arr apps, request apps",
	"utility":     "helps around the others: statistics, transcoding, backups, system monitoring",
	"device":      "a player or speaker in a room: a voice satellite, Kodi, MPD",
}

// TierOrder is the order tiers are listed in.
var TierOrder = []string{"platform", "hub", "service", "acquisition", "utility", "device"}

// Categories are what a program is about, shown to people in lists.
var Categories = map[string]bool{"hub": true, "device": true, "voice": true, "media": true, "music": true,
	"photos": true, "books": true, "tv": true, "automation": true, "downloads": true, "home": true, "files": true,
	"backup": true, "system": true}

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

// Option is one install choice. Its value becomes {name} in the install files, unless it's a secret: secrets
// are never put in templates or hemb.json; they're kept in files beside the config and handed to Docker
// Compose through a .env file (mode 0600) that the compose file reads as ${ENV}.
type Option struct {
	Name     string            `json:"name"`               // var name: lowercase, digits, _
	Label    string            `json:"label"`              // the question, in plain words
	Type     string            `json:"type"`               // bool, choice, text, path, number, secret
	Default  string            `json:"default,omitempty"`  // may use {vars}, e.g. {media_dir}/music
	Choices  []string          `json:"choices,omitempty"`  // choice
	Help     string            `json:"help,omitempty"`     // shown under the question
	Overlay  map[string]string `json:"overlay,omitempty"`  // value -> extra compose file layered on (docker compose -f a -f b)
	Env      string            `json:"env,omitempty"`      // secret: the variable name the compose file reads
	Generate bool              `json:"generate,omitempty"` // secret: HEMB makes a random one if none is set (database passwords)
	Advanced bool              `json:"advanced,omitempty"` // not asked during setup; default used
	When     string            `json:"when,omitempty"`     // only asked when another option has a value: "vpn=true"
	Required bool              `json:"required,omitempty"` // secret: install waits ("needs you") until it's set
	Change   string            `json:"change,omitempty"`   // how a new answer reaches the running app: recreate (default), restart, steps, fixed (ChangeKinds)
}

// OptionTypes are the kinds of answer an option takes.
var OptionTypes = map[string]bool{"bool": true, "choice": true, "text": true, "path": true, "number": true, "secret": true}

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
	Verb   string   `json:"verb"`             // install, template, run, http, ha-integration, wait-for, test, manual
	File   string   `json:"file,omitempty"`   // install: compose file in the component folder; template: source file
	Dest   string   `json:"dest,omitempty"`   // template: where to write
	Cmd    []string `json:"cmd,omitempty"`    // run
	Method string   `json:"method,omitempty"` // http
	URL    string   `json:"url,omitempty"`    // http, manual (the settings page to open)
	Body   string   `json:"body,omitempty"`   // http
	// http: a basic-auth login (password may be {secret:consumer.<option>}) and the body's type when it isn't
	// JSON (CalDAV's MKCALENDAR takes XML)
	User        string `json:"user,omitempty"`
	Password    string `json:"password,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	Expect      int    `json:"expect,omitempty"`  // http: status wanted (default: any 2xx)
	Already     int    `json:"already,omitempty"` // http: the status a program answers when it's done already (Music Assistant's first-admin call: 409)
	// http: text in the answer that says it's done already, whatever the status (Music Assistant 2.10 answers its
	// first-admin call with 400 "Setup already completed", later versions with 409)
	AlreadySays string   `json:"already_says,omitempty"`
	Domain      string   `json:"domain,omitempty"` // ha-integration, ha-expose (the integration), probe ha-entry
	Expose      []string `json:"expose,omitempty"` // ha-expose: entity domains to share with Assist (media_player, todo, calendar)
	// ha-expose: the integration's entities to keep away from Assist, as patterns ("button.*_identify"): controls
	// that make no sense by voice or confuse the agent (an Echo's Identify, Bluetooth pairing, its own assistant
	// choice). Every exposed entity is also more text the agent reads on every request.
	Hide  []string          `json:"hide,omitempty"`
	Data  map[string]string `json:"data,omitempty"`  // ha-integration form fields
	Probe string            `json:"probe,omitempty"` // test/wait-for/check: tcp, http, wyoming, mqtt, ha, ha-entry
	Host  string            `json:"host,omitempty"`  // probe target (default {host})
	Port  string            `json:"port,omitempty"`  // probe port (default {port})
	Path  string            `json:"path,omitempty"`  // http probe path
	// http probe: words the page must have too, for a program that answers before it's ready (Jellyfin's start-up
	// page answers /health with "Degraded")
	Contains string `json:"contains,omitempty"`
	Timeout  int    `json:"timeout,omitempty"` // seconds
	Text     string `json:"text,omitempty"`    // manual: what the person does; run: what to do when the command fails
	When     string `json:"when,omitempty"`    // only when an option has a value ("backup_target=usb") or hasn't ("backup_target!=sftp"); in a link, also "provider.id=radicale"
	Once     bool   `json:"once,omitempty"`    // template: write only if dest doesn't exist yet (a starting config the program then owns)

	// ha-expose: share only the entities whose supported features include all these bits, and keep the rest of
	// those kinds away from Assist. Jellyfin makes a media player for every session, also for programs that only
	// use its API (HEMB, Home Assistant itself); only apps that can be told what to play (PLAY_MEDIA, 512) are
	// worth sharing. Home Assistant keeps the features while the app is closed, so a TV's player stays shared.
	Features int `json:"features,omitempty"`

	// api-ensure: make sure one named object exists in a program, through its own API (see APP_STANDARD.md).
	On         string            `json:"on,omitempty"`         // whose API: consumer (default) or provider
	Collection string            `json:"collection,omitempty"` // the list to look in, under the API's base (/downloadclient)
	Match      map[string]string `json:"match,omitempty"`      // fields that identify the object ({"name": "qBittorrent (HEMB)"})
	Schema     string            `json:"schema,omitempty"`     // a list of blank objects to start from (*arr: /downloadclient/schema)
	Pick       map[string]string `json:"pick,omitempty"`       // which blank object ({"implementation": "QBittorrent"})
	Create     string            `json:"create,omitempty"`     // where to send a new one, when it isn't a POST to the collection
	Delete     string            `json:"delete,omitempty"`     // where to delete it, when it isn't DELETE collection/{id}
	Test       string            `json:"test,omitempty"`       // the program's own test call for the object (*arr: /downloadclient/test)
	Absent     bool              `json:"absent,omitempty"`     // make sure it doesn't exist (undo)
	Items      string            `json:"items,omitempty"`      // the answer's field holding the list, when it isn't a bare list (Jellyfin: Items); OneObject when the answer is one object
	Save       map[string]string `json:"save,omitempty"`       // secret option (or login) <- field of the object, kept beside the config
	Flow       string            `json:"flow,omitempty"`       // create through the program's setup flow: create starts it, flow submits each form, filled from data (Music Assistant: /config/flows/submit)

	// http: skip the call when the program already says it's done (a first-run wizard that's complete).
	Unless *Unless `json:"unless,omitempty"`
}

// OneObject is the items value for a program's settings that are one object, not a list (*arr: /config/host): there's
// nothing to match or create, only fields to keep right.
const OneObject = "."

// SelfChecking says whether every step HEMB carries out is an api-ensure step: those check before they change
// anything, so the link's verify is the same steps in check mode and its undo the same steps with absent.
func SelfChecking(steps []Step) bool {
	found := false
	for _, s := range steps {
		switch s.Verb {
		case "manual":
		case "api-ensure":
			found = true
		default:
			return false
		}
	}
	return found
}

// VerifySteps are the read-only checks that a need's link is in place: its verify step, or for a self-checking
// link its api-ensure steps (run in check mode).
func (n Need) VerifySteps() []Step {
	if n.Verify != nil {
		return []Step{*n.Verify}
	}
	if !SelfChecking(n.Link) {
		return nil
	}
	var out []Step
	for _, s := range n.Link {
		if s.Verb == "api-ensure" {
			out = append(out, s)
		}
	}
	return out
}

// UndoSteps are the steps that take a need's link down: its own undo steps, or for a self-checking link its
// api-ensure steps with absent, last made first undone.
func (n Need) UndoSteps() []Step {
	if len(n.Undo) > 0 || !SelfChecking(n.Link) {
		return n.Undo
	}
	var out []Step
	for i := len(n.Link) - 1; i >= 0; i-- {
		if s := n.Link[i]; s.Verb == "api-ensure" {
			s.Absent = true
			out = append(out, s)
		}
	}
	return out
}

// answersOnPort says whether the component offers anything on a port, so there is something to check.
func answersOnPort(c Component) bool {
	for _, e := range c.Provides {
		if e.Port != 0 {
			return true
		}
	}
	return false
}

// Applies says whether the step runs with these vars (its when condition, if any, holds).
func (s Step) Applies(vars map[string]string) bool { return applies(s.When, vars) }

// Applies reports whether the option is asked for these answers (its when, like vpn=true, holds).
func (o Option) Applies(vars map[string]string) bool { return applies(o.When, vars) }

func applies(when string, vars map[string]string) bool {
	if when == "" {
		return true
	}
	is := func(on string) string {
		if vars[SecretIsSet(on)] != "" {
			return "set"
		}
		return vars[on]
	}
	if on, val, ok := strings.Cut(when, "!="); ok {
		return is(on) != val
	}
	on, val, _ := strings.Cut(when, "=")
	return is(on) == val
}

// SecretIsSet is the var that says a secret option has a value, for conditions like web_password=set. Its name is
// one no template can spell, like the secret's own, so a condition never puts anything about a secret in a file.
func SecretIsSet(option string) string { return "\x00set:" + option }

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
	List        []Component
	Topics      []Topic       // the help topics (help/topics.json), in the order they're listed
	Connections []Connection  // the connection templates (connections/*.json), by id
	Voice       VoiceProfiles // the voice engine profiles (voice/profiles.json)
	Devices     Devices       // speakers, TVs and Cast devices HEMB recognizes (devices/integrations.json)
	Tools       []Tool        // the tools hemb migrate runs once (migrate/*.json)
	byID        map[string]int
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
	topics, err := loadTopics(fsys)
	if err != nil {
		return nil, err
	}
	cat.Topics = topics
	conns, err := loadConnections(fsys)
	if err != nil {
		return nil, err
	}
	cat.Connections = conns
	if err := cat.applyModules(); err != nil {
		return nil, err
	}
	if err := cat.applyConnections(); err != nil {
		return nil, err
	}
	if cat.Voice, err = loadVoice(fsys); err != nil {
		return nil, err
	}
	if cat.Devices, err = loadDevices(fsys); err != nil {
		return nil, err
	}
	if cat.Tools, err = loadTools(fsys); err != nil {
		return nil, err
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
	"ha-expose": true, "ha-address": true, "wait-for": true, "test": true, "manual": true, "api-ensure": true}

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
		if s.Contains != "" && s.Probe != "http" {
			bad(c, "%s: contains is for an http probe", where)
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
		if (s.Verb == "ha-expose") != (len(s.Expose) > 0) || (s.Verb == "ha-expose" && s.Domain == "") {
			bad(c, "%s: ha-expose needs a domain (the integration) and expose (entity domains); expose is only for ha-expose", where)
		}
		if s.Features < 0 || (s.Features > 0 && s.Verb != "ha-expose") {
			bad(c, "%s: features is only for ha-expose, as supported-feature bits", where)
		}
		if s.Verb == "api-ensure" {
			if !strings.HasPrefix(s.Collection, "/") || (len(s.Match) == 0) != (s.Items == OneObject) {
				bad(c, "%s: api-ensure needs a collection (starting with /) and match fields (no match for one object: items %q)", where, OneObject)
			}
			if s.Items == OneObject && (len(s.Data) == 0 || s.Schema != "" || s.Body != "" || s.Create != "" || s.Delete != "" || s.Absent || s.Flow != "") {
				bad(c, "%s: one object (items %q) is always there, so it only takes data", where, OneObject)
			}
			if s.On != "" && s.On != "consumer" && s.On != "provider" {
				bad(c, "%s: on must be consumer or provider", where)
			}
			if (s.Schema == "") != (len(s.Pick) == 0) {
				bad(c, "%s: schema and pick go together", where)
			}
			if s.On != "provider" && c.Login == nil {
				bad(c, "%s: api-ensure on %s needs a login in its manifest (how HEMB uses its API)", where, c.ID)
			}
			if s.Flow != "" && (!strings.HasPrefix(s.Flow, "/") || s.Create == "" || s.Schema != "" || len(s.Save) > 0) {
				bad(c, "%s: flow (starting with /) needs create (the call that starts the flow), and no schema or save", where)
			}
		}
		if s.Verb != "api-ensure" && (s.On != "" || s.Collection != "" || len(s.Match) > 0 || s.Schema != "" || s.Test != "" || s.Absent || s.Items != "" || len(s.Save) > 0 || s.Flow != "") {
			bad(c, "%s: on, collection, match, schema, test, absent, items, save and flow are for api-ensure steps", where)
		}
		if s.Verb == "ha-address" && s.URL == "" {
			bad(c, "%s: ha-address needs url (the address devices reach Home Assistant at)", where)
		}
		if s.Unless != nil && (s.Verb != "http" || s.Unless.URL == "" || s.Unless.Field == "") {
			bad(c, "%s: unless is for http steps, with a url and a field", where)
		}
		for name := range s.Save {
			ok := name == "login" && c.Login != nil
			for _, o := range c.Options {
				ok = ok || (o.Name == name && o.Type == "secret")
			}
			if !ok || s.On == "provider" {
				bad(c, "%s: save %q must name one of %s's secret options, or login", where, name, c.ID)
			}
		}
		if s.Once && s.Verb != "template" {
			bad(c, "%s: once is for template steps", where)
		}
		if s.When != "" {
			cond := strings.Replace(s.When, "!=", "=", 1)
			on, val, ok := strings.Cut(cond, "=")
			// a link step can also depend on which program is the provider: "provider.id=radicale"
			_, isComponent := cat.Get(val)
			known := on == "provider.id" && isComponent
			for _, o := range c.Options {
				known = known || o.Name == on
				if o.Name == on && o.Type == "secret" && val != "set" {
					bad(c, "%s: when can only ask whether the secret %s is set (%s=set or %s!=set), never its value", where, on, on, on)
				}
			}
			if !ok || val == "" || !known {
				bad(c, "%s: when must name one of the component's options and a value, like backup_target=usb, or provider.id and a program", where)
			}
		}
	}
	errs = append(errs, cat.validateHelp()...)
	errs = append(errs, cat.validateConnections()...)
	errs = append(errs, cat.validateVoice()...)
	errs = append(errs, cat.validateDevices()...)
	errs = append(errs, cat.validateTransfer()...)
	errs = append(errs, cat.validateAccounts()...)
	errs = append(errs, cat.validateModules()...)
	for _, c := range cat.List {
		if c.Name == "" || c.What == "" || c.Category == "" {
			bad(c, "name, what and category are required")
		}
		if c.Category != "" && !Categories[c.Category] {
			bad(c, "unknown category %q (one of: hub, device, voice, media, music, photos, books, tv, automation, downloads, home, files, backup, system)", c.Category)
		}
		if Tiers[c.Tier] == "" {
			bad(c, "tier must be one of %s, not %q", strings.Join(TierOrder, ", "), c.Tier)
		}
		errs = append(errs, validateResources(c)...)
		errs = append(errs, validateGuest(c)...)
		for _, u := range c.BootUnits {
			if !bootUnit.MatchString(u) {
				bad(c, "boot_units: %q isn't a systemd unit name (like echo-stt-bridge or echo-stt-bridge.service)", u)
			}
		}
		if installs(c) && answersOnPort(c) {
			// A program with no port (Diun only sends notices) has nothing to probe, and nothing waits for it.
			if c.Check == nil {
				bad(c, "installed by HEMB and answers on a port, so it needs a check (how HEMB tells it's up)")
			}
			started, waited := false, false
			for _, s := range c.Install {
				started = started || s.Verb == "install"
				waited = waited || (started && s.Verb == "wait-for")
			}
			if !waited {
				bad(c, "install: a wait-for step must follow the install step, so later steps and links don't run before it answers")
			}
		}
		for i, s := range c.Install {
			checkStep(c, fmt.Sprintf("install[%d]", i), s)
		}
		for i, s := range c.Remove {
			checkStep(c, fmt.Sprintf("remove[%d]", i), s)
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
		if l := c.Login; l != nil {
			if l.Header == "" || !strings.HasPrefix(l.Path, "/") || l.Where == "" {
				bad(c, "login: header, path (starting with /) and where are required")
			}
			if l.Format != "" && !strings.Contains(l.Format, "{key}") {
				bad(c, "login: format must contain {key}")
			}
			if ss := l.Session; ss != nil && (!strings.HasPrefix(ss.Path, "/") || ss.Body == "" || ss.Token == "") {
				bad(c, "login: session needs a path, a body and the token field")
			}
			if l.Base != "" && !strings.HasPrefix(l.Base, "/") {
				bad(c, "login: base must start with /")
			}
			if l.RPC != "" && !strings.HasPrefix(l.RPC, "/") {
				bad(c, "login: rpc must start with /")
			}
			if l.Secret != "" {
				ok := false
				for _, o := range c.Options {
					ok = ok || (o.Name == l.Secret && o.Type == "secret" && o.Generate)
				}
				if !ok {
					bad(c, "login: secret %q must name a generated secret option", l.Secret)
				}
			}
		}
		switch c.Network.Mode {
		case "", "bridge":
		case "host":
			if c.Network.Why == "" {
				bad(c, "network: host mode needs a why (what finds or announces devices)")
			}
		default:
			bad(c, "network: mode must be bridge or host, not %q", c.Network.Mode)
		}
		for i, s := range c.Install {
			if s.Verb != "install" {
				continue
			}
			b, err := c.File(s.File)
			if err != nil {
				continue
			}
			cf, err := ParseCompose(string(b))
			if err != nil {
				bad(c, "install[%d]: %s: %v", i, s.File, err)
				continue
			}
			hostMode, hostPorts := false, false
			for _, svc := range cf.Services {
				if svc.NetworkMode == "host" {
					hostMode = true
					hostPorts = hostPorts || svc.Ports > 0
				}
			}
			switch {
			case hostMode && !c.HostNetwork():
				bad(c, "install[%d]: %s uses network_mode: host; say so in the manifest (network.mode host, with a why)", i, s.File)
			case !hostMode && c.HostNetwork():
				bad(c, "install[%d]: the manifest says host network, but %s has no network_mode: host", i, s.File)
			case hostPorts:
				bad(c, "install[%d]: %s: ports: does nothing with network_mode: host", i, s.File)
			}
		}
		seenOpt := map[string]bool{}
		for _, o := range c.Options {
			where := "option " + o.Name
			switch {
			case !optName.MatchString(o.Name):
				bad(c, "%s: name must be lowercase letters, digits and _", where)
			case o.Name == "login":
				bad(c, "%s: login is reserved for the API key hemb login saves", where)
			case seenOpt[o.Name]:
				bad(c, "%s: listed twice", where)
			case !OptionTypes[o.Type]:
				bad(c, "%s: unknown type %q", where, o.Type)
			case o.Label == "":
				bad(c, "%s: needs a label (the question)", where)
			case o.Type == "choice" && !contains(o.Choices, o.Default):
				bad(c, "%s: default %q is not one of the choices", where, o.Default)
			case o.Type == "bool" && o.Default != "true" && o.Default != "false":
				bad(c, "%s: bool default must be true or false", where)
			case o.Type == "secret" && !envName.MatchString(o.Env):
				bad(c, "%s: a secret needs env (an UPPER_CASE variable name)", where)
			case o.Required && (o.Type != "secret" || o.Generate):
				bad(c, "%s: required is for secrets the person sets", where)
			case o.Type == "secret" && o.Default != "":
				bad(c, "%s: a secret can't have a default (it would be in the repo)", where)
			}
			if o.When != "" {
				on, val, ok := strings.Cut(o.When, "=")
				if !ok || val == "" || !seenOpt[on] {
					bad(c, "%s: when must name an earlier option and a value, like vpn=true", where)
				}
			}
			seenOpt[o.Name] = true
			for val, f := range o.Overlay {
				if _, err := c.File(f); err != nil {
					bad(c, "%s: overlay file %q for %q missing", where, f, val)
				}
				if o.Type == "choice" && !contains(o.Choices, val) {
					bad(c, "%s: overlay for %q, which isn't a choice", where, val)
				}
			}
		}
		for _, e := range c.Provides {
			if e.Kind == "" || e.Protocol == "" {
				bad(c, "provides: kind and protocol are required")
			}
		}
		for _, n := range c.Needs {
			if n.From != "" {
				if _, ok := cat.Get(n.From); !ok {
					bad(c, "needs %s/%s from %s, which isn't in the catalog", n.Kind, n.Protocol, n.From)
				}
			}
			if len(cat.Providers(n.Kind, n.Protocol)) == 0 {
				bad(c, "needs %s/%s but no component provides it", n.Kind, n.Protocol)
			}
			for i, s := range n.Link {
				checkStep(c, fmt.Sprintf("needs %s link[%d]", n.Kind, i), s)
			}
			if n.Verify != nil && n.Verify.Verb == "api-ensure" {
				checkStep(c, fmt.Sprintf("needs %s verify", n.Kind), *n.Verify)
			} else if n.Verify != nil && !Probes[n.Verify.Probe] {
				bad(c, "needs %s verify: unknown probe %q", n.Kind, n.Verify.Probe)
			}
			for i, s := range n.Undo {
				checkStep(c, fmt.Sprintf("needs %s undo[%d]", n.Kind, i), s)
			}
			for i, s := range n.Link {
				if s.Verb != "api-ensure" || s.On != "provider" {
					continue
				}
				for _, p := range cat.Providers(n.Kind, n.Protocol) {
					if p.Login == nil {
						bad(c, "needs %s link[%d]: api-ensure on the provider, but %s has no login", n.Kind, i, p.ID)
					}
				}
			}
			if n.Template == "" && linkAutomated(n.Link) && !hasHAIntegration(n.Link) && !SelfChecking(n.Link) {
				if n.Verify == nil {
					bad(c, "needs %s/%s: the link is automatic, so it needs verify", n.Kind, n.Protocol)
				}
				if len(n.Undo) == 0 {
					bad(c, "needs %s/%s: the link is automatic, so it needs undo", n.Kind, n.Protocol)
				}
			}
		}
	}
	return errs
}

// validateResources checks a component's resource figures. Every app HEMB installs must give its typical and
// peak memory, processor use, starting disk and graphics need, so the plan and setup can weigh it.
var bootUnit = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_.@-]*$`)

func validateResources(c Component) []error {
	var errs []error
	bad := func(format string, a ...any) {
		errs = append(errs, fmt.Errorf("%s: requires: %s", c.ID, fmt.Sprintf(format, a...)))
	}
	r := c.Requires
	if installs(c) {
		if r.RAMMB <= 0 || r.RAMPeakMB <= 0 || r.CPU == "" || r.DiskMB <= 0 || r.GPU == "" {
			bad("an app HEMB installs needs ram_mb, ram_peak_mb, cpu, disk_mb and gpu (docs/writing-components.md, Resources)")
		}
		if r.Grows == "" {
			bad("an app HEMB installs needs grows: what makes its state bigger over time")
		}
	}
	if r.RAMPeakMB > 0 && r.RAMPeakMB < r.RAMMB {
		bad("ram_peak_mb (%d) is below ram_mb (%d)", r.RAMPeakMB, r.RAMMB)
	}
	if r.CPU != "" && !contains(CPULevels, r.CPU) {
		bad("cpu must be one of %s, not %q", strings.Join(CPULevels, ", "), r.CPU)
	}
	if r.GPU != "" && !contains(GPUNeeds, r.GPU) {
		bad("gpu must be one of %s, not %q", strings.Join(GPUNeeds, ", "), r.GPU)
	}
	if r.RAMLimitMB != nil && *r.RAMLimitMB != 0 && *r.RAMLimitMB < r.RAMPeakMB {
		bad("ram_limit_mb (%d) is below ram_peak_mb (%d): the app would be killed at its normal peak", *r.RAMLimitMB, r.RAMPeakMB)
	}
	if c.Profile != "" && Profiles[c.Profile] == "" {
		bad("profile must be one of interactive, streaming, normal, background, not %q", c.Profile)
	}
	for i, w := range r.When {
		on, val, ok := strings.Cut(w.If, "=")
		opt, known := c.Option(on)
		if !ok || val == "" || !known {
			bad("when[%d]: if must name one of the component's options and a value, like machine_learning=true", i)
			continue
		}
		if opt.Type == "choice" && !contains(opt.Choices, val) {
			bad("when[%d]: %q isn't one of %s's choices", i, val, on)
		}
		if w.CPU != "" && !contains(CPULevels, w.CPU) {
			bad("when[%d]: cpu must be one of %s", i, strings.Join(CPULevels, ", "))
		}
		if peak := w.RAMPeakMB; peak == 0 && w.RAMMB > r.RAMPeakMB || peak > 0 && peak < w.RAMMB {
			bad("when[%d]: its ram_peak_mb must be given and not below its ram_mb", i)
		}
	}
	return errs
}
