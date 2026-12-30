// Package web serves HEMB's page: the map of this home's components and the routes between them, each
// tested, with the settings page of whatever needs fixing one click away.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/changelock"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/journal"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/scan"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

//go:embed index.html
var page []byte

//go:embed setup.html
var setupPage []byte

// staticFiles are the page's fonts (served here, not from a font CDN: a home network may have no internet) and icon.
//
//go:embed fonts/fonts.css fonts/*.woff2 fonts/OFL-*.txt fonts/favicon.svg
var staticFiles embed.FS

const csp = "default-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; script-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; form-action 'self'"

// LastApplyFile holds the results of the last `hemb apply` (the "needs you" list comes from it).
var LastApplyFile = "/var/lib/hemb/last-apply.json"

type Server struct {
	Plan       func() (*engine.Plan, error) // rebuilt each check, so config edits show up
	Runner     *verbs.Runner
	Catalog    *catalog.Catalog
	Sys        sysinfo.Info
	Version    string
	ConfigPath string // served at /api/mesh so a reinstall elsewhere can pick this home up
	// Key is the access key every page and API call needs (see auth.go); AllowRemote also answers
	// clients outside the home network.
	Key         string
	AllowRemote bool
	// AuthDir holds the page's login files (web-login, web-sessions; see signin.go); empty: the config's folder.
	AuthDir string
	logins  logins
	// LockPath is the change lock shared with terminal commands and agents (changelock.For); empty: one in the
	// config's state folder.
	LockPath string

	mu     sync.Mutex
	report *ops.Report
	// checking: a check runs now. checkErr: why the last one gave no result, so report is an older one's.
	checking bool
	checkErr string
	looked   string        // changeStamp at the start of the last check
	every    time.Duration // between timed checks (Run)
	plan     *engine.Plan
	busy     sync.Mutex
	apply    applyState
	media    remoteMedia
	cpu      cpuMeter
}

type catalogEntry struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
	What     string `json:"what"`
	InHome   bool   `json:"in_home"`
	Fit      string `json:"fit"` // empty: fits
	Provides string `json:"provides"`
	// Installable: HEMB can install it on this machine (the dashboard's Install button)
	Installable bool `json:"installable"`
	Blocked     bool `json:"blocked,omitempty"`
}

// checkLimit ends a check that hangs, so the next one can start.
const checkLimit = 3 * time.Minute

// check tests everything now. A check already running may have looked before the change this one is for, so it is
// waited for, not taken for this one.
func (s *Server) check(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, checkLimit)
	defer cancel()
	for !s.busy.TryLock() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
	defer s.busy.Unlock()
	s.setChecking(true, s.changeStamp())
	defer s.setChecking(false, "")
	p, err := s.Plan()
	if errors.Is(err, os.ErrNotExist) {
		return // not set up yet: the page shows the setup wizard
	}
	if err != nil {
		if s.checkFailed("HEMB can't read its setup: " + err.Error()) {
			events.Add("failed", "config: "+err.Error())
		}
		return
	}
	rep := ops.Check(ctx, p, s.Runner)
	if ctx.Err() != nil { // cut off half-way: what it hadn't reached would show as broken
		s.checkFailed("the last check was cut off before it finished")
		return
	}
	s.noteRestart(ctx, p.Cfg, rep)
	s.mu.Lock()
	prev := s.report
	s.report, s.plan, s.checkErr = &rep, p, ""
	s.mu.Unlock()
	// log routes that changed state since the last check; the first check after a start says it once for all
	was, working := map[string]bool{}, 0
	if prev != nil {
		for _, r := range prev.Routes {
			was[r.Name] = r.OK
		}
	}
	for _, r := range rep.Routes {
		if r.OK {
			working++
		}
		if ok, seen := was[r.Name]; !seen || ok != r.OK {
			if r.OK && prev == nil {
				continue
			}
			if r.OK {
				events.Add("ok", "working: "+r.Name)
			} else {
				events.Add("broken", r.Name+": "+r.BrokenAt)
			}
		}
	}
	if prev == nil && len(rep.Routes) > 0 {
		events.Add("info", fmt.Sprintf("HEMB started: %d of %d connections work", working, len(rep.Routes)))
	}
}

