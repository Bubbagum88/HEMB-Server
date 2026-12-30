package agent

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/changelock"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/homenet"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/paths"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// Installer runs HEMB's install steps for one app on this machine (ops.InstallOne, set by the hemb command), and
// returns the app's secrets afterwards.
type Installer func(ctx context.Context, cfg config.Config, id string, dryRun bool, progress func(Step)) (map[string]string, error)

// Remover takes one app this machine installed off it (ops.Remove on the agent's view of the home, set by the hemb
// command).
type Remover func(ctx context.Context, cfg config.Config, id string, dryRun bool, progress func(Step)) error

// Server is hemb agent.
type Server struct {
	Dir         string // the agent's own folder: certificate, paired controllers, pairing code, its view of the home
	Version     string
	Cert        tls.Certificate
	Fingerprint string
	ReadFacts   func(ctx context.Context) Facts
	Install     Installer
	Remove      Remover
	// ListStacks lists the Compose projects on this machine with Docker's record of each container, for the
	// controller's health checks (stacks.List, set by the hemb command).
	ListStacks func(ctx context.Context) ([]stacks.Project, error)
	// AllowRemote answers clients outside the home network too (off: loopback, private and link-local only).
	AllowRemote bool
	// System runs the drive and container commands (drives.go); zero: this machine.
	System System
	// LockPath is the change lock shared with this machine's own hemb commands (changelock.For); empty: one in
	// the agent's state folder.
	LockPath string
	// Executable is the agent's own program, replaced by an update (empty: os.Executable).
	Executable string
	// Restart is called once an update has swapped in a new build and answered: the agent then stops serving and
	// starts again as the new build. Nil: the new build runs from the next start.
	Restart func()
	// RunVersion runs a build's `version` command, to check an update runs here (nil: runs it).
	RunVersion func(ctx context.Context, exe string) (string, error)

	mu      sync.Mutex
	tries   int
	install sync.Mutex       // one install at a time
	offers  map[string]offer // tickets for fetching data folders (data.go), by their SHA-256
	now     func() time.Time
	beat    time.Duration // beatEvery; tests set another
}

// controller is one HEMB allowed to use this agent.
type controller struct {
	Name   string    `json:"name"`
	SHA256 string    `json:"key_sha256"` // of its key: the key itself isn't kept here
	Paired time.Time `json:"paired"`
}

func (s *Server) controllersPath() string { return filepath.Join(s.Dir, "controllers.json") }

// ConfigPath is the agent's view of the home (the apps it installed), kept like any hemb.json.
func (s *Server) ConfigPath() string { return filepath.Join(s.Dir, "hemb.json") }

func (s *Server) controllers() []controller {
	var cs []controller
	b, err := os.ReadFile(s.controllersPath())
	if err == nil {
		_ = json.Unmarshal(b, &cs)
	}
	return cs
}

// Paired lists the controllers that paired with this agent.
func (s *Server) Paired() []string {
	var out []string
	for _, c := range s.controllers() {
		out = append(out, fmt.Sprintf("%s (since %s)", c.Name, c.Paired.Format("2006-01-02")))
	}
	return out
}

