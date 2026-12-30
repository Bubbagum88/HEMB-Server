package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/changelock"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/journal"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/paths"
	"github.com/Bubbagum88/hemb-server/internal/probe"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
	"github.com/Bubbagum88/hemb-server/internal/setupcopy"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
	"github.com/Bubbagum88/hemb-server/internal/voice"
)

// The setup wizard's API. The wizard asks everything first and changes nothing until the person presses
// Install on the Review step; then it saves hemb.json (and the secrets beside it) and runs the same
// apply as `sudo hemb apply`, in the background, reporting each step.

type wizApp struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	What     string `json:"what"`
	Category string `json:"category"`
	RAMMB    int    `json:"ram_mb"`
	// The rest of the app's resource figures (catalog requires, for its answers), so the page can warn when
	// the chosen apps add up to more than this machine has.
	RAMPeakMB    int    `json:"ram_peak_mb,omitempty"`
	MachineRAMMB int    `json:"machine_ram_mb,omitempty"`
	SwapMB       int    `json:"swap_mb,omitempty"`
	Cores        int    `json:"cores,omitempty"`
	Port         int    `json:"port,omitempty"`
	Fit          string `json:"fit,omitempty"`     // empty: fits
	Blocked      bool   `json:"blocked,omitempty"` // can't run on this machine at all
	Needs        []need `json:"needs,omitempty"`   // logins the person must choose before it can install
}

type need struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Help  string `json:"help,omitempty"`
	Set   bool   `json:"set"` // already saved on this machine
}

type wizAnswers struct {
	Rev            string   `json:"rev,omitempty"`   // on the way in: the saved answers this page started from (revOf)
	Situation      string   `json:"situation"`       // fresh, existing, reinstall, other
	Platform       string   `json:"platform"`        // what HEMB runs on (config.HomePlatforms); "" = not answered yet
	PlatformDetail string   `json:"platform_detail"` // which one: Synology, Hyper-V...
	Apps           []string `json:"apps"`
	DataDir        string   `json:"data_dir"`
	MediaDir       string   `json:"media_dir"`
	// On a NAS: where the compose files go and who owns the files (elsewhere the config's own values stay).
	StackDir string `json:"stack_dir,omitempty"`
	PUID     int    `json:"puid,omitempty"`
	PGID     int    `json:"pgid,omitempty"`
	// Connect: the programs that run already (situation.go). nil: not asked, they stay as they are.
	Connect *[]wizConnect `json:"connect,omitempty"`
	Backups struct {
		Enabled  bool     `json:"enabled"`
		Target   string   `json:"target"`   // share, usb, sftp
		Location string   `json:"location"` // //desktop/HEMB-Backup, /media/usb, user@host:/path
		Include  []string `json:"include"`  // photos, homevideos, music, movies, tv
		// the shared folder's login (target share): HEMB mounts it at backup_dir; only on the way in
		User  string `json:"user,omitempty"`
		Pass  string `json:"pass,omitempty"`
		Login bool   `json:"login_set,omitempty"` // a login is saved already (on the way out)
	} `json:"backups"`
	// MediaShare: the library is a shared folder on the network (a NAS, a router's USB drive), mounted on this
	// machine at /mnt/media. nil or no source: the library is the media folder on this machine.
	MediaShare *wizShare `json:"media_share,omitempty"`
	HA         struct {
		Enabled bool   `json:"enabled"`
		Later   bool   `json:"later,omitempty"` // no Home Assistant yet: the person installs it later
		Make    bool   `json:"make,omitempty"`  // HEMB makes Home Assistant OS in a VM on the Proxmox cluster
		URL     string `json:"url"`
		Token   string `json:"token,omitempty"` // never sent back to the page
	} `json:"ha"`
	Voice          *config.Voice     `json:"voice,omitempty"`           // the Voice step (nil: not asked yet)
	BackupPassword string            `json:"backup_password,omitempty"` // only on the way in
	Secrets        map[string]string `json:"secrets,omitempty"`         // "component.option": value, only on the way in
	Proxmox        *wizProxmox       `json:"proxmox,omitempty"`         // the Where step (proxmox.go); nil: this machine only
}

// wizShare is a shared folder this machine mounts (config.Share) as the wizard shows it.
type wizShare struct {
	Source   string `json:"source"`
	ReadOnly bool   `json:"read_only,omitempty"`
	Options  string `json:"options,omitempty"`   // vers=2.0 for an old router
	User     string `json:"user,omitempty"`      // only on the way in
	Pass     string `json:"pass,omitempty"`      // only on the way in
	Login    bool   `json:"login_set,omitempty"` // a login is saved already (on the way out)
}

// mediaShareAt is where the wizard mounts a library on a shared folder; the backup share goes at defaultShareMount.
const mediaShareAt = "/mnt/media"

// backupFolders are the media folders the wizard offers, as Backrest sees them (media_dir is /media).
var backupFolders = map[string]string{
	"photos": "/media/photos", "homevideos": "/media/home-videos", "music": "/media/music",
	"movies": "/media/movies", "tv": "/media/tv",
}

// applyState is the progress of the one apply the page may run at a time.
type applyState struct {
	jobs    sync.WaitGroup // the running job, with the check that follows it; tests wait for it
	mu      sync.Mutex
	Running bool             `json:"running"`
	Done    bool             `json:"done"`
	Mode    string           `json:"mode"` // "apply": running here; "terminal": saved, run sudo hemb apply
	Why     string           `json:"why,omitempty"`
	Steps   []ops.StepResult `json:"steps"`
	Started time.Time        `json:"started"`
	Apps    []string         `json:"apps"`
	Kind    string           `json:"-"` // "apply" or "remove"
	// Stopping: the person pressed Stop and the running step is being ended. Stopped: the job ended that way.
	Stopping bool               `json:"-"`
	Stopped  bool               `json:"-"`
	now      *live.View         `json:"-"` // what the running step is doing
	cancel   context.CancelFunc `json:"-"`
}

