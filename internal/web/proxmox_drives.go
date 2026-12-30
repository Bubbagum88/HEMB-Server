package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/paths"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
)

// The Storage step on a cluster: drives plugged into a node (docs/proxmox.md, "Drives on a node"). HEMB's agent goes
// on a node only when the person lets it in with a one-time key; it lists the node's drives without changing them.
// Nothing is mounted before Install, and only the drive the person picked and confirmed.

// nodeAgentsFile keeps the node agents paired during the wizard until Install saves them with the rest of the
// answers (the config isn't written before Install). The agents' keys are secrets beside the config, as always.
func (s *Server) nodeAgentsFile() string {
	return filepath.Join(paths.State(s.ConfigPath), "proxmox-node-agents.json")
}

func (s *Server) nodeAgents() map[string]config.Machine {
	m := map[string]config.Machine{}
	if b, err := os.ReadFile(s.nodeAgentsFile()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// withNodeAgents is cfg with the node agents paired in the wizard.
func (s *Server) withNodeAgents(cfg config.Config) config.Config {
	na := s.nodeAgents()
	if len(na) == 0 {
		return cfg
	}
	ms := map[string]config.Machine{}
	for k, v := range cfg.Machines {
		ms[k] = v
	}
	for k, v := range na {
		if _, ok := ms[k]; !ok {
			ms[k] = v
		}
	}
	cfg.Machines = ms
	return cfg
}

// handleNodeKey: the command that lets HEMB into the nodes once (root's authorized_keys is shared by the cluster).
func (s *Server) handleNodeKey(w http.ResponseWriter, r *http.Request) {
	_, cmd, err := proxmox.NodeKey(paths.State(s.ConfigPath))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"command": cmd})
}

// handleNodePair puts the agent on the nodes named (all that lack it) with that key, pairs with each, and takes the
// key out after the last one.
func (s *Server) handleNodePair(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Proxmox *wizProxmox `json:"proxmox"`
		Nodes   []string    `json:"nodes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	cfg, _, err := s.loadConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	cfg = cfg.For(s.who(r))
	cfg = s.withNodeAgents(cfg)
	c, err := s.pmClient(cfg, req.Proxmox)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	f, err := proxmox.Read(ctx, c)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	var nodes []proxmox.Node
	for _, name := range req.Nodes {
		found := false
		for _, n := range f.Nodes {
			if n.Name == name {
				nodes, found = append(nodes, n), true
			}
		}
		if !found {
			http.Error(w, "no node "+name, http.StatusBadRequest)
			return
		}
	}
	if len(nodes) == 0 {
		http.Error(w, "no node named", http.StatusBadRequest)
		return
	}
	var log []string
	mk, err := newMaker(c, func(_, msg string) { log = append(log, msg) })
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	mk.Version = s.Version
	na := s.nodeAgents()
	var hosts []string
	for i, n := range nodes {
		host, err := mk.PairNode(ctx, &cfg, n, paths.State(s.ConfigPath), i < len(nodes)-1)
		if err != nil {
			http.Error(w, n.Name+": "+err.Error(), http.StatusBadGateway)
			return
		}
		na[host] = cfg.Machines[host]
		hosts = append(hosts, host)
		b, _ := json.MarshalIndent(na, "", "  ")
		if err := atomicfile.Write(s.nodeAgentsFile(), b, 0o600); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	writeJSON(w, map[string]any{"hosts": hosts, "log": log})
}

// pmNodeDrives is one node's drives as the page shows them.
type pmNodeDrives struct {
	Node   string        `json:"node"`
	Agent  bool          `json:"agent"`
	Error  string        `json:"error,omitempty"`
	Drives []agent.Drive `json:"drives"`
	// SMB is Samba on the node (its shares, so one made by hand is kept), and Addr the node's address.
	SMB *agent.SMBState `json:"smb,omitempty"`
	// USB are the sticks an app could use (the Guests step), as the config keeps them, without a guest.
	USB      []config.ProxmoxUSB `json:"usb,omitempty"`
	USBError string              `json:"usb_error,omitempty"`
	// GPUs are the graphics the node can lend its containers.
	GPUs []agent.GPU `json:"gpus,omitempty"`
	Addr string      `json:"addr,omitempty"`
}

// agentFor is the client for a paired machine; tests replace it.
var agentFor = func(cfg config.Config, host string) (proxmox.NodeAgent, error) { return agent.For(cfg, host) }

// handleNodeDrives lists the drives on every node whose agent HEMB has (read-only).
func (s *Server) handleNodeDrives(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Nodes []string `json:"nodes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	cfg, _, err := s.loadConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	cfg = s.withNodeAgents(cfg)
	sort.Strings(req.Nodes)
	out := []pmNodeDrives{}
	for _, n := range req.Nodes {
		nd := pmNodeDrives{Node: n, Drives: []agent.Drive{}}
		if h := proxmox.NodeHost(cfg, n); h != "" {
			nd.Agent = true
			ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
			if ag, err := agentFor(cfg, h); err != nil {
				nd.Error = err.Error()
			} else if d, err := ag.Drives(ctx); err != nil {
				nd.Error = err.Error()
			} else {
				nd.Drives, nd.Addr = d, h
				if ds, err := ag.USB(ctx); err == nil { // an agent from before USB sticks has none to show
					for _, d := range ds {
						nd.USB = append(nd.USB, proxmox.StickFor(n, "", d, ds))
					}
				} else {
					nd.USBError = err.Error()
				}
				if g, err := ag.GPUs(ctx); err == nil {
					nd.GPUs = g
				}
				if st, err := ag.SMB(ctx); err == nil {
					nd.SMB = &st
				}
			}
			cancel()
		}
		out = append(out, nd)
	}
	writeJSON(w, out)
}