// Handler is the agent's HTTP API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/pair", s.pair)
	mux.HandleFunc("/v1/facts", s.authed(s.facts))
	mux.HandleFunc("/v1/install", s.authed(s.installApp))
	mux.HandleFunc("/v1/remove", s.authed(s.removeApp))
	mux.HandleFunc("/v1/stacks", s.authed(s.stacks))
	mux.HandleFunc("/v1/drives", s.authed(s.drives))
	mux.HandleFunc("/v1/drives/mount", s.authed(s.changing("mounting a drive", s.mountDrive)))
	mux.HandleFunc("/v1/lxc/mount", s.authed(s.changing("adding a folder to a container", s.lxcMount)))
	mux.HandleFunc("/v1/usb", s.authed(s.usb))
	mux.HandleFunc("/v1/graphics", s.authed(s.graphics))
	mux.HandleFunc("/v1/lxc/device", s.authed(s.changing("handing a device to a container", s.lxcDevice)))
	mux.HandleFunc("/v1/pve/backup-job", s.authed(s.changing("setting up the guests' backup job", s.backupJob)))
	mux.HandleFunc("/v1/smb", s.authed(s.smb))
	mux.HandleFunc("/v1/smb/share", s.authed(s.changing("sharing a folder", s.smbShare)))
	mux.HandleFunc("/v1/update", s.authed(s.update))
	mux.HandleFunc("/v1/data/offer", s.authed(s.offerData))
	mux.HandleFunc("/v1/data/fetch", s.fetchData) // its own one-time ticket instead of a controller's key
	mux.HandleFunc("/v1/data/receive", s.authed(s.receiveData))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.AllowRemote && !homeClient(r) {
			http.Error(w, "hemb agent answers only the home network", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/v1/update":
			r.Body = http.MaxBytesReader(w, r.Body, MaxBuild+1) // a whole HEMB build; update checks the size itself
		case "/v1/data/receive":
			// an app's data, as big as it is: only a paired controller gets here, and the copy is checked
		default:
			r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
		}
		mux.ServeHTTP(w, r)
	})
}

// ListenAndServe serves the API over TLS with the agent's certificate.
func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	srv := &http.Server{Addr: addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{s.Cert}, MinVersion: tls.VersionTLS12}}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
	}()
	err := srv.ListenAndServeTLS("", "")
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Server) pair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST", http.StatusMethodNotAllowed)
		return
	}
	var req pairRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Nonce) < 32 {
		http.Error(w, "bad pairing request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	code := currentCode(s.Dir, s.clock())
	if code == "" || !proofOK(code, "controller", req.Nonce, s.Fingerprint, req.Proof) {
		if code != "" {
			s.tries++
			if s.tries >= maxTries { // a guesser gets a few tries, then the code is gone
				dropCode(s.Dir)
				s.tries = 0
			}
		}
		http.Error(w, errBadCode.Error(), http.StatusForbidden)
		return
	}
	s.tries = 0
	token, err := randomHex(32)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	name := strings.TrimSpace(req.Controller)
	if name == "" {
		name = r.RemoteAddr
	}
	sum := sha256.Sum256([]byte(token))
	cs := append(s.controllers(), controller{Name: name, SHA256: hex.EncodeToString(sum[:]), Paired: s.clock().UTC()})
	b, _ := json.MarshalIndent(cs, "", "  ")
	if err := atomicfile.Write(s.controllersPath(), append(b, '\n'), 0o600); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	dropCode(s.Dir) // one code, one pairing
	writeJSON(w, pairResponse{Token: token, Proof: proof(code, "agent", req.Nonce, s.Fingerprint), Facts: s.ReadFacts(r.Context())})
}

func (s *Server) authed(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		sum := sha256.Sum256([]byte(got))
		have := []byte(hex.EncodeToString(sum[:]))
		match := 0
		who := events.Who{}
		for _, c := range s.controllers() {
			if subtle.ConstantTimeCompare(have, []byte(c.SHA256)) == 1 {
				match = 1
				who = events.Who{By: "HEMB on " + c.Name, From: r.RemoteAddr}
				if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
					who.From = h
				}
			}
		}
		if !ok || got == "" || match != 1 {
			http.Error(w, "not paired with this agent: hemb machine pair <host> <code>", http.StatusUnauthorized)
			return
		}
		h(w, r.WithContext(events.With(r.Context(), who)))
	}
}

func (s *Server) facts(w http.ResponseWriter, r *http.Request) {
	f := s.ReadFacts(r.Context())
	if p := r.URL.Query().Get("disk"); strings.HasPrefix(p, "/") {
		if size, free, dev, ok := sysinfo.Disk(p); ok && size > 0 {
			_, _, root, _ := sysinfo.Disk("/")
			f.Disk = &DiskUse{Path: p, Size: size, Free: free, SystemDisk: p != "/" && dev != 0 && dev == root}
		}
	}
	writeJSON(w, f)
}

