package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/hapkg"
)

// Home Assistant's packages (HEMB's voice phrases) on this machine, for the controller. The controller names
// packages, never a folder: the agent only touches packages/<name>.yaml of the Home Assistant it installed itself,
// and tells how configuration.yaml includes them without sending the file, which can hold passwords.

// HAConfigDir is the config folder of the Home Assistant HEMB installs on the machine cfg describes: the /config
// volume in catalog/components/home-assistant/compose.yaml.
func HAConfigDir(cfg config.Config) string { return filepath.Join(cfg.DataDir, "home-assistant") }

type haPackages struct {
	Include   hapkg.Include     `json:"include,omitempty"`
	NotConfig bool              `json:"not_config,omitempty"` // hapkg.ErrNotConfig
	Files     map[string][]byte `json:"files"`                // null: not there (read), remove it (write)
}

// serveHAPackages answers GET ?names=a,b (what's there) and POST (put files in place).
func (s *Server) serveHAPackages(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.Load(s.ConfigPath())
	here := false
	if err == nil {
		for _, in := range cfg.Components {
			here = here || (in.ID == "home-assistant" && in.InstallsHere())
		}
	}
	if !here {
		http.Error(w, "HEMB didn't install Home Assistant on this machine", http.StatusConflict)
		return
	}
	dir := hapkg.Dir(HAConfigDir(cfg))
	ans := haPackages{Files: map[string][]byte{}}
	switch r.Method {
	case http.MethodGet:
		var names []string
		if q := r.URL.Query().Get("names"); q != "" {
			names = strings.Split(q, ",")
		}
		var have map[string][]byte
		if ans.Include, have, err = dir.Read(r.Context(), names); err == nil {
			ans.Files = have
		}
	case http.MethodPost:
		var req haPackages
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Files) == 0 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		err = dir.Write(r.Context(), req.Files)
	default:
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
		return
	}
	if errors.Is(err, hapkg.ErrNotConfig) {
		ans.NotConfig, err = true, nil
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, ans)
}

// Read is hapkg.Folder for the Home Assistant on the agent's machine.
func (c *Client) Read(ctx context.Context, names []string) (hapkg.Include, map[string][]byte, error) {
	ans, err := c.haPackages(ctx, http.MethodGet, "?names="+url.QueryEscape(strings.Join(names, ",")), nil)
	return ans.Include, ans.Files, err
}

// Write is hapkg.Folder for the Home Assistant on the agent's machine.
func (c *Client) Write(ctx context.Context, files map[string][]byte) error {
	_, err := c.haPackages(ctx, http.MethodPost, "", haPackages{Files: files})
	return err
}

func (c *Client) haPackages(ctx context.Context, method, query string, body any) (haPackages, error) {
	var ans haPackages
	resp, err := c.do(ctx, method, "/v1/ha/packages"+query, body)
	var old notFound
	if errors.As(err, &old) {
		return ans, errors.New("the HEMB agent there is too old for this: run hemb machine update")
	} else if err != nil {
		return ans, err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&ans); err != nil {
		return ans, err
	}
	if ans.NotConfig {
		return ans, hapkg.ErrNotConfig
	}
	return ans, nil
}
