package web

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// The Logins tab's app logins (internal/ops/logins.go). The page only answers the home network and needs the
// access key or a HEMB login, so showing a password there is the same trust as reading it from the server.

// handleLogins lists the apps' logins; ?check=1 signs in to each one with the login HEMB keeps.
func (s *Server) handleLogins(w http.ResponseWriter, r *http.Request) {
	p, err := s.Plan()
	if err != nil {
		writeJSON(w, map[string]any{"logins": []ops.Login{}, "error": err.Error()})
		return
	}
	list := ops.Logins(r.Context(), p, s.Runner, r.URL.Query().Get("check") != "")
	if list == nil {
		list = []ops.Login{}
	}
	writeJSON(w, map[string]any{"logins": list})
}

// handleLoginReveal answers one app's user name and password (the Show button).
func (s *Server) handleLoginReveal(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	p, err := s.Plan()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	user, pw, err := ops.Reveal(p, req.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	events.Record(s.who(r), events.Event{Kind: events.Access, Level: "info", Text: "looked at the saved password of " + req.ID})
	writeJSON(w, map[string]string{"user": user, "password": pw})
}

// handleLoginChange changes logins as a background job, like an apply: change each app's login (or save the one
// the person set by hand), apply so apps and links take it, then check each new login.
func (s *Server) handleLoginChange(w http.ResponseWriter, r *http.Request) {
	var ch ops.LoginChange
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&ch); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if len(ch.IDs) == 0 {
		http.Error(w, "pick at least one app", http.StatusBadRequest)
		return
	}
	if ch.Password == "" && !ch.Generate {
		http.Error(w, "type a password, or let HEMB make one", http.StatusBadRequest)
		return
	}
	if ch.Tell {
		ch.Generate = false
	}
	apply := s.runApply
	if cfg, err := config.Load(s.ConfigPath); err == nil && clusterMode(cfg) {
		apply = s.runCluster
	}
	run := func(ctx context.Context, step func(ops.StepResult)) []ops.StepResult {
		p, err := s.Plan()
		if err != nil {
			sr := ops.StepResult{Component: "hemb", Label: "logins", Outcome: verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}}
			step(sr)
			return []ops.StepResult{sr}
		}
		p.Cfg = p.Cfg.For(events.From(ctx))
		changed, out := ops.ChangeLogins(ctx, p, s.Runner, ch, step)
		if len(changed) == 0 {
			return out
		}
		out = append(out, apply(ctx, step)...)
		if p, err = s.Plan(); err == nil {
			out = append(out, ops.CheckChanged(ctx, p, s.Runner, changed, step)...)
		}
		return out
	}
	writeJSON(w, s.startJob(s.who(r), ch.IDs, "apply", run))
}