func (s *Server) installApp(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST", http.StatusMethodNotAllowed)
		return
	}
	var req InstallRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" {
		http.Error(w, "bad install request", http.StatusBadRequest)
		return
	}
	if req.Version != s.Version && req.Version != "dev" && s.Version != "dev" {
		http.Error(w, fmt.Sprintf("this machine runs HEMB %s and the one asking runs %s: installs need the same version on both (on the HEMB machine: hemb machine update)", s.Version, req.Version), http.StatusConflict)
		return
	}
	if !s.install.TryLock() {
		http.Error(w, "this machine is already installing something: try again when it's done", http.StatusConflict)
		return
	}
	var change *changelock.Lock
	locked := true
	unlock := func() {
		if locked {
			locked = false
			change.Release()
			s.install.Unlock()
		}
	}
	defer unlock()
	if !req.DryRun {
		var err error
		if change, err = s.lock("installing " + req.ID); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
	}
	cfg, err := s.merge(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, send, quit := s.stream(w, r)
	defer quit()
	saved, err := s.Install(ctx, cfg, req.ID, req.DryRun, s.reports(ctx, req.DryRun, send))
	unlock() // before the last line: the controller may ask for the next app as soon as it reads it
	if err != nil {
		send(installLine{Error: err.Error()})
		return
	}
	send(installLine{Done: true, Saved: saved})
}

// beatEvery is how often a streamed answer says the agent is still there.
const beatEvery = 10 * time.Second

// stream starts a streamed answer: send writes one line, live progress of the work run with ctx goes out as it
// happens, and so does a sign of life every few seconds. ctx ends when the controller hangs up (the person stopped
// the job, or that machine is gone), which stops the work here too. quit must be called before the handler returns.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) (ctx context.Context, send func(installLine), quit func()) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	var mu sync.Mutex
	closed := false
	enc := json.NewEncoder(w)
	fl, _ := w.(http.Flusher)
	send = func(l installLine) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return // the answer has ended
		}
		_ = enc.Encode(l)
		if fl != nil {
			fl.Flush()
		}
	}
	send(installLine{Beat: true})
	done := make(chan struct{})
	every := s.beat
	if every == 0 {
		every = beatEvery
	}
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				send(installLine{Beat: true})
			}
		}
	}()
	return live.With(r.Context(), func(e live.Event) { send(installLine{Live: &e}) }), send, func() {
		close(done)
		mu.Lock()
		closed = true
		mu.Unlock()
	}
}

// reports sends each step to the controller and keeps it in this machine's own history.
func (s *Server) reports(ctx context.Context, dry bool, send func(installLine)) func(Step) {
	return func(st Step) {
		if !dry {
			events.Log(ctx, events.Step, string(st.Outcome.Status), st.Component+": "+st.Label+": "+st.Outcome.Detail)
		}
		send(installLine{Step: &st})
	}
}

