// Package config is the one settings file (hemb.json; where it lives: internal/paths): which components make up this home,
// where each one runs, and the few values install steps need. The web setup writes it; everything reads it.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/paths"
)

type Config struct {
	ServerName string `json:"server_name"`
	ServerIP   string `json:"server_ip"` // this machine's address on the home network
	TZ         string `json:"tz"`
	PUID       int    `json:"puid"`
	PGID       int    `json:"pgid"`
	DataDir    string `json:"data_dir"`  // app data for components HEMB installs
	MediaDir   string `json:"media_dir"` // movies, tv, music, photos
	// DownloadsDir is where download clients put files. Keep it beside media_dir (same parent, same disk):
	// programs see that parent as /data, so a finished download is moved or hardlinked into the library
	// instantly instead of copied.
	DownloadsDir string            `json:"downloads_dir,omitempty"`
	StackDir     string            `json:"stack_dir"` // compose files HEMB writes
	HA           HomeAssistant     `json:"home_assistant"`
	Home         *Home             `json:"home,omitempty"` // what setup was told about this home
	Components   []Instance        `json:"components"`
	Vars         map[string]string `json:"vars,omitempty"`      // extra values for templates
	Practices    *Practices        `json:"practices,omitempty"` // optional server practices (practices.go); missing = safe defaults
	Voice        *Voice            `json:"voice,omitempty"`     // the wizard's voice assistant answers (voice.go); missing = not asked yet
	// Machines are what the family knows about the other machines apps run on, by the host written in components
	// (an address or a name): what each one is, and how to turn it back on after a power cut (machines.go).
	Machines map[string]Machine `json:"machines,omitempty"`
	// Shares are folders on a NAS mounted on this machine for the apps (shares.go). Other machines' shares are in
	// their machines entry.
	Shares []Share `json:"shares,omitempty"`
	// Proxmox is the Proxmox VE host or cluster HEMB may read (and later create guests on): proxmox.go.
	Proxmox *Proxmox `json:"proxmox,omitempty"`

	path string // the file it was loaded from (relative paths in it are relative to its folder)
	who  any    // who changes it (diff.go)
}

type HomeAssistant struct {
	URL       string `json:"url"`        // http://homeassistant.local:8123
	TokenFile string `json:"token_file"` // long-lived access token (HA: Profile > Security); relative = beside hemb.json
	// ConfigDir is Home Assistant's config folder as this machine sees it: a mounted Samba share of Home Assistant
	// OS's config, or the folder a Home Assistant container keeps it in. Empty: HEMB can't write HA's files.
	ConfigDir string `json:"config_dir,omitempty"`
	// Packages are the Home Assistant packages HEMB installs into ConfigDir/packages and keeps current (names from
	// home-assistant/packages, like "awexa"; "*" for all of them).
	Packages []string `json:"packages,omitempty"`
	// Later: there is no Home Assistant yet, and the person will install it later (the wizard's Smart home step);
	// what needs it waits until it is linked.
	Later bool `json:"later,omitempty"`
}

// Home is what the person told setup about this home. HEMB never guesses these: it asks, and only scans
// the networks listed here (or named on the command line).
type Home struct {
	Kind     string   `json:"kind"`               // fresh, existing, reinstall, other
	Note     string   `json:"note,omitempty"`     // their words, for "other" or anything worth keeping
	Layout   string   `json:"layout,omitempty"`   // one network, several networks (VLANs, guest, IoT), not sure
	Networks []string `json:"networks,omitempty"` // networks HEMB may look on, like 192.168.1.0/24
	Devices  []string `json:"devices,omitempty"`  // what's in the home, in their terms
	// Platform is what HEMB runs on, as the person answered (a detected hint only prefills it): computer (its own
	// machine), proxmox (a Proxmox VE host or a guest on one), vm (a VM or container on another system), nas, other.
	Platform string `json:"platform,omitempty"`
	// PlatformDetail is which one, in their words or from the list: Synology, Hyper-V, Unraid...
	PlatformDetail string `json:"platform_detail,omitempty"`
}

// HomePlatforms are the values of Home.Platform (not a machine's platform: that is the OS, see Platforms).
var HomePlatforms = []string{"computer", "proxmox", "vm", "nas", "other"}

// Instance is one component in this home: which one, and where it runs.
type Instance struct {
	ID      string            `json:"id"`
	Host    string            `json:"host,omitempty"`    // empty or "local": this machine
	URL     string            `json:"url,omitempty"`     // an existing program's full address, when it isn't plain http on its usual port: https://nas.lan:8920/jellyfin
	Install bool              `json:"install,omitempty"` // HEMB installs it here (otherwise it already exists)
	Stack   string            `json:"stack,omitempty"`   // the Compose project it runs in, found by hemb stacks: HEMB connects to it and never changes that stack
	Use     map[string]string `json:"use,omitempty"`     // pick a provider for a need: {"tts": "piper"}
	Ports   map[string]int    `json:"ports,omitempty"`   // move an endpoint: {"stt": 10301}
	Vars    map[string]string `json:"vars,omitempty"`
}

func (i Instance) Local() bool { return (i.Host == "" || i.Host == "local") && i.URL == "" }