func (a *applyState) snapshot() map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	steps := append([]ops.StepResult(nil), a.Steps...)
	if steps == nil {
		steps = []ops.StepResult{}
	}
	m := map[string]any{"running": a.Running, "done": a.Done, "mode": a.Mode, "why": a.Why, "steps": steps,
		"started": a.Started, "apps": a.Apps, "kind": a.Kind, "stopping": a.Stopping && a.Running, "stopped": a.Stopped}
	if a.Running {
		m["elapsed_sec"] = int(time.Since(a.Started).Seconds())
		if n := a.now.Now(); n != nil {
			m["now"] = n
		}
	}
	return m
}

// canInstall is canInstallHere; tests replace it so they never install anything.
var canInstall = canInstallHere

// readDocker asks this machine's Docker whether it answers (tests replace it).
var readDocker = sysinfo.ReadDocker

// canInstallHere: apply installs software, which needs Linux and root.
func canInstallHere() (bool, string) {
	if runtime.GOOS != "linux" {
		return false, "HEMB installs only on Linux servers"
	}
	if os.Geteuid() != 0 {
		return false, "the page isn't running as root, so it can't install software"
	}
	return true, ""
}

func installable(c catalog.Component) bool {
	for _, s := range c.Install {
		if s.Verb == "install" {
			return true
		}
	}
	return false
}

func (s *Server) loadConfig() (config.Config, bool, error) {
	c, err := config.Load(s.ConfigPath)
	if errors.Is(err, os.ErrNotExist) {
		return config.Default().WithPath(s.ConfigPath), false, nil
	}
	return c, err == nil, err
}

// elsewhere: the app is installed on another machine, or into the Proxmox guests HEMB plans, not on this one.
func elsewhere(id string, cfg config.Config) bool {
	if cfg.Proxmox != nil && cfg.Proxmox.InGuests {
		return true
	}
	for _, in := range cfg.Components {
		if in.ID == id && !in.Local() {
			return true
		}
	}
	return false
}

func (s *Server) appInfo(c catalog.Component, cfg config.Config) wizApp {
	var answers map[string]string
	for _, in := range cfg.Components {
		if in.ID == c.ID {
			answers = in.Vars
		}
	}
	off := s.fallbacks(c, answers)
	vars := c.Defaults(answers)
	for k, v := range off {
		vars[k] = v
	}
	req := c.Requires.For(vars)
	a := wizApp{ID: c.ID, Name: c.Name, What: c.What, Category: c.Category, RAMMB: req.RAMMB,
		RAMPeakMB: req.RAMPeakMB, MachineRAMMB: req.MachineRAMMB, SwapMB: req.SwapMB, Cores: req.Cores}
	if len(c.Provides) > 0 {
		a.Port = c.Provides[0].Port
	}
	// The processor checks are about this machine, so they only apply to an app that will run here. In Proxmox
	// guests the planner puts it on a node whose processor fits; on another machine its own check warns.
	here := !elsewhere(c.ID, cfg)
	switch {
	case here && len(req.Arch) > 0 && !containsStr(req.Arch, s.Sys.Arch):
		a.Fit, a.Blocked = "doesn't run on this kind of processor", true
	case here && req.X86V2 && !s.Sys.X86V2():
		a.Fit, a.Blocked = "needs a newer processor than this one", true
	case len(off) > 0:
		for name := range off {
			o, _ := c.Option(name)
			a.Fit = strings.ToLower(o.Label) + " off: too much for this machine"
		}
	case req.MachineRAMMB > 0 && s.Sys.RAMMB > 0 && req.MachineRAMMB > s.Sys.RAMMB:
		a.Fit = "wants a " + engine.GB(req.MachineRAMMB) + " machine"
	case req.RAMMB > 0 && s.Sys.RAMMB > 0 && req.RAMMB > s.Sys.RAMMB/2:
		a.Fit = "heavy for this machine"
	}
	for _, o := range c.Options {
		if o.Type == "secret" && o.Required && !o.Generate {
			_, set := cfg.Secret(c.ID, o.Name)
			a.Needs = append(a.Needs, need{Name: o.Name, Label: o.Label, Help: o.Help, Set: set})
		}
	}
	return a
}

// fallbacks are option answers the wizard picks for an app on this machine: a yes/no option that, left at its
// default, needs more than the machine has (Immich's machine learning on an old processor, or on a machine
// under the 6 GB Immich asks for with it) is turned off, unless the person already answered it. Read from the
// catalog's resource figures, so any app with such an option gets the same treatment.
func (s *Server) fallbacks(c catalog.Component, answers map[string]string) map[string]string {
	if !s.Sys.Probed {
		return nil
	}
	base := c.Requires.For(nil)
	out := map[string]string{}
	for _, w := range c.Requires.When {
		name, val, _ := strings.Cut(w.If, "=")
		o, ok := c.Option(name)
		if _, answered := answers[name]; answered || !ok || o.Type != "bool" || o.Default != val {
			continue
		}
		tooOld := w.X86V2 && !base.X86V2 && !s.Sys.X86V2()
		tooSmall := w.MachineRAMMB > 0 && s.Sys.RAMMB > 0 && w.MachineRAMMB > s.Sys.RAMMB && base.MachineRAMMB <= s.Sys.RAMMB
		if tooOld || tooSmall {
			out[name] = strconv.FormatBool(val != "true")
		}
	}
	return out
}

