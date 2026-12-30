package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/discover"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/ha"
)

// listenOpts lets tests point HEMB's own listening at fake devices.
var listenOpts discover.Options

// handleDevices is the Devices tab: Home Assistant's discovered speakers, TVs and Cast devices (GET), and,
// when the person presses "Look on my networks" (POST), HEMB's own mDNS and SSDP questions on the networks
// they listed in setup, and nowhere else.
func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	cfg, configured, err := s.loadConfig()
	if err != nil || !configured {
		http.Error(w, "finish setup first", http.StatusConflict)
		return
	}
	listen := r.Method == http.MethodPost
	var nets []netip.Prefix
	var listed []string
	if cfg.Home != nil {
		listed = cfg.Home.Networks
		for _, n := range cfg.Home.Networks {
			if p, err := netip.ParsePrefix(n); err == nil {
				nets = append(nets, p.Masked())
			}
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	rep := discover.Gather(ctx, s.Catalog.Devices, ha.New(cfg.HA.URL, cfg.Token()), nets, listen && len(nets) > 0, listenOpts)
	if listen && len(nets) == 0 {
		rep.Listen = "no networks listed yet: add them under Change setup (HEMB only looks where you say)"
	}
	writeJSON(w, map[string]any{"report": rep, "networks": listed, "ha_url": cfg.HA.URL})
}

// handleDeviceAdd presses Configure on one of Home Assistant's discovered cards and shares the new player with
// the voice assistant.
func (s *Server) handleDeviceAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FlowID string `json:"flow_id"`
		Domain string `json:"domain"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || req.FlowID == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if _, ok := s.Catalog.Devices.ByDomain(req.Domain); !ok {
		http.Error(w, req.Domain+" isn't a kind of player HEMB knows", http.StatusBadRequest)
		return
	}
	cfg, configured, err := s.loadConfig()
	if err != nil || !configured {
		http.Error(w, "finish setup first", http.StatusConflict)
		return
	}
	c := ha.New(cfg.HA.URL, cfg.Token())
	if !c.HasToken() {
		http.Error(w, discover.ErrNoToken.Error(), http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	msg, err := c.AddPlayer(ctx, req.FlowID, req.Domain)
	var np ha.ErrNeedsPerson
	switch {
	case errors.As(err, &np):
		writeJSON(w, map[string]any{"ok": false, "detail": np.Why, "url": cfg.HA.URL + "/config/integrations/dashboard"})
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadGateway)
	default:
		events.Record(s.who(r), events.Event{Kind: events.Setting, Level: "done", Text: "added a player to Home Assistant (" + req.Domain + "): " + msg})
		writeJSON(w, map[string]any{"ok": true, "detail": msg})
	}
}