// InstallsHere: HEMB installs it on this machine (Install on another machine goes through that machine's agent).
func (i Instance) InstallsHere() bool { return i.Install && i.Local() }

// ParsedURL is the instance's url, or nil when it has none (or it doesn't parse: Validate reports that).
func (i Instance) ParsedURL() *url.URL {
	if i.URL == "" {
		return nil
	}
	u, err := url.Parse(i.URL)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	return u
}

func Default() Config {
	host, _ := os.Hostname()
	return Config{
		ServerName: host, TZ: "America/Chicago", PUID: 1000, PGID: 1000,
		DataDir: "/srv/hemb", MediaDir: "/srv/hemb/media", DownloadsDir: "/srv/hemb/downloads", StackDir: "/opt/hemb/stack",
		HA: HomeAssistant{URL: "http://homeassistant.local:8123", TokenFile: "ha-token"},
	}
}

func Load(path string) (Config, error) {
	c := Default()
	c.path = path
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, c.Validate()
}

func (c Config) Save(path string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	old, err := Load(path)
	if err := atomicfile.Write(path, append(b, '\n'), 0o600); err != nil {
		return err
	}
	if Changed != nil {
		if errors.Is(err, os.ErrNotExist) {
			old = Config{} // the first setup: everything in it is new
		}
		if d := Diff(old, c); len(d) > 0 {
			Changed(c, d, "")
		}
	}
	return nil
}

func (c Config) Validate() error {
	var errs []string
	for name, p := range map[string]string{"data_dir": c.DataDir, "media_dir": c.MediaDir, "stack_dir": c.StackDir} {
		if !filepath.IsAbs(p) && !strings.HasPrefix(p, "/") { // Linux-style paths are fine in a config edited on Windows
			errs = append(errs, name+" must be an absolute path")
		}
	}
	seen := map[string]bool{}
	for _, in := range c.Components {
		if in.ID == "" {
			errs = append(errs, "a component has no id")
		}
		if seen[in.ID] {
			errs = append(errs, "component "+in.ID+" listed twice")
		}
		seen[in.ID] = true
		if in.Stack != "" && in.Install {
			errs = append(errs, "component "+in.ID+": it runs in the Compose project "+in.Stack+", which HEMB doesn't change: remove install or stack")
		}
		if in.Install && !in.Local() && in.URL == "" {
			if m, ok := c.MachineFor(in.Host); !ok || !m.Paired() {
				errs = append(errs, "component "+in.ID+": HEMB installs on "+in.Host+" only once that machine is paired (run hemb agent there, then hemb machine pair "+in.Host+" <code>); or remove host or install")
			}
		}
		if in.URL != "" {
			u, err := url.Parse(in.URL)
			switch {
			case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "":
				errs = append(errs, "component "+in.ID+": url must be a full address like https://nas.lan:8920/jellyfin")
			case in.Install:
				errs = append(errs, "component "+in.ID+": url is for a program HEMB connects to, not one it installs")
			case u.User != nil:
				errs = append(errs, "component "+in.ID+": no login in the url; save it with hemb login "+in.ID)
			}
		}
	}
	errs = append(errs, c.Practices.validate()...)
	errs = append(errs, c.Voice.validate()...)
	errs = append(errs, c.validateMachines()...)
	errs = append(errs, validateShares("", c.Shares)...)
	errs = append(errs, c.Proxmox.validateShares()...)
	errs = append(errs, c.Proxmox.validateBackup()...)
	errs = append(errs, c.Proxmox.validateUSB()...)
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// Token reads the Home Assistant token (empty if not set up yet).
func (c Config) Token() string {
	b, err := os.ReadFile(c.TokenPath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// TokenPath is where the Home Assistant token is read from.
func (c Config) TokenPath() string { return paths.Resolve(c.path, c.HA.TokenFile) }

// Path is the file this config was loaded from.
func (c Config) Path() string { return c.path }

// WithPath sets the file a new config belongs to (for relative paths in it).
func (c Config) WithPath(p string) Config { c.path = p; return c }

// Secrets live in files beside the config (secrets/<component>.<option>, mode 0600): never in hemb.json,
// never in the repo, never in the compose files HEMB writes.
func (c Config) SecretPath(component, option string) string {
	return paths.Resolve(c.path, filepath.Join("secrets", component+"."+option))
}

// Secret reads one; ok is false when it hasn't been set.
func (c Config) Secret(component, option string) (string, bool) {
	b, err := os.ReadFile(c.SecretPath(component, option))
	if err != nil {
		return "", false
	}
	v := strings.TrimSpace(string(b))
	return v, v != ""
}

// SetSecret saves one (mode 0600, folder 0700).
func (c Config) SetSecret(component, option, value string) error {
	if strings.ContainsAny(value, "\r\n") {
		return errors.New("a secret can't contain line breaks")
	}
	p := c.SecretPath(component, option)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	// atomic: a power cut right after a database password is made must not leave an empty file, or the
	// next apply would make a different one than the database was set up with
	old, had := c.Secret(component, option)
	if err := atomicfile.Write(p, []byte(value+"\n"), 0o600); err != nil {
		return err
	}
	if Changed != nil && (!had || old != value) {
		Changed(c, nil, component+": "+strings.ReplaceAll(option, "_", " "))
	}
	return nil
}
