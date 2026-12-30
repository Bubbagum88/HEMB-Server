package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/nas"
	"github.com/Bubbagum88/hemb-server/internal/scan"
	"github.com/Bubbagum88/hemb-server/internal/setupcopy"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// The Welcome step's answers that change what the rest of setup does: programs that already run (HEMB connects to
// them instead of installing a second one), a rebuild (an earlier setup is brought back), and a NAS (its folders).

// wizConnect is a program the person has already, that HEMB connects to and never installs or changes.
type wizConnect struct {
	ID    string         `json:"id"`
	Name  string         `json:"name,omitempty"`  // only on the way out
	Stack string         `json:"stack,omitempty"` // its Compose project on this machine
	Ports map[string]int `json:"ports,omitempty"` // where it isn't on its usual port
	Host  string         `json:"host,omitempty"`  // another machine
	URL   string         `json:"url,omitempty"`   // its full address, when that's what the person gave
}

func (s *Server) wizConnects(cfg config.Config) []wizConnect {
	out := []wizConnect{}
	for _, in := range cfg.Components {
		if in.Install || in.ID == "home-assistant" { // Home Assistant has a step of its own
			continue
		}
		c := wizConnect{ID: in.ID, Name: in.ID, Stack: in.Stack, Ports: in.Ports, Host: in.Host, URL: in.URL}
		if comp, ok := s.Catalog.Get(in.ID); ok {
			c.Name = comp.Name
		}
		out = append(out, c)
	}
	return out
}

// connected turns the wizard's list into the config's: a program that was connected before keeps everything else
// said about it, one that left the list is forgotten (nothing happens to the program itself).
func (s *Server) connected(cfg config.Config, list []wizConnect, apps []string) ([]config.Instance, error) {
	old := map[string]config.Instance{}
	for _, in := range cfg.Components {
		if !in.Install {
			old[in.ID] = in
		}
	}
	var out []config.Instance
	for _, c := range list {
		comp, known := s.Catalog.Get(c.ID)
		in, had := old[c.ID]
		if !known && !had {
			return nil, fmt.Errorf("HEMB doesn't know the program %q", c.ID)
		}
		if c.ID == "home-assistant" {
			continue
		}
		if slices.Contains(apps, c.ID) {
			return nil, fmt.Errorf("%s runs already: connect to it or install one, not both", comp.Name)
		}
		in.ID, in.Stack, in.Ports, in.Host, in.URL = c.ID, c.Stack, c.Ports, c.Host, c.URL
		out = append(out, in)
	}
	return out, nil
}

// listContainers reads this machine's containers (tests replace it).
var listContainers = stacks.ListAll

type runningProgram struct {
	wizConnect
	Service string `json:"service"`           // the container or Compose service
	State   string `json:"state"`             // running, exited...
	Hidden  int    `json:"hidden,omitempty"`  // its usual port, when nothing outside its own Docker network reaches it
	Address int    `json:"address,omitempty"` // the port it's on
}

// handleRunning lists the programs already in this machine's Docker that HEMB could connect to. It only reads.
func (s *Server) handleRunning(w http.ResponseWriter, r *http.Request) {
	list, err := listContainers(r.Context(), s.Catalog)
	if err != nil {
		writeJSON(w, map[string]any{"error": "Docker couldn't say what runs here: " + err.Error()})
		return
	}
	programs, others, own := []runningProgram{}, []string{}, []string{}
	for _, p := range list {
		if p.HEMB {
			for _, sv := range p.Services {
				if sv.Component != "" && sv.State == "running" {
					own = append(own, sv.Component)
				}
			}
			continue
		}
		for _, sv := range p.Services {
			c, ok := s.Catalog.Get(sv.Component)
			if !ok {
				others = append(others, sv.Name)
				continue
			}
			x := runningProgram{wizConnect: wizConnect{ID: c.ID, Name: c.Name, Stack: p.Name, Ports: sv.Ports}, Service: sv.Name, State: sv.State}
			if len(c.Provides) > 0 && c.Provides[0].Port > 0 {
				e := c.Provides[0]
				x.Address = e.Port
				if hp, ok := sv.Ports[e.Kind]; ok {
					x.Address = hp
				} else if _, ok := sv.Published[e.Port]; !ok && !sv.HostNet && sv.State == "running" {
					x.Address, x.Hidden = 0, e.Port
				}
			}
			programs = append(programs, x)
		}
	}
	writeJSON(w, map[string]any{"programs": programs, "others": others, "own": own})
}

