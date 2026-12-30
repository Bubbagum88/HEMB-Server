package web

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"

	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/help"
	"github.com/Bubbagum88/hemb-server/internal/ops"
)

// handleHelp is the Help tab: the catalog's help topics answered by the programs in this home, filtered
// by ?q= when the person searches.
func (s *Server) handleHelp(w http.ResponseWriter, r *http.Request) {
	cfg, configured, err := s.loadConfig()
	var p *engine.Plan
	if err == nil && configured {
		p = engine.Build(cfg, s.Catalog, s.Sys)
	}
	writeJSON(w, help.Search(help.Build(p, s.Catalog), r.URL.Query().Get("q")))
}

// plainValue is what a text option may be set to from the page: option values are written into compose
// files, so nothing that could start a new line, quote or variable.
var plainValue = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@+-]{0,99}$`)

// handleHelpOption changes one install option that a help entry offers ("Change it here"), then applies, so
// the program restarts with it. Only options named in help entries, on programs HEMB installed on this
// machine, and never secrets or folders.
func (s *Server) handleHelpOption(w http.ResponseWriter, r *http.Request) {
	var req struct {
		App   string `json:"app"`
		Name  string `json:"name"`
		Value string `json:"value"`
		// Was is the value the page showed: another one now means someone else changed it meanwhile.
		Was *string `json:"was"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	release, ok := s.editLock(w)
	if !ok {
		return
	}
	defer release()
	cfg, configured, err := s.loadConfig()
	if err != nil || !configured {
		http.Error(w, "finish setup first", http.StatusConflict)
		return
	}
	c, ok := s.Catalog.Get(req.App)
	if !ok {
		http.Error(w, "unknown app", http.StatusBadRequest)
		return
	}
	offered := false
	for _, h := range c.Help {
		offered = offered || h.Option == req.Name
	}
	o, ok := c.Option(req.Name)
	if !ok || !offered || o.Type == "secret" || o.Type == "path" {
		http.Error(w, "that setting can't be changed here", http.StatusBadRequest)
		return
	}
	idx := -1
	var apps []string
	for i, in := range cfg.Components {
		if in.ID == c.ID {
			idx = i
		}
		if in.Install {
			apps = append(apps, in.ID)
		}
	}
	if idx < 0 || !cfg.Components[idx].Install || !cfg.Components[idx].Local() {
		http.Error(w, c.Name+" isn't installed by HEMB on this machine; change it where it runs", http.StatusConflict)
		return
	}
	v := req.Value
	switch o.Type {
	case "choice":
		ok = containsStr(o.Choices, v)
	case "bool":
		ok = v == "true" || v == "false"
	case "number":
		_, err := strconv.Atoi(v)
		ok = err == nil
	default:
		ok = plainValue.MatchString(v)
	}
	if !ok {
		http.Error(w, "not a valid value for "+o.Label, http.StatusBadRequest)
		return
	}
	in := &cfg.Components[idx]
	bare := engine.Node{Instance: *in, Component: c}
	bare.Instance.Vars = nil
	def := (&engine.Plan{Cfg: cfg}).Vars(&bare, nil, nil)[o.Name]
	current := in.Vars[o.Name]
	if current == "" {
		current = def
	}
	if req.Was != nil && *req.Was != current {
		http.Error(w, o.Label+" was changed to "+current+" since this page showed it"+lastChange()+". Nothing was saved: look at it again first", http.StatusConflict)
		return
	}
	if err := ops.FixedChange(cfg, c, o.Name, current, v); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if v == def {
		delete(in.Vars, o.Name)
	} else {
		if in.Vars == nil {
			in.Vars = map[string]string{}
		}
		in.Vars[o.Name] = v
	}
	cfg = cfg.For(s.who(r))
	if err := cfg.Save(s.ConfigPath); err != nil {
		http.Error(w, "couldn't save: "+err.Error(), http.StatusInternalServerError)
		return
	}
	release() // the apply takes the lock itself
	writeJSON(w, s.startApply(s.who(r), apps))
}