// noteRestart writes down when this machine started again (a power cut or a reboot) and, once the apps have had
// time to start, whether everything came back by itself.
func (s *Server) noteRestart(ctx context.Context, cfg config.Config, rep ops.Report) {
	rec, restarted, pending := ops.NoteBoot(cfg)
	if restarted {
		events.Add("info", "this machine started again (after a power cut or a restart): checking that everything comes back")
	}
	if !pending || (rep.Recovery != nil && rep.Recovery.Settling) {
		return
	}
	// containers the power cut caught before their first start: nothing else would ever start them
	s.apply.mu.Lock()
	jobRunning := s.apply.Running
	s.apply.mu.Unlock()
	if s.Runner != nil && !jobRunning {
		lock, err := changelock.Acquire(s.lockPath(), "starting containers after a restart")
		if changelock.IsBusy(err) {
			return // a terminal job is changing things: it starts them, and this boot's summary waits for the next check
		}
		defer lock.Release()
		if started := ops.StartNeverStarted(ctx, rep, s.Runner); len(started) > 0 {
			events.Add("done", "after the restart, started "+strings.Join(started, ", ")+": they were made but never started (the power went during their first start)")
		}
	}
	if notBack := ops.NotBack(rep); len(notBack) > 0 {
		events.Add("broken", "after the restart, still not back: "+strings.Join(notBack, ", "))
	} else {
		events.Add("ok", "after the restart, everything came back by itself")
	}
	ops.MarkReported(cfg, rec)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	html := func(w http.ResponseWriter, b []byte) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", csp)
		w.Header().Set("Referrer-Policy", "same-origin") // the page's own forms (Sign out) keep their Origin
		_, _ = w.Write(b)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if _, err := os.Stat(s.ConfigPath); errors.Is(err, os.ErrNotExist) {
			http.Redirect(w, r, "/setup", http.StatusSeeOther) // first visit: the wizard
			return
		}
		html(w, page)
	})
	mux.HandleFunc("/setup", func(w http.ResponseWriter, r *http.Request) { html(w, setupPage) })
	fonts := http.FileServerFS(staticFiles)
	mux.HandleFunc("GET /fonts/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=604800")
		fonts.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /favicon.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=604800")
		http.ServeFileFS(w, r, staticFiles, "fonts/favicon.svg")
	})
	post := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				http.Error(w, "POST only", http.StatusMethodNotAllowed)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("/api/setup", s.handleSetupInfo)
	mux.HandleFunc("/api/setup/test", post(s.handleTest))
	mux.HandleFunc("/api/setup/ha", post(s.handleHATest))
	mux.HandleFunc("/api/setup/drives", s.handleDrives)
	mux.HandleFunc("/api/setup/voice", post(s.handleVoice))
	mux.HandleFunc("/api/setup/save", post(s.handleSetupSave))
	mux.HandleFunc("/api/setup/draft", post(s.handleDraft))
	mux.HandleFunc("/api/setup/folder", post(s.handleFolder))
	mux.HandleFunc("/api/setup/running", s.handleRunning)
	mux.HandleFunc("/api/setup/identify", post(s.handleIdentify))
	mux.HandleFunc("/api/setup/restore/look", post(s.handleRestoreLook))
	mux.HandleFunc("/api/setup/restore", post(s.handleRestore))
	mux.HandleFunc("/api/setup/nas", s.handleNAS)
	mux.HandleFunc("/api/setup/docker", s.handleDocker) // GET: how Docker is; POST: start it
	mux.HandleFunc("/api/setup/proxmox/check", post(s.handleProxmoxCheck))
	mux.HandleFunc("/api/setup/proxmox/connect", post(s.handleProxmoxConnect))
	mux.HandleFunc("/api/setup/proxmox/plan", post(s.handleProxmoxPlan))
	mux.HandleFunc("/api/setup/proxmox/node-key", post(s.handleNodeKey))
	mux.HandleFunc("/api/setup/proxmox/node-pair", post(s.handleNodePair))
	mux.HandleFunc("/api/setup/proxmox/drives", post(s.handleNodeDrives))
	mux.HandleFunc("/api/setup/proxmox/self-size", post(s.handleSelfSize))
	mux.HandleFunc("/api/apply", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.applyView()) })
	mux.HandleFunc("/api/apply/resume", post(s.handleResume))
	mux.HandleFunc("/api/apply/dismiss", post(s.handleDismiss))
	mux.HandleFunc("/api/apply/stop", post(s.handleStop))
	mux.HandleFunc("/api/apply/retry", post(s.handleRetry))
	mux.HandleFunc("/api/apps/add", post(s.handleAddApp))
	mux.HandleFunc("/api/apps/remove", post(s.handleRemoveApp))
	mux.HandleFunc("GET /api/live", s.handleLive)
	mux.HandleFunc("GET /api/history", s.handleHistory)
	mux.HandleFunc("GET /api/history/export", s.handleHistoryExport)
	mux.HandleFunc("/api/help", s.handleHelp)
	mux.HandleFunc("/api/hemb/update", s.handleHEMBUpdate) // GET: can HEMB update itself here, and how the update goes; POST: start it
	mux.HandleFunc("/api/logins", s.handleLogins)
	mux.HandleFunc("/api/logins/reveal", post(s.handleLoginReveal))
	mux.HandleFunc("/api/logins/change", post(s.handleLoginChange))
	mux.HandleFunc("/api/account", s.handleAccount) // GET: the page's own login; POST: set, change or turn it off
	mux.HandleFunc("/api/devices", s.handleDevices) // GET: Home Assistant's list; POST: also listen on the listed networks
	mux.HandleFunc("/api/devices/add", post(s.handleDeviceAdd))
	mux.HandleFunc("/api/help/option", post(s.handleHelpOption))
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		rep, p, check := s.report, s.plan, s.checkView()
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
			e := catalogEntry{ID: c.ID, Name: c.Name, Category: c.Category, What: c.What, InHome: inHome[c.ID], Installable: installable(c)}
			a := s.appInfo(c, config.Config{})
			e.Fit, e.Blocked = a.Fit, a.Blocked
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
		cfg, configured, _ := s.loadConfig()
		setup := map[string]any{"configured": configured, "server_ip": cfg.ServerIP, "ha_url": cfg.HA.URL, "ha_token_set": cfg.Token() != ""}
		for _, in := range cfg.Components {
			if in.ID == "backrest" {
				setup["backups_to"] = in.Vars["backup_to"]
				setup["backups_paths"] = in.Vars["backup_paths"]
			}
		}
		writeJSON(w, map[string]any{"server": name, "version": s.Version, "machine": s.Sys, "report": rep, "check": check,
			"events": events.Recent(40), "history_problem": events.Problem(), "catalog": cat, "last_apply": apply, "setup": setup,
			"live": readLive(&s.cpu, s.media.storage(cfg)), "apply": s.applyView()})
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
		s.safeCheck(context.WithoutCancel(r.Context())) // it finishes for the other pages too when this one is closed
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