// answersOf is a saved setup as the wizard's answers.
func (s *Server) answersOf(cfg config.Config, configured bool) wizAnswers {
	connect := s.wizConnects(cfg)
	ans := wizAnswers{Situation: "fresh", DataDir: cfg.DataDir, MediaDir: cfg.MediaDir, StackDir: cfg.StackDir, PUID: cfg.PUID, PGID: cfg.PGID, Connect: &connect}
	if cfg.Home != nil && cfg.Home.Kind != "" {
		ans.Situation = cfg.Home.Kind
	}
	if cfg.Home != nil {
		ans.Platform, ans.PlatformDetail = cfg.Home.Platform, cfg.Home.PlatformDetail
	}
	ans.Backups.Target, ans.Backups.Include = "share", []string{"photos", "homevideos", "music"}
	for _, in := range cfg.Components {
		switch {
		case in.ID == "backrest" && in.Install:
			ans.Backups.Enabled = true
			if v := in.Vars["backup_target"]; v != "" {
				ans.Backups.Target = v
			}
			ans.Backups.Location = in.Vars["backup_location"]
			if v, ok := in.Vars["backup_include"]; ok {
				ans.Backups.Include = strings.Fields(strings.ReplaceAll(v, ",", " "))
			}
		case in.ID == "home-assistant" && in.InstallsHere() && clusterMode(cfg) && haosPlanned(cfg):
			ans.HA.Make = true // its VM isn't made yet
		case in.ID == "home-assistant":
			ans.HA.Enabled = true
		case in.Install:
			ans.Apps = append(ans.Apps, in.ID)
		}
	}
	if !configured {
		ans.Backups.Enabled = true
	}
	if ans.HA.Enabled || configured {
		ans.HA.URL = cfg.HA.URL // a fresh setup gets no made-up address: the page shows it as an example only
	}
	ans.HA.Later = cfg.HA.Later && !ans.HA.Enabled
	for _, sh := range cfg.Shares {
		_, login := cfg.Secret(sh.SecretName(), "password")
		switch sh.At {
		case cfg.MediaDir:
			ans.MediaShare = &wizShare{Source: sh.Source, ReadOnly: sh.ReadOnly, Options: sh.Options, Login: login}
		case defaultShareMount:
			ans.Backups.Login = login
		}
	}
	ans.Voice = cfg.Voice
	ans.Proxmox = wizProxmoxFrom(cfg)
	return ans
}

func (s *Server) handleSetupInfo(w http.ResponseWriter, r *http.Request) {
	cfg, configured, err := s.loadConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var apps []wizApp
	for _, c := range s.Catalog.List {
		if installable(c) && !c.ConnectFirst {
			apps = append(apps, s.appInfo(c, cfg))
		}
	}
	sort.SliceStable(apps, func(i, j int) bool { return apps[i].Name < apps[j].Name })

	ans := s.answersOf(cfg, configured)
	_, pwSet := cfg.Secret("backrest", "repo_password")
	can, why := canInstall()

	var notes []string
	if !s.Sys.X86V2() {
		notes = append(notes, "This processor is older than about 2010. Apps that need a newer one (for example Immich's face recognition) are marked, and video plays best when it's stored in a format your devices play directly.")
	}
	if s.Sys.RAMMB > 0 && s.Sys.RAMMB < 3000 {
		notes = append(notes, fmt.Sprintf("This machine has %d MB of memory: pick a few apps, not everything.", s.Sys.RAMMB))
	}
	var docker *dockerState
	if can && (cfg.Proxmox == nil || !cfg.Proxmox.InGuests) { // apps go on this machine: say now if Docker can't run them
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		st := readDockerState(ctx)
		cancel()
		docker = &st
		switch {
		case st.OK:
		case st.Startable:
			notes = append(notes, st.Detail+". Go on with setup: the Review step has a button that starts it.")
		default:
			notes = append(notes, st.Detail+". Fix: "+st.Fix+". You can go on with setup; Review checks again before Install.")
		}
	}
	var draft json.RawMessage
	earlier := ""
	if !configured {
		draft = s.readDraft() // answers from an earlier visit, not installed yet
		if c, err := setupcopy.At(filepath.Join(cfg.DataDir, setupcopy.Dir)); err == nil {
			earlier = c.Path // a rebuild can bring it back
		}
	}
	var drive *Disk
	if d := diskUsage(cfg.DataDir, cfg.DataDir); len(d) > 0 {
		drive = &d[0]
	}
	writeJSON(w, map[string]any{
		"configured": configured, "rev": revOf(configured, ans), "machine": s.Sys, "x86_v2": s.Sys.X86V2(), "drive": drive, "notes": notes,
		"runs_on": detectRunsOn(), // proxmox.Detect: a hint for the Welcome step's cluster question
		"nas":     detectNAS(),    // the same kind of hint, for a NAS
		"apps":    apps, "answers": ans, "backup_password_set": pwSet, "backup_password_path": cfg.SecretPath("backrest", "repo_password"),
		"ha_token_set": cfg.Token() != "", "can_install": can, "why_not": why, "config_path": s.ConfigPath,
		"backup_folders": backupFolders, "voice": voice.Recommend(s.Catalog, s.Sys, cfg.Voice),
		"draft": draft, "docker": docker, "earlier": earlier,
	})
}

// voiceEngines are the speech-to-text and voice engines to install for these answers: none when no voice
// assistant is wanted, Home Assistant Cloud's engines were chosen, or nothing fits this machine.
func (s *Server) voiceEngines(v *config.Voice) []catalog.VoiceEngine {
	if !v.Active() {
		return nil
	}
	rec := voice.Recommend(s.Catalog, s.Sys, v)
	if rec.Profile.Cloud || rec.Problem != "" || rec.STT == nil || rec.TTS == nil {
		return nil
	}
	return []catalog.VoiceEngine{*rec.STT, *rec.TTS}
}

// voiceChoice is a profile the person may pick on the Voice step.
type voiceChoice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Hardware string `json:"hardware"`
}

// handleVoice answers the Voice step as the person changes it: the engines that fit this machine for those
// answers, and the profiles they may pick instead. Nothing is saved here.
func (s *Server) handleVoice(w http.ResponseWriter, r *http.Request) {
	var v config.Voice
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&v); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	check := config.Default()
	check.Voice = &v
	if err := check.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rec := voice.Recommend(s.Catalog, s.Sys, &v)
	var choices []voiceChoice
	for _, id := range rec.Offered {
		if p, ok := s.Catalog.Voice.Profile(id); ok {
			choices = append(choices, voiceChoice{ID: p.ID, Name: p.Name, Hardware: p.Hardware})
		}
	}
	writeJSON(w, struct {
		voice.Recommendation
		Choices []voiceChoice `json:"choices"`
	}{rec, choices})
}