// handleIdentify asks one address the person typed which program it is. Nothing else is looked at.
func (s *Server) handleIdentify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Address string `json:"address"`
		As      string `json:"as"` // the person says which program it is
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	addr := strings.TrimSpace(req.Address)
	if !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	u, err := url.Parse(addr)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		http.Error(w, "write the address you open it at, like http://192.168.1.20:8096", http.StatusBadRequest)
		return
	}
	port, _ := strconv.Atoi(u.Port())
	if port == 0 {
		port = map[string]int{"http": 80, "https": 443}[u.Scheme]
	}
	full := strings.TrimRight((&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String(), "/")
	out := []wizConnect{}
	if c, ok := s.Catalog.Get(req.As); ok {
		out = append(out, wizConnect{ID: c.ID, Name: c.Name, URL: full})
	} else {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		pages := &catalog.Catalog{} // a web address: only the programs that say who they are on a web page
		for _, c := range s.Catalog.List {
			if c.Identify != nil && c.Identify.Probe == "http" {
				pages.List = append(pages.List, c)
			}
		}
		for _, f := range scan.IdentifyAt(ctx, pages, u.Hostname(), port) {
			if f.Sure {
				out = append(out, wizConnect{ID: f.ID, Name: f.Name, URL: full})
			}
		}
	}
	for i := range out { // plain http on the usual port is just the machine's name
		if c, _ := s.Catalog.Get(out[i].ID); u.Scheme == "http" && strings.Trim(u.Path, "/") == "" && len(c.Provides) > 0 && c.Provides[0].Port == port {
			out[i].Host, out[i].URL = u.Hostname(), ""
		}
	}
	writeJSON(w, map[string]any{"found": out, "address": full})
}

// restorable is an earlier setup as the page shows it.
type restorable struct {
	Path    string    `json:"path"`
	Server  string    `json:"server"`
	Saved   time.Time `json:"saved"`
	Apps    []string  `json:"apps"`
	DataDir string    `json:"data_dir"`
	Missing []string  `json:"missing"` // apps with no data folder there: they'd start empty
	Secrets int       `json:"secrets"`
	Cluster bool      `json:"cluster"` // its apps are in Proxmox guests
}

func (s *Server) restorable(c setupcopy.Copy) restorable {
	cfg := c.Moved(s.ConfigPath, "")
	out := restorable{Path: c.Path, Server: cfg.ServerName, Saved: c.Saved, DataDir: cfg.DataDir, Secrets: c.Secrets,
		Apps: []string{}, Missing: []string{}, Cluster: cfg.Proxmox != nil && cfg.Proxmox.InGuests}
	p := engine.Build(cfg, s.Catalog, s.Sys)
	for _, n := range p.Nodes {
		if !n.Instance.Install {
			continue
		}
		out.Apps = append(out.Apps, n.Component.Name)
		if !n.Instance.InstallsHere() {
			continue
		}
		want, _ := verbs.FoldersToMake(n.Component, p.Vars(n, nil, nil))
		if slices.ContainsFunc(want, func(f string) bool {
			return strings.HasPrefix(f, cfg.DataDir+"/") && !strings.HasPrefix(f, cfg.MediaDir+"/")
		}) {
			out.Missing = append(out.Missing, n.Component.Name)
		}
	}
	return out
}

// handleRestoreLook finds earlier setups: in the folder the person named, or where a data folder usually is.
func (s *Server) handleRestoreLook(w http.ResponseWriter, r *http.Request) {
	path, ok := restorePath(w, r, true)
	if !ok {
		return
	}
	var copies []setupcopy.Copy
	msg := ""
	if path == "" {
		copies = setupcopy.Usual(5 * time.Second)
	} else if c, err := setupcopy.At(path); err == nil {
		copies = append(copies, c)
	} else if !errors.Is(err, fs.ErrNotExist) {
		msg = err.Error()
	}
	found := []restorable{}
	for _, c := range copies {
		found = append(found, s.restorable(c))
	}
	writeJSON(w, map[string]any{"path": path, "found": found, "error": msg})
}

func restorePath(w http.ResponseWriter, r *http.Request, emptyOK bool) (string, bool) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return "", false
	}
	p := strings.TrimSpace(req.Path)
	if p == "" && emptyOK {
		return "", true
	}
	if !strings.HasPrefix(p, "/") || slices.Contains(strings.Split(p, "/"), "..") {
		http.Error(w, "write a full path, like /srv/hemb", http.StatusBadRequest)
		return "", false
	}
	return filepath.Clean(p), true
}

// handleRestore brings an earlier setup back: its answers, passwords and keys. Nothing is installed yet; the page
// opens on the review, where the person checks it and presses Install.
func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	path, ok := restorePath(w, r, false)
	if !ok {
		return
	}
	release, ok := s.editLock(w)
	if !ok {
		return
	}
	defer release()
	c, err := setupcopy.At(path)
	if err == nil {
		err = c.Restore(s.ConfigPath, "")
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	s.dropDraft()
	events.Record(s.who(r), events.Event{Kind: events.Setting, Level: "done", Text: "an earlier setup was brought back from " + c.Path})
	w.WriteHeader(http.StatusNoContent)
}

// detectNAS is which NAS system HEMB runs on ("" when none); tests replace it.
var detectNAS = func() string { return nas.Detect("/") }

// handleNAS suggests folders and an owner for the NAS the person said this is.
func (s *Server) handleNAS(w http.ResponseWriter, r *http.Request) {
	p, ok := nas.For(r.URL.Query().Get("which"), "/", s.ConfigPath)
	if !ok {
		writeJSON(w, nil)
		return
	}
	writeJSON(w, p)
}

// keepCopy puts a copy of the setup beside the apps' data after a change, for a rebuild (tests replace it).
var keepCopy = func(configPath string) {
	if err := setupcopy.Save(configPath); err != nil {
		log.Printf("couldn't keep a copy of the setup with the apps' data: %v", err)
		events.Add("failed", "couldn't keep a copy of HEMB's setup with the apps' data (a rebuild needs it): "+err.Error())
	}
}