// safeCheck is one timed check that can't take the web page down with it: a crash is logged, and the next
// tick tries again.
func (s *Server) safeCheck(ctx context.Context) {
	defer func() {
		if v := recover(); v != nil {
			log.Printf("check crashed: %v\n%s", v, debug.Stack())
		}
	}()
	s.check(ctx)
}

// Run serves the page and re-checks every route every interval.
func (s *Server) Run(ctx context.Context, listen string, every time.Duration) error {
	s.mu.Lock()
	s.every = every
	s.mu.Unlock()
	journal.NoteCut(s.statePath()) // a job the power cut or a crash ended couldn't write that itself
	go func() {
		s.safeCheck(ctx)
		t := time.NewTicker(every)
		defer t.Stop()
		look := time.NewTicker(watchEvery)
		defer look.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.safeCheck(ctx)
			case <-look.C: // a terminal command changed this home: don't show what was before it until the next tick
				if s.changedSinceCheck() && !s.jobRunning() {
					s.safeCheck(ctx)
				}
			}
		}
	}()
	srv := &http.Server{Addr: listen, Handler: s.guard(s.Handler()), ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	log.Printf("HEMB page: open this link (it signs you in; keep it private):")
	for _, l := range Links(ln.Addr().String(), s.Key) {
		log.Printf("  %s", l)
	}
	if !s.AllowRemote {
		log.Printf("Only this machine and the home network can reach it.")
	}
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// Links are the sign-in links for a listen address: one per address this machine has on the home
// network when it listens on all of them, else the one it listens on.
func Links(listen, key string) []string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return nil
	}
	var hosts []string
	if a, err := netip.ParseAddr(host); host == "" || (err == nil && a.IsUnspecified()) {
		for _, v := range scan.Visible() {
			hosts = append(hosts, v.Addr)
		}
		hosts = append(hosts, "localhost")
	} else {
		hosts = []string{host}
	}
	var out []string
	for _, h := range hosts {
		out = append(out, "http://"+net.JoinHostPort(h, port)+"/?key="+url.QueryEscape(key))
	}
	return out
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