// handleTest answers the wizard's "Test connection" buttons: can this machine reach that address on the
// port the chosen kind of backup or Home Assistant uses? Only those ports, so it isn't a general scanner.
func (s *Server) handleTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind string `json:"kind"` // share, sftp, ha
		To   string `json:"to"`   // //host/share, user@host:/path, http://host:8123
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	host, port := "", 0
	switch req.Kind {
	case "share": // //host/share or \\host\share
		t := strings.TrimLeft(strings.ReplaceAll(req.To, `\`, "/"), "/")
		host, _, _ = strings.Cut(t, "/")
		port = 445
	case "sftp": // [user@]host[:path]
		t := req.To
		if strings.HasPrefix(t, "sftp://") || strings.HasPrefix(t, "sftp:") {
			t = strings.TrimPrefix(strings.TrimPrefix(t, "sftp://"), "sftp:")
		}
		if _, after, ok := strings.Cut(t, "@"); ok {
			t = after
		}
		host, _, _ = strings.Cut(t, ":")
		host, _, _ = strings.Cut(host, "/")
		port = 22
	case "ha":
		u, err := url.Parse(req.To)
		if err != nil || u.Hostname() == "" {
			writeJSON(w, map[string]any{"ok": false, "detail": "write it like http://homeassistant.local:8123"})
			return
		}
		host, port = u.Hostname(), 8123
		if p, err := strconv.Atoi(u.Port()); err == nil {
			port = p
		}
	default:
		http.Error(w, "unknown kind", http.StatusBadRequest)
		return
	}
	if host == "" || strings.ContainsAny(host, " \t") {
		writeJSON(w, map[string]any{"ok": false, "detail": "that address doesn't name a computer"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	res := probe.Run(ctx, probe.Target{Kind: "tcp", Host: host, Port: strconv.Itoa(port)})
	writeJSON(w, map[string]any{"ok": res.OK, "detail": res.Detail, "host": host, "port": port})
}

// handleHATest checks a Home Assistant address and token with HA's own API.
func (s *Server) handleHATest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if u, err := url.Parse(req.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		writeJSON(w, map[string]any{"ok": false, "detail": "write it like http://homeassistant.local:8123"})
		return
	}
	tok := strings.TrimSpace(req.Token)
	if tok == "" {
		if cfg, _, err := s.loadConfig(); err == nil {
			tok = cfg.Token()
		}
	}
	if tok == "" {
		writeJSON(w, map[string]any{"ok": false, "detail": "paste a long-lived access token first"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := ha.New(req.URL, tok).Ping(ctx); err != nil {
		writeJSON(w, map[string]any{"ok": false, "detail": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "detail": "Home Assistant answered and accepted the token"})
}

// handleDrives lists what's mounted under /media and /mnt (one level, never deeper), for a USB backup drive.
func (s *Server) handleDrives(w http.ResponseWriter, r *http.Request) {
	var out []string
	for _, root := range []string{"/media", "/mnt"} {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				out = append(out, filepath.Join(root, e.Name()))
			}
		}
	}
	if out == nil {
		out = []string{}
	}
	writeJSON(w, map[string]any{"drives": out})
}

// handleSetupSave saves the wizard's answers and starts installing.
func (s *Server) handleSetupSave(w http.ResponseWriter, r *http.Request) {
	var ans wizAnswers
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&ans); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	release, ok := s.editLock(w)
	if !ok {
		return
	}
	defer release()
	cfg, configured, err := s.loadConfig()
	if err != nil {
		http.Error(w, "the config file has a problem: "+err.Error(), http.StatusConflict)
		return
	}
	if now := revOf(configured, s.answersOf(cfg, configured)); ans.Rev != "" && ans.Rev != now {
		w.Header().Set("X-HEMB-Rev", now) // saving anyway sends this one
		http.Error(w, "the setup was changed somewhere else since you opened this page"+lastChange(), http.StatusConflict)
		return
	}
	cfg = cfg.For(s.who(r))
	cfg, err = s.applyAnswers(cfg, ans, r.Host)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := cfg.Save(s.ConfigPath); err != nil {
		http.Error(w, "couldn't save: "+err.Error(), http.StatusInternalServerError)
		return
	}
	// secrets go beside the config only once it is saved, and only those the person typed
	if ans.BackupPassword != "" && ans.Backups.Enabled {
		if _, set := cfg.Secret("backrest", "repo_password"); !set {
			if err := cfg.SetSecret("backrest", "repo_password", ans.BackupPassword); err != nil {
				http.Error(w, "couldn't save the backup password: "+err.Error(), http.StatusInternalServerError)
				return
			}
		}
	}
	for key, val := range ans.Secrets {
		comp, opt, _ := strings.Cut(key, ".")
		if val == "" || !s.isRequiredSecret(comp, opt) {
			continue
		}
		if err := cfg.SetSecret(comp, opt, val); err != nil {
			http.Error(w, "couldn't save "+key+": "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	if err := saveShareLogins(cfg, ans); err != nil {
		http.Error(w, "couldn't save the share's login: "+err.Error(), http.StatusBadRequest)
		return
	}
	if ans.HA.Enabled && strings.TrimSpace(ans.HA.Token) != "" {
		p := cfg.TokenPath()
		err := os.MkdirAll(filepath.Dir(p), 0o700)
		if err == nil {
			err = atomicfile.Write(p, []byte(strings.TrimSpace(ans.HA.Token)+"\n"), 0o600)
		}
		if err != nil {
			http.Error(w, "couldn't save the Home Assistant token: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	s.dropDraft() // the saved setup holds the answers now
	release()     // the apply takes the lock itself
	m := s.startApply(s.who(r), ans.Apps)
	m["rev"] = revOf(true, s.answersOf(cfg, true))
	writeJSON(w, m)
}

func (s *Server) isRequiredSecret(comp, opt string) bool {
	c, ok := s.Catalog.Get(comp)
	if !ok {
		return false
	}
	for _, o := range c.Options {
		if o.Name == opt && o.Type == "secret" && !o.Generate {
			return true
		}
	}
	return false
}

// applyAnswers turns the wizard's answers into the config. Programs HEMB connects to but didn't install
// are kept as they are; installed apps that were unticked leave the config (HEMB stops managing them; it
// doesn't delete them or their data).
func (s *Server) applyAnswers(cfg config.Config, ans wizAnswers, reqHost string) (config.Config, error) {
	for name, p := range map[string]string{"settings folder": ans.DataDir, "media folder": ans.MediaDir} {
		p = strings.TrimSpace(p)
		if !strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
			return cfg, fmt.Errorf("the %s must be a full path like /srv/hemb", name)
		}
	}
	cfg.DataDir, cfg.MediaDir = filepath.Clean(strings.TrimSpace(ans.DataDir)), filepath.Clean(strings.TrimSpace(ans.MediaDir))
	if err := wizardShares(&cfg, ans); err != nil {
		return cfg, err
	}
	cfg.DownloadsDir = filepath.Join(filepath.Dir(cfg.MediaDir), "downloads") // beside media: same disk, instant moves
	if cfg.ServerName == "" {
		cfg.ServerName = s.Sys.Hostname
	}
	if cfg.ServerIP == "" {
		if h, _, err := net.SplitHostPort(reqHost); err == nil {
			reqHost = h
		}
		if a, err := netip.ParseAddr(reqHost); err == nil && a.Is4() && a.IsPrivate() {
			cfg.ServerIP = a.String() // the address the person reached this page on: links to apps use it
		}
	}
	home := config.Home{}
	if cfg.Home != nil {
		home = *cfg.Home
	}
	switch ans.Situation {
	case "fresh", "existing", "reinstall", "other":
		home.Kind = ans.Situation
	default:
		home.Kind = "fresh"
	}
	if ans.Platform != "" {
		if !slices.Contains(config.HomePlatforms, ans.Platform) {
			return cfg, fmt.Errorf("unknown platform %q", ans.Platform)
		}
		home.Platform, home.PlatformDetail = ans.Platform, strings.TrimSpace(ans.PlatformDetail)
	}
	cfg.Home = &home
	if home.Platform == "nas" {
		if d := strings.TrimSpace(ans.StackDir); d != "" {
			if !strings.HasPrefix(d, "/") || strings.Contains(d, "..") {
				return cfg, errors.New("the folder for compose files must be a full path like /srv/hemb/stack")
			}
			cfg.StackDir = filepath.Clean(d)
		}
		if ans.PUID < 0 || ans.PGID < 0 {
			return cfg, errors.New("the user and group numbers can't be negative")
		}
		if ans.PUID > 0 {
			cfg.PUID = ans.PUID
		}
		if ans.PGID > 0 {
			cfg.PGID = ans.PGID
		}
	}
	if ans.Voice != nil {
		v := *ans.Voice
		if v.Adopted == nil && cfg.Voice != nil {
			v.Adopted = cfg.Voice.Adopted // the wizard doesn't ask about it: keep the pipeline hemb voice adopt recorded
		}
		if v.Want == "no" {
			v = config.Voice{Want: "no"}
		}
		cfg.Voice = &v
	}
	if pm := ans.Proxmox; pm != nil && pm.URL != "" {
		if pm.Use && pm.Fingerprint == "" {
			return cfg, errors.New("connect to Proxmox on the Where step, or choose this machine")
		}
		had := cfg.Proxmox
		cfg.Proxmox = pm.toConfig()
		var sticks []config.ProxmoxUSB
		if had != nil {
			sticks = had.USB
		}
		cfg.Proxmox.SetUSB(pm.USB, sticks)
		if b := cfg.Proxmox.Backup; b != nil {
			if had != nil && had.Backup != nil && had.Backup.Storage == b.Storage {
				b.Since = had.Backup.Since
			} else {
				b.Since = time.Now().UTC().Truncate(time.Second)
			}
			if b.Server != nil && pm.BackupPass != "" {
				if err := cfg.SetSecret(config.BackupServerSecret, "password", pm.BackupPass); err != nil {
					return cfg, err
				}
			}
		}
		cfg = s.withNodeAgents(cfg) // the node agents paired on the Storage step
		if pm.Secret != "" {
			if err := cfg.SetProxmoxSecret(pm.Secret); err != nil {
				return cfg, err
			}
		}
		if m := pm.mediaShare(); m != nil && pm.ShareUser != "" && pm.SharePass != "" {
			if err := cfg.SetSecret(m.SecretName(), "username", pm.ShareUser); err != nil {
				return cfg, err
			}
			if err := cfg.SetSecret(m.SecretName(), "password", pm.SharePass); err != nil {
				return cfg, err
			}
		}
		for _, d := range pm.Drives {
			if d.Share != "" && pm.DriveSharePass != "" {
				if err := cfg.SetSecret(d.ShareSecret(), "password", pm.DriveSharePass); err != nil {
					return cfg, err
				}
			}
		}
	}

	old := map[string]config.Instance{}
	var kept []config.Instance
	for _, in := range cfg.Components {
		old[in.ID] = in
		if !in.Install && in.ID != "home-assistant" {
			kept = append(kept, in)
		}
	}
	if ans.Connect != nil {
		apps := ans.Apps
		if ans.Backups.Enabled {
			apps = append(slices.Clone(apps), "backrest")
		}
		var err error
		if kept, err = s.connected(cfg, *ans.Connect, apps); err != nil {
			return cfg, err
		}
	}
	seen := map[string]bool{}
	for _, id := range ans.Apps {
		c, ok := s.Catalog.Get(id)
		if !ok || !installable(c) || c.ConnectFirst || id == "backrest" || seen[id] {
			continue
		}
		if a := s.appInfo(c, cfg); a.Blocked {
			return cfg, fmt.Errorf("%s can't run here: %s", c.Name, a.Fit)
		}
		seen[id] = true
		in, had := old[id]
		if !had || !in.Install {
			in = config.Instance{ID: id, Install: true, Vars: in.Vars, Ports: in.Ports, Use: in.Use}
		}
		if off := s.fallbacks(c, in.Vars); len(off) > 0 {
			vars := map[string]string{}
			for k, v := range in.Vars {
				vars[k] = v
			}
			for k, v := range off {
				vars[k] = v
			}
			in.Vars = vars
		}
		if pm := ans.Proxmox; pm != nil && pm.Use && pm.Graphics != nil && proxmox.TakesGraphics(c) {
			in.Vars = withGraphics(in.Vars, slices.Contains(pm.Graphics, id))
		}
		kept = append(kept, in)
	}
	if ans.Backups.Enabled {
		in := old["backrest"]
		in.ID, in.Install, in.Host = "backrest", true, ""
		if in.Vars == nil {
			in.Vars = map[string]string{}
		}
		target := ans.Backups.Target
		if target != "share" && target != "usb" && target != "sftp" {
			target = "share"
		}
		var paths, quoted, inc []string
		for _, k := range []string{"photos", "homevideos", "music", "movies", "tv"} {
			if containsStr(ans.Backups.Include, k) {
				paths = append(paths, backupFolders[k])
				inc = append(inc, k)
			}
		}
		paths = append(paths, "/hemb-data") // app settings, recipes, calendars: always
		for _, p := range paths {
			quoted = append(quoted, strconv.Quote(p))
		}
		loc := strings.TrimSpace(ans.Backups.Location)
		if strings.ContainsAny(loc, "\r\n{}\"") {
			return cfg, errors.New("the backup location has characters HEMB can't use")
		}
		// backup_dir is the folder on this machine Backrest writes to (mounted as /backup in its container):
		// the drive itself, or where the shared folder is mounted. Backrest's starting config points there.
		dir := in.Vars["backup_dir"]
		switch {
		case target == "usb":
			dir = filepath.Clean(loc)
			if !strings.HasPrefix(loc, "/") || strings.Contains(loc, "..") || dir == "/" {
				return cfg, errors.New("write the USB drive's folder as a full path, like /mnt/backup")
			}
		case dir == "" || in.Vars["backup_target"] != target: // was a USB drive's folder: the share has its own place
			dir = defaultShareMount
		}
		if target == "share" && slices.ContainsFunc(cfg.Shares, func(x config.Share) bool { return x.At == defaultShareMount }) {
			dir = defaultShareMount // HEMB mounts the share there itself
		}
		in.Vars["backup_target"], in.Vars["backup_location"], in.Vars["backup_include"] = target, loc, strings.Join(inc, ",")
		in.Vars["backup_dir"] = dir
		in.Vars["backup_paths"] = strings.Join(paths, ", ")
		in.Vars["backup_paths_json"] = strings.Join(quoted, ", ")
		in.Vars["backup_to"] = describeTarget(target, loc, dir)
		kept = append(kept, in)
	}
	// The voice engines picked for this machine are installed like any app, and Home Assistant is pointed at
	// them (its stt and tts needs use them), so its Wyoming entries are made by the usual links.
	var engines []catalog.VoiceEngine
	if ans.HA.Enabled {
		engines = s.voiceEngines(cfg.Voice)
	}
	for _, e := range engines {
		c, _ := s.Catalog.Get(e.Component)
		in, had := old[e.Component]
		if !had || !in.Install {
			in = config.Instance{ID: e.Component, Install: true, Vars: in.Vars, Ports: in.Ports, Use: in.Use}
		}
		vars := map[string]string{}
		for k, v := range in.Vars {
			vars[k] = v
		}
		for k, v := range e.Vars {
			vars[k] = v
		}
		for _, o := range c.Options {
			if o.Name == "language" {
				vars["language"] = cfg.Voice.BaseLang()
			}
		}
		in.Vars = vars
		dup := false
		for i := range kept {
			if kept[i].ID == in.ID {
				dup = true
				if ans.Connect == nil || kept[i].Install { // one that runs already is used as it is
					kept[i] = in
				}
			}
		}
		if !dup {
			kept = append(kept, in)
		}
	}
	makeHA := ans.HA.Make && !ans.HA.Enabled
	cfg.HA.Later = !ans.HA.Enabled && (ans.HA.Later || makeHA)
	if makeHA {
		if err := planHAOS(&cfg, old); err != nil {
			return cfg, err
		}
	}
	if ans.HA.Enabled || makeHA {
		in := old["home-assistant"]
		if makeHA {
			in.ID, in.Install = "home-assistant", true // in its VM, once that is made
		} else {
			u, err := url.Parse(strings.TrimSpace(ans.HA.URL))
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
				return cfg, errors.New("write the Home Assistant address like http://homeassistant.local:8123")
			}
			cfg.HA.URL = strings.TrimRight(u.String(), "/")
			if in.Install && in.Host == "" && in.URL == "" {
				// HEMB installed Home Assistant Container on this machine: keep it HEMB's, at the address given
				in.ID = "home-assistant"
			} else {
				in.ID, in.Install, in.Host = "home-assistant", false, u.Hostname()
			}
		}
		if len(engines) == 2 {
			use := map[string]string{}
			for k, v := range in.Use {
				use[k] = v
			}
			use["stt"], use["tts"] = engines[0].Component, engines[1].Component
			in.Use = use
		} else if len(in.Use) > 0 {
			// don't leave Home Assistant pointed at an engine that left the list
			use := map[string]string{}
			for k, v := range in.Use {
				listed := false
				for _, other := range kept {
					listed = listed || other.ID == v
				}
				if listed || (k != "stt" && k != "tts") {
					use[k] = v
				}
			}
			in.Use = use
		}
		kept = append(kept, in)
	}
	cfg.Components = kept
	return cfg, cfg.Validate()
}

// defaultShareMount is where the instructions ask for a shared folder to be mounted.
const defaultShareMount = "/mnt/hemb-backup"

func describeTarget(target, loc, dir string) string {
	switch target {
	case "usb":
		if loc != "" {
			return "the USB drive at " + loc
		}
		return "a USB drive plugged into this machine"
	case "sftp":
		if loc != "" {
			return "the Linux machine at " + loc + " over SFTP"
		}
		return "another Linux machine over SFTP"
	default:
		if loc != "" {
			return "the shared folder " + loc + " (mounted at " + dir + " on this machine)"
		}
		return "a shared folder on another computer (mounted at " + dir + " on this machine)"
	}
}

// startApply runs apply in the background (or explains how to run it in a terminal when it can't).
func (s *Server) startApply(who events.Who, apps []string) map[string]any {
	if cfg, err := config.Load(s.ConfigPath); err == nil && clusterMode(cfg) {
		return s.startJob(who, apps, "apply", s.runCluster) // into guests on the cluster (proxmox.go)
	}
	return s.startJob(who, apps, "apply", s.runApply)
}

// startJob runs one change to the machine in the background, one at a time: apply, or removing an app. The
// dashboard follows its steps through /api/apply.
func (s *Server) startJob(who events.Who, apps []string, kind string, run func(context.Context, func(ops.StepResult)) []ops.StepResult) map[string]any {
	a := &s.apply
	a.mu.Lock()
	if a.Running {
		a.mu.Unlock()
		return a.snapshot()
	}
	a.Steps, a.Done, a.Started, a.Apps, a.Why, a.Kind = nil, false, time.Now(), apps, "", kind
	a.Stopping, a.Stopped = false, false
	can, why := canInstall()
	if !can {
		a.Mode, a.Why, a.Done = "terminal", why, true
		a.mu.Unlock()
		return a.snapshot()
	}
	// one change at a time on this machine: a terminal apply, an agent install or a config edit may be running
	lock, err := changelock.Acquire(s.lockPath(), "the web page's "+jobName(kind))
	if changelock.IsBusy(err) {
		a.Mode, a.Done = "busy", true
		a.Why = err.Error()
		a.Steps = []ops.StepResult{{Component: "hemb", Label: kind, Outcome: verbs.Outcome{Status: verbs.Failed,
			Detail: "not started: " + err.Error()}}}
		a.mu.Unlock()
		return a.snapshot()
	} else if err != nil {
		log.Printf("the change lock: %v (going on without it)", err)
	}
	a.Mode, a.Running = "apply", true
	ctx, cancel := context.WithTimeout(context.Background(), jobLimit)
	view := &live.View{}
	ctx = live.With(ctx, view.Hear)
	a.now, a.cancel = view, cancel
	a.mu.Unlock()
	// on the disk too, so a power cut or a crash mid-job is found and offered to finish (journal, /api/apply/resume)
	jr, err := journal.Start(s.statePath(), kind, apps, nil, "web", who)
	if err != nil {
		log.Printf("the job journal: %v (going on without it)", err)
	}
	ctx = events.With(ctx, jr.Who())

	a.jobs.Go(func() {
		defer cancel()
		defer lock.Release() // also let go if the job crashes; a dead process lets go by itself
		step := func(sr ops.StepResult) {
			a.mu.Lock()
			a.Steps = append(a.Steps, sr)
			a.mu.Unlock()
			jr.Step(journal.Step{Component: sr.Component, Label: sr.Label, Status: string(sr.Outcome.Status), Detail: sr.Outcome.Detail})
		}
		results := guardJob(kind, func() []ops.StepResult { return run(ctx, step) }, step)
		jr.Finish(ctx.Err() != nil)
		if b, err := json.MarshalIndent(ops.WithoutLogs(results), "", "  "); err == nil && kind == "apply" { // feeds "Needs you"
			_ = os.MkdirAll(filepath.Dir(LastApplyFile), 0o755)
			_ = atomicfile.Write(LastApplyFile, b, 0o644)
		}
		keepCopy(s.ConfigPath)
		a.mu.Lock()
		a.Running, a.Done, a.Stopped = false, true, ctx.Err() != nil
		a.mu.Unlock()
		cctx, ccancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer ccancel()
		s.safeCheck(cctx)
	})
	return a.snapshot()
}

// jobLimit is a last resort for a job that never ends. Each step has its own limits (ops.limitsFor), so a big
// setup on a slow connection isn't cut off here.
const jobLimit = 24 * time.Hour

// handleStop ends the running job: the step it's on is ended, nothing new is started, and what's done stays. The
// dashboard then offers to finish it, like any job that was cut off.
func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	a := &s.apply
	a.mu.Lock()
	if !a.Running {
		a.mu.Unlock()
		http.Error(w, "nothing is running", http.StatusConflict)
		return
	}
	first := !a.Stopping
	a.Stopping = true
	a.cancel()
	a.mu.Unlock()
	if first {
		who := s.who(r)
		if job, ok := journal.Last(s.statePath()); ok {
			who.Job = job.ID
		}
		events.Record(who, events.Event{Kind: events.Job, Level: "info", Text: "pressed Stop: " + jobName(a.Kind)})
	}
	writeJSON(w, a.snapshot())
}

// handleRetry runs the last job again, after a step failed or the person stopped it. Every step checks first, so
// what worked is left alone.
func (s *Server) handleRetry(w http.ResponseWriter, r *http.Request) {
	s.apply.mu.Lock()
	running := s.apply.Running
	s.apply.mu.Unlock()
	if running {
		http.Error(w, "it's still running", http.StatusConflict)
		return
	}
	job, ok := journal.Last(s.statePath())
	if !ok {
		http.Error(w, "nothing to try again", http.StatusConflict)
		return
	}
	s.runAgain(w, s.who(r), job)
}

func (s *Server) statePath() string { return paths.State(s.ConfigPath) }

// interrupted is the last job when it was cut off (power cut, crash, stopped) and nothing is running now: what
// the dashboard offers to finish.
func (s *Server) interrupted() map[string]any {
	s.apply.mu.Lock()
	running := s.apply.Running
	s.apply.mu.Unlock()
	if running {
		return nil
	}
	job, ok := journal.Last(s.statePath())
	if !ok {
		return nil
	}
	in, why := job.Interrupted()
	if !in {
		return nil
	}
	return map[string]any{"kind": job.Kind, "apps": job.Apps, "by": job.By, "started": job.Started, "what": job.Describe(),
		"why": why, "last_step": job.LastStep(), "steps": len(job.Steps)}
}

// applyView is the running job, plus the interrupted one to offer.
func (s *Server) applyView() map[string]any {
	m := s.apply.snapshot()
	if in := s.interrupted(); in != nil {
		m["interrupted"] = in
	}
	return m
}

// handleResume finishes an interrupted job by running it again: every step checks first, so what was done is
// left alone and the rest is done. A removal is finished as a removal; anything else as an apply, which makes
// guests on a cluster first when the setup puts apps in guests.
func (s *Server) handleResume(w http.ResponseWriter, r *http.Request) {
	in := s.interrupted()
	if in == nil {
		http.Error(w, "nothing to finish: the last job ended", http.StatusConflict)
		return
	}
	job, _ := journal.Last(s.statePath())
	s.runAgain(w, s.who(r), job)
}

// runAgain starts a job like the one recorded.
func (s *Server) runAgain(w http.ResponseWriter, who events.Who, job journal.Job) {
	cfg, err := config.Load(s.ConfigPath)
	if job.Kind == journal.Remove && len(job.Apps) == 1 {
		here := err != nil // a config that can't be read: the removal itself says so
		for _, c := range cfg.Components {
			here = here || c.ID == job.Apps[0]
		}
		if !here {
			http.Error(w, job.Apps[0]+" is removed already", http.StatusConflict)
			return
		}
		writeJSON(w, s.startRemove(who, job.Apps[0]))
		return
	}
	apps := job.Apps
	if err == nil && len(apps) == 0 {
		for _, c := range cfg.Components {
			if c.Install {
				apps = append(apps, c.ID)
			}
		}
	}
	writeJSON(w, s.startApply(who, apps))
}

// handleDismiss: the person doesn't want the interrupted job finished.
func (s *Server) handleDismiss(w http.ResponseWriter, r *http.Request) {
	if err := journal.Dismiss(s.statePath(), s.who(r)); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, s.applyView())
}

// jobName is how a job is named to whoever finds HEMB busy.
func jobName(kind string) string {
	if kind == "remove" {
		return "removal of an app"
	}
	return "install"
}

func (s *Server) lockPath() string {
	if s.LockPath != "" {
		return s.LockPath
	}
	return filepath.Join(paths.State(s.ConfigPath), "hemb.lock")
}

// editLock holds the change lock while a handler reads, changes and saves the config, so an apply or another edit
// can't lose the change. When HEMB is busy it answers 409 with who holds it, and ok is false.
func (s *Server) editLock(w http.ResponseWriter) (release func(), ok bool) {
	l, err := changelock.Acquire(s.lockPath(), "a change saved from the web page")
	if changelock.IsBusy(err) {
		http.Error(w, err.Error(), http.StatusConflict)
		return nil, false
	}
	if err != nil {
		log.Printf("the change lock: %v (going on without it)", err)
	}
	return l.Release, true
}

// guardJob runs a background job and turns a crash inside it (a bug, or an answer from another program that
// HEMB didn't expect) into a failed step, so the web page keeps running, the job shows as finished and the
// next one can start. A crash in a goroutine would otherwise end the whole program.
func guardJob(kind string, run func() []ops.StepResult, progress func(ops.StepResult)) (results []ops.StepResult) {
	defer func() {
		if v := recover(); v != nil {
			log.Printf("%s crashed: %v\n%s", kind, v, debug.Stack())
			sr := ops.StepResult{Component: "hemb", Label: kind, Outcome: verbs.Outcome{Status: verbs.Failed,
				Detail: fmt.Sprintf("HEMB hit a bug and stopped this %s: %v (details in HEMB's log; please report it)", kind, v)}}
			progress(sr)
			results = append(results, sr)
		}
	}()
	return run()
}

func (s *Server) runApply(ctx context.Context, progress func(ops.StepResult)) []ops.StepResult {
	cfg, err := config.Load(s.ConfigPath)
	if err != nil {
		sr := ops.StepResult{Component: "hemb", Label: "config", Outcome: verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}}
		progress(sr)
		return []ops.StepResult{sr}
	}
	p := engine.Build(cfg.For(events.From(ctx)), s.Catalog, sysinfo.Read())
	r := verbs.New(ha.New(cfg.HA.URL, cfg.Token()), cfg.StackDir, false)
	return ops.Apply(ctx, p, r, progress)
}

// handleAddApp is the dashboard's Install button: add one app to the config and apply.
func (s *Server) handleAddApp(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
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
	c, ok := s.Catalog.Get(req.ID)
	if !ok || !installable(c) {
		http.Error(w, "HEMB can't install that", http.StatusBadRequest)
		return
	}
	if a := s.appInfo(c, cfg); a.Blocked {
		http.Error(w, c.Name+" can't run here: "+a.Fit, http.StatusBadRequest)
		return
	}
	var apps []string
	for _, in := range cfg.Components {
		if in.ID == c.ID {
			http.Error(w, c.Name+" is already in this home", http.StatusConflict)
			return
		}
		if in.Install {
			apps = append(apps, in.ID)
		}
	}
	cfg.Components = append(cfg.Components, config.Instance{ID: c.ID, Install: true})
	cfg = cfg.For(s.who(r))
	if err := cfg.Save(s.ConfigPath); err != nil {
		http.Error(w, "couldn't save: "+err.Error(), http.StatusInternalServerError)
		return
	}
	release() // the apply takes the lock itself
	writeJSON(w, s.startApply(s.who(r), append(apps, c.ID)))
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// handleRemoveApp is the Remove button on an app: take it out of this home, keeping its data (hemb remove).
func (s *Server) handleRemoveApp(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	cfg, configured, err := s.loadConfig()
	if err != nil || !configured {
		http.Error(w, "finish setup first", http.StatusConflict)
		return
	}
	found := false
	for _, in := range cfg.Components {
		found = found || in.ID == req.ID
	}
	if !found {
		http.Error(w, req.ID+" isn't in this home", http.StatusBadRequest)
		return
	}
	if can, why := canInstall(); !can {
		http.Error(w, "This page can't take apps down here ("+why+"). On this machine, run: sudo hemb remove "+req.ID, http.StatusConflict)
		return
	}
	writeJSON(w, s.startRemove(s.who(r), req.ID))
}

// startRemove takes one app out in the background (hemb remove), keeping its data.
func (s *Server) startRemove(who events.Who, id string) map[string]any {
	return s.startJob(who, []string{id}, "remove", func(ctx context.Context, progress func(ops.StepResult)) []ops.StepResult {
		cfg, err := config.Load(s.ConfigPath)
		if err != nil {
			sr := ops.StepResult{Component: id, Label: "config", Outcome: verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}}
			progress(sr)
			return []ops.StepResult{sr}
		}
		cfg = cfg.For(events.From(ctx))
		sys := sysinfo.Read()
		before := engine.Build(cfg, s.Catalog, sys)
		after := engine.Build(ops.Without(cfg, id), s.Catalog, sys)
		r := verbs.New(ha.New(cfg.HA.URL, cfg.Token()), cfg.StackDir, false)
		results, _ := ops.Remove(ctx, before, after, r, s.Catalog, id, progress)
		return results
	})
}
