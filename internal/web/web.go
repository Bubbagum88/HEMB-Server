// Package web serves HEMB's page: the map of this home's components and the routes between them, each
// tested, with the settings page of whatever needs fixing one click away.
package web

import (
	"context"
	_ "embed"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

//go:embed index.html
var page []byte

// LastApplyFile holds the results of the last `hemb apply` (the "needs you" list comes from it).
var LastApplyFile = "/var/lib/hemb/last-apply.json"

type Server struct {
	Plan       func() (*engine.Plan, error) // rebuilt each check, so config edits show up
	Runner     *verbs.Runner
	Catalog    *catalog.Catalog
	Sys        sysinfo.Info
	Version    string
	ConfigPath string // served at /api/mesh so a reinstall elsewhere can pick this home up

	mu     sync.Mutex
	report *ops.Report
	plan   *engine.Plan
	busy   sync.Mutex
}

type catalogEntry struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
	What     string `json:"what"`
	InHome   bool   `json:"in_home"`
	Fit      string `json:"fit"` // empty: fits
	Provides string `json:"provides"`
}

func (s *Server) check(ctx context.Context) {
	if !s.busy.TryLock() {
		return
	}
	defer s.busy.Unlock()
	p, err := s.Plan()
	if err != nil {
		events.Add("failed", "config: "+err.Error())
		return
	}
	rep := ops.Check(ctx, p, s.Runner)
	s.mu.Lock()
	prev := s.report
	s.report, s.plan = &rep, p
	s.mu.Unlock()
	// log routes that changed state since the last check
	was := map[string]bool{}
	if prev != nil {
		for _, r := range prev.Routes {
			was[r.Name] = r.OK
		}
	}
	for _, r := range rep.Routes {
		if ok, seen := was[r.Name]; !seen || ok != r.OK {
			if r.OK {
				events.Add("ok", "working: "+r.Name)
			} else {
				events.Add("broken", r.Name+": "+r.BrokenAt)
			}
		}
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; font-src https://fonts.gstatic.com; script-src 'self' 'unsafe-inline'")
		_, _ = w.Write(page)
	})
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		rep, p := s.report, s.plan
		s.mu.Unlock()
		inHome := map[string]bool{}
		name := ""
		if p != nil {
			name = p.Cfg.ServerName
			for _, n := range p.Nodes {
				inHome[n.Component.ID] = true
			}
		}
		var cat []catalogEntry
		for _, c := range s.Catalog.List {
			e := catalogEntry{ID: c.ID, Name: c.Name, Category: c.Category, What: c.What, InHome: inHome[c.ID]}
			if c.Requires.X86V2 && !s.Sys.X86V2() {
				e.Fit = "needs a newer processor than this one"
			} else if c.Requires.RAMMB > 0 && s.Sys.RAMMB > 0 && c.Requires.RAMMB > s.Sys.RAMMB/2 {
				e.Fit = "heavy for this machine"
			}
			for i, ep := range c.Provides {
				if i > 0 {
					e.Provides += ", "
				}
				e.Provides += ep.Kind
			}
			cat = append(cat, e)
		}
		var apply any
		if b, err := os.ReadFile(LastApplyFile); err == nil {
			_ = json.Unmarshal(b, &apply)
		}
		writeJSON(w, map[string]any{"server": name, "version": s.Version, "machine": s.Sys, "report": rep,
			"events": events.Recent(40), "catalog": cat, "last_apply": apply})
	})
	// /api/mesh hands this home's config to another HEMB (reinstall or a second machine). The config
	// holds addresses and choices, never secrets: the Home Assistant token is a separate file.
	mux.HandleFunc("/api/mesh", func(w http.ResponseWriter, r *http.Request) {
		b, err := os.ReadFile(s.ConfigPath)
		if err != nil || !json.Valid(b) {
			http.Error(w, "no config", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"hemb": s.Version, "machine": s.Sys.Hostname, "config": json.RawMessage(b)})
	})
	mux.HandleFunc("/api/check", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		s.check(ctx)
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

// Run serves the page and re-checks every route every interval.
func (s *Server) Run(ctx context.Context, listen string, every time.Duration) error {
	go func() {
		s.check(ctx)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.check(ctx)
			}
		}
	}()
	srv := &http.Server{Addr: listen, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	log.Printf("HEMB page on http://%s", listen)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