// stacks answers with the Compose projects HEMB made on this machine and Docker's record of their containers
// (restarts, memory kills, exit codes, health checks): what the controller can't read from its own Docker.
func (s *Server) stacks(w http.ResponseWriter, r *http.Request) {
	if s.ListStacks == nil {
		http.Error(w, "this agent can't read Docker", http.StatusNotImplemented)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	all, err := s.ListStacks(ctx)
	if err != nil {
		http.Error(w, "Docker doesn't answer on this machine: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	mine := []stacks.Project{}
	for _, p := range all {
		if p.HEMB {
			mine = append(mine, p)
		}
	}
	writeJSON(w, mine)
}

func (s *Server) removeApp(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST", http.StatusMethodNotAllowed)
		return
	}
	var req RemoveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" {
		http.Error(w, "bad remove request", http.StatusBadRequest)
		return
	}
	if req.Version != s.Version && req.Version != "dev" && s.Version != "dev" {
		http.Error(w, fmt.Sprintf("this machine runs HEMB %s and the one asking runs %s: installs need the same version on both (on the HEMB machine: hemb machine update)", s.Version, req.Version), http.StatusConflict)
		return
	}
	if s.Remove == nil {
		http.Error(w, "this agent can't remove apps", http.StatusNotImplemented)
		return
	}
	if !s.install.TryLock() {
		http.Error(w, "this machine is already installing something: try again when it's done", http.StatusConflict)
		return
	}
	var change *changelock.Lock
	locked := true
	unlock := func() {
		if locked {
			locked = false
			change.Release()
			s.install.Unlock()
		}
	}
	defer unlock()
	if !req.DryRun {
		var err error
		if change, err = s.lock("removing " + req.ID); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
	}
	ctx, send, quit := s.stream(w, r)
	defer quit()
	cfg, err := config.Load(s.ConfigPath())
	installed := false
	if err == nil {
		for _, in := range cfg.Components {
			installed = installed || (in.ID == req.ID && in.InstallsHere())
		}
	}
	if !installed { // never installed here, or removed already: nothing to do, which is what was asked
		unlock()
		send(installLine{Step: &Step{Component: req.ID, Label: "remove", Outcome: verbs.Outcome{Status: verbs.Done, Detail: NotInstalledHere}}})
		send(installLine{Done: true})
		return
	}
	cfg = cfg.For(events.From(ctx))
	err = s.Remove(ctx, cfg, req.ID, req.DryRun, s.reports(ctx, req.DryRun, send))
	unlock()
	if err != nil {
		send(installLine{Error: err.Error()})
		return
	}
	send(installLine{Done: true})
}

// merge makes the agent's view of the home: the request's, keeping the apps this agent installed before, with the
// app's secrets saved beside it.
func (s *Server) merge(ctx context.Context, req InstallRequest) (config.Config, error) {
	cfg := req.Config.WithPath(s.ConfigPath()).For(events.From(ctx))
	var mine []config.Instance
	if old, err := config.Load(s.ConfigPath()); err == nil {
		for _, in := range old.Components {
			if in.InstallsHere() && in.ID != req.ID {
				mine = append(mine, in)
			}
		}
	}
	for _, in := range mine {
		replaced := false
		for i := range cfg.Components {
			if cfg.Components[i].ID == in.ID {
				cfg.Components[i], replaced = in, true
			}
		}
		if !replaced {
			cfg.Components = append(cfg.Components, in)
		}
	}
	found := false
	for _, in := range cfg.Components {
		found = found || (in.ID == req.ID && in.InstallsHere())
	}
	if !found {
		return cfg, fmt.Errorf("the request doesn't mark %s to install on this machine", req.ID)
	}
	cfg.Machines = nil // this machine's own notes about others don't apply here
	for i, in := range cfg.Components {
		if in.Install && !in.Local() {
			// another machine installs it (another guest of the same cluster, say): here it is only an app to
			// link to, and this agent can't check that machine's pairing, so it isn't one to install
			cfg.Components[i].Install = false
		}
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	if req.DryRun {
		return cfg, nil
	}
	for opt, v := range req.Secrets {
		if err := cfg.SetSecret(req.ID, opt, v); err != nil {
			return cfg, err
		}
	}
	for _, sh := range cfg.Shares { // the SMB logins for this machine's shares
		for opt, v := range req.ShareLogins[sh.SecretName()] {
			if opt != "username" && opt != "password" {
				continue
			}
			if err := cfg.SetSecret(sh.SecretName(), opt, v); err != nil {
				return cfg, err
			}
		}
	}
	return cfg, cfg.Save(s.ConfigPath())
}

// lock takes this machine's change lock, so an install for another HEMB and a hemb apply typed on this machine
// never run at the same time. A lock file that can't be made doesn't stop the change.
func (s *Server) lock(what string) (*changelock.Lock, error) {
	path := s.LockPath
	if path == "" {
		path = filepath.Join(paths.State(s.ConfigPath()), "hemb.lock")
	}
	l, err := changelock.Acquire(path, "the agent "+what+" for another HEMB")
	if err != nil && !changelock.IsBusy(err) {
		return nil, nil
	}
	return l, err
}

// changing holds the change lock while a POST handler changes this machine.
func (s *Server) changing(what string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			l, err := s.lock(what)
			if err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			defer l.Release()
		}
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// homeClient: the request comes from this machine, a private network, or a VPN this machine is on (Tailscale).
func homeClient(r *http.Request) bool { return homenet.ClientAt(r.RemoteAddr) }
