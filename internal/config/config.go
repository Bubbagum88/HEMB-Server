// Package config is the one settings file (hemb.json; where it lives: internal/paths): which components make up this home,
// where each one runs, and the few values install steps need. The web setup writes it; everything reads it.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/paths"
)

type Config struct {
	ServerName string            `json:"server_name"`
	ServerIP   string            `json:"server_ip"` // this machine's address on the home network
	TZ         string            `json:"tz"`
	PUID       int               `json:"puid"`
	PGID       int               `json:"pgid"`
	DataDir    string            `json:"data_dir"`  // app data for components HEMB installs
	MediaDir   string            `json:"media_dir"` // movies, tv, music, photos
	StackDir   string            `json:"stack_dir"` // compose files HEMB writes
	HA         HomeAssistant     `json:"home_assistant"`
	Components []Instance        `json:"components"`
	Vars       map[string]string `json:"vars,omitempty"` // extra values for templates

	path string // the file it was loaded from (relative paths in it are relative to its folder)
}

type HomeAssistant struct {
	URL       string `json:"url"`        // http://homeassistant.local:8123
	TokenFile string `json:"token_file"` // long-lived access token (HA: Profile > Security); relative = beside hemb.json
}

// Instance is one component in this home: which one, and where it runs.
type Instance struct {
	ID      string            `json:"id"`
	Host    string            `json:"host,omitempty"`    // empty or "local": this machine
	Install bool              `json:"install,omitempty"` // HEMB installs it here (otherwise it already exists)
	Use     map[string]string `json:"use,omitempty"`     // pick a provider for a need: {"tts": "piper"}
	Ports   map[string]int    `json:"ports,omitempty"`   // move an endpoint: {"stt": 10301}
	Vars    map[string]string `json:"vars,omitempty"`
}

func (i Instance) Local() bool { return i.Host == "" || i.Host == "local" }

func Default() Config {
	host, _ := os.Hostname()
	return Config{
		ServerName: host, TZ: "America/Chicago", PUID: 1000, PGID: 1000,
		DataDir: "/srv/hemb", MediaDir: "/srv/hemb/media", StackDir: "/opt/hemb/stack",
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
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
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
		if in.Install && !in.Local() {
			errs = append(errs, "component "+in.ID+": install is only for this machine (remove host or install)")
		}
	}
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