// pmSelf is the container HEMB itself runs in, found by its name, so the page can offer to right-size it.
type pmSelf struct {
	ID      int    `json:"id"`
	Node    string `json:"node"`
	Name    string `json:"name"`
	MemMB   int    `json:"mem_mb"`
	Suggest int    `json:"suggest_mb"`
}

// selfMB is what HEMB's own container needs: HEMB itself is small, and its apps go into their own guests.
const selfMB = 512

func (s *Server) selfGuest(f proxmox.Facts) *pmSelf {
	host := strings.ToLower(s.Sys.Hostname)
	for _, g := range f.Guests {
		if g.Kind == "lxc" && host != "" && strings.ToLower(g.Name) == host {
			return &pmSelf{ID: g.ID, Node: g.Node, Name: g.Name, MemMB: g.MemMB, Suggest: selfMB}
		}
	}
	return nil
}

// handleSelfSize sets the memory of HEMB's own container (only that one, found again by name).
func (s *Server) handleSelfSize(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Proxmox *wizProxmox `json:"proxmox"`
		MB      int         `json:"mb"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || req.MB < 256 || req.MB > 65536 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	cfg, _, err := s.loadConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	c, err := s.pmClient(cfg, req.Proxmox)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	f, err := proxmox.Read(ctx, c)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	me := s.selfGuest(f)
	if me == nil {
		http.Error(w, "HEMB's own container isn't on this cluster (no container named "+s.Sys.Hostname+")", http.StatusConflict)
		return
	}
	if err := c.SetLXCMemory(ctx, me.Node, me.ID, req.MB); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	events.Record(s.who(r), events.Event{Kind: events.Setting, Level: "done", Text: fmt.Sprintf("changed the memory of HEMB's own container (%s on %s)", me.Name, me.Node),
		Changes: []events.Change{{What: "memory", Old: fmt.Sprintf("%d MB", me.MemMB), New: fmt.Sprintf("%d MB", req.MB)}}})
	me.MemMB = req.MB
	writeJSON(w, me)
}
