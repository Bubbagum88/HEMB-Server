// Package hatest is a fake Home Assistant for tests of packages that talk to it: the REST config entries and
// the websocket API's Assist pipelines and entity registry, speaking real WebSocket frames. Only tests import it.
package hatest

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Token is the only token the fake accepts.
const Token = "tok"

// HA is the fake's state. Change it under Mu between calls.
type HA struct {
	Mu        sync.Mutex
	Entries   []map[string]any // entry_id, domain, title, state
	Entities  []map[string]any // entity_id, config_entry_id, platform, disabled_by
	Pipelines []map[string]any
	Preferred string
	Calls     []string                   // websocket command types, in order
	Backups   []map[string]any           // backup_id, name, date
	BackupErr string                     // when set, a backup fails with this reason
	ConfigErr string                     // when set, the configuration check fails with this error
	Reloads   int                        // homeassistant.reload_all calls
	Exposed   map[string]map[string]bool // entity_id -> assistant -> exposed (homeassistant/expose_entity)
	// Flows are discovered cards (config_entries/flow/progress items: flow_id, handler, step_id, context).
	// Finishing one with an empty form turns it into an entry titled by its context name, unless Pairing
	// names it: then HA answers with that error, the way a TV that wasn't accepted does.
	Flows   []map[string]any
	Pairing map[string]string // flow_id -> error key
	Ignored []string          // flow_ids ignored
	URL     string
	next    int
}

// Start runs the fake until the test ends.
func Start(t *testing.T, h *HA) *HA {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/websocket":
			h.serveWS(t, w, r)
		case r.Header.Get("Authorization") != "Bearer "+Token:
			w.WriteHeader(401)
		case r.URL.Path == "/api/":
			json.NewEncoder(w).Encode(map[string]string{"message": "API running."})
		case strings.HasPrefix(r.URL.Path, "/api/config/config_entries/flow/"):
			h.serveFlow(w, r, strings.TrimPrefix(r.URL.Path, "/api/config/config_entries/flow/"))
		case r.URL.Path == "/api/config/config_entries/entry":
			h.Mu.Lock()
			json.NewEncoder(w).Encode(h.Entries)
			h.Mu.Unlock()
		case r.URL.Path == "/api/config/core/check_config":
			h.Mu.Lock()
			if h.ConfigErr != "" {
				json.NewEncoder(w).Encode(map[string]any{"result": "invalid", "errors": h.ConfigErr})
			} else {
				json.NewEncoder(w).Encode(map[string]any{"result": "valid", "errors": nil})
			}
			h.Mu.Unlock()
		case r.URL.Path == "/api/services/homeassistant/reload_all":
			h.Mu.Lock()
			h.Reloads++
			h.Mu.Unlock()
			w.Write([]byte("[]"))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	h.URL = srv.URL
	return h
}

// Pipeline returns the pipeline named name, or nil.
func (h *HA) Pipeline(name string) map[string]any {
	h.Mu.Lock()
	defer h.Mu.Unlock()
	for _, p := range h.Pipelines {
		if p["name"] == name {
			return p
		}
	}
	return nil
}

// Changed says whether any command that changes Home Assistant's setup was sent (a new backup doesn't count).
func (h *HA) Changed() bool {
	h.Mu.Lock()
	defer h.Mu.Unlock()
	for _, c := range h.Calls {
		switch c {
		case "assist_pipeline/pipeline/create", "assist_pipeline/pipeline/update", "assist_pipeline/pipeline/set_preferred", "assist_pipeline/pipeline/delete", "backup/delete",
			"homeassistant/expose_entity":
			return true
		}
	}
	return false
}

func (h *HA) serveWS(t *testing.T, w http.ResponseWriter, r *http.Request) {
	conn, brw, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	defer conn.Close()
	sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n")
	brw.Flush()
	send := func(v any) {
		b, _ := json.Marshal(v)
		hdr := []byte{0x81, 0}
		switch n := len(b); {
		case n < 126:
			hdr[1] = byte(n)
		case n <= 0xFFFF:
			hdr[1] = 126
			hdr = binary.BigEndian.AppendUint16(hdr, uint16(n))
		default:
			hdr[1] = 127
			hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
		}
		conn.Write(append(hdr, b...))
	}
	read := func() map[string]any {
		for {
			op, p, err := readFrame(brw.Reader)
			if err != nil || op == 8 {
				return nil
			}
			if op != 1 {
				continue
			}
			var m map[string]any
			json.Unmarshal(p, &m)
			return m
		}
	}
	send(map[string]any{"type": "auth_required", "ha_version": "2026.11.0"})
	if m := read(); m == nil || m["access_token"] != Token {
		send(map[string]any{"type": "auth_invalid", "message": "Invalid access token"})
		return
	}
	send(map[string]any{"type": "auth_ok"})
	for {
		m := read()
		if m == nil {
			return
		}
		id, typ := m["id"], m["type"].(string)
		ok := func(res any) { send(map[string]any{"id": id, "type": "result", "success": true, "result": res}) }
		h.Mu.Lock()
		h.Calls = append(h.Calls, typ)
		switch typ {
		case "assist_pipeline/pipeline/list":
			ok(map[string]any{"pipelines": h.Pipelines, "preferred_pipeline": h.Preferred})
		case "assist_pipeline/pipeline/create":
			h.next++
			p := fields(m)
			p["id"] = "new" + strconv.Itoa(h.next)
			h.Pipelines = append(h.Pipelines, p)
			ok(p)
		case "assist_pipeline/pipeline/update":
			for i, p := range h.Pipelines {
				if p["id"] == m["pipeline_id"] {
					for k, v := range fields(m) {
						h.Pipelines[i][k] = v
					}
				}
			}
			ok(nil)
		case "assist_pipeline/pipeline/set_preferred":
			h.Preferred, _ = m["pipeline_id"].(string)
			ok(nil)
		case "config/entity_registry/list":
			ok(h.Entities)
		case "homeassistant/expose_entity/list", "homeassistant/expose_entity":
			h.expose(m, ok)
		case "backup/agents/info":
			ok(map[string]any{"agents": []map[string]any{{"agent_id": "backup.local", "name": "local"}}})
		case "backup/info":
			var last any
			if h.BackupErr != "" {
				last = map[string]any{"manager_state": "create_backup", "state": "failed", "reason": h.BackupErr}
			}
			ok(map[string]any{"backups": h.Backups, "state": "idle", "last_action_event": last})
		case "backup/generate":
			if h.BackupErr == "" { // a finished backup at once: real ones take a while, and backup/info says when
				h.next++
				h.Backups = append(h.Backups, map[string]any{"backup_id": "b" + strconv.Itoa(h.next), "name": m["name"],
					"date": "2026-11-20T21:00:0" + strconv.Itoa(h.next%10) + "Z"})
			}
			ok(map[string]any{"backup_job_id": "job"})
		case "backup/delete":
			for i, b := range h.Backups {
				if b["backup_id"] == m["backup_id"] {
					h.Backups = append(h.Backups[:i], h.Backups[i+1:]...)
					break
				}
			}
			ok(nil)
		case "config_entries/flow/progress":
			if h.Flows == nil {
				ok([]any{})
			} else {
				ok(h.Flows)
			}
		case "config_entries/ignore_flow":
			id, _ := m["flow_id"].(string)
			h.Ignored = append(h.Ignored, id)
			h.dropFlow(id)
			ok(nil)
		default:
			send(map[string]any{"id": id, "type": "result", "success": false, "error": map[string]string{"code": "unknown_command", "message": "Unknown command."}})
		}
		h.Mu.Unlock()
	}
}

// expose answers the Assist exposure commands: list, and expose or unexpose entities for assistants.
func (h *HA) expose(m map[string]any, ok func(any)) {
	if h.Exposed == nil {
		h.Exposed = map[string]map[string]bool{}
	}
	if m["type"] == "homeassistant/expose_entity/list" {
		ok(map[string]any{"exposed_entities": h.Exposed})
		return
	}
	should, _ := m["should_expose"].(bool)
	ids, _ := m["entity_ids"].([]any)
	as, _ := m["assistants"].([]any)
	for _, id := range ids {
		e, _ := id.(string)
		if h.Exposed[e] == nil {
			h.Exposed[e] = map[string]bool{}
		}
		for _, a := range as {
			name, _ := a.(string)
			h.Exposed[e][name] = should
		}
	}
	ok(nil)
}

// serveFlow answers GET (the card's current step) and POST (submit it) for one discovered flow.
func (h *HA) serveFlow(w http.ResponseWriter, r *http.Request, id string) {
	h.Mu.Lock()
	defer h.Mu.Unlock()
	var flow map[string]any
	for _, f := range h.Flows {
		if f["flow_id"] == id {
			flow = f
		}
	}
	if flow == nil {
		w.WriteHeader(404)
		return
	}
	form := map[string]any{"type": "form", "flow_id": id, "handler": flow["handler"], "step_id": flow["step_id"], "data_schema": []any{}}
	switch r.Method {
	case "GET":
		json.NewEncoder(w).Encode(form)
	case "POST":
		if e := h.Pairing[id]; e != "" {
			form["errors"] = map[string]string{"base": e}
			json.NewEncoder(w).Encode(form)
			return
		}
		ctx, _ := flow["context"].(map[string]any)
		ph, _ := ctx["title_placeholders"].(map[string]any)
		title, _ := ph["name"].(string)
		h.next++
		entryID := "entry" + strconv.Itoa(h.next)
		h.Entries = append(h.Entries, map[string]any{"entry_id": entryID, "domain": flow["handler"], "title": title, "state": "loaded"})
		h.dropFlow(id)
		json.NewEncoder(w).Encode(map[string]any{"type": "create_entry", "flow_id": id, "title": title})
	case "DELETE":
		h.dropFlow(id)
	}
}

func (h *HA) dropFlow(id string) {
	for i, f := range h.Flows {
		if f["flow_id"] == id {
			h.Flows = append(h.Flows[:i], h.Flows[i+1:]...)
			return
		}
	}
}

func fields(m map[string]any) map[string]any {
	p := map[string]any{}
	for k, v := range m {
		if k != "id" && k != "type" && k != "pipeline_id" {
			p[k] = v
		}
	}
	return p
}

// readFrame reads one client frame (always masked) and unmasks it.
func readFrame(r *bufio.Reader) (op byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return
	}
	op = h[0] & 0x0F
	n := uint64(h[1] & 0x7F)
	switch n {
	case 126:
		var b [2]byte
		if _, err = io.ReadFull(r, b[:]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err = io.ReadFull(r, b[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	var key [4]byte
	if h[1]&0x80 != 0 {
		if _, err = io.ReadFull(r, key[:]); err != nil {
			return
		}
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(r, payload); err != nil {
		return
	}
	if h[1]&0x80 != 0 {
		for i := range payload {
			payload[i] ^= key[i%4]
		}
	}
	return
}

// Awexa is a Home Assistant set up like the test bed before HEMB: the Echo speech bridge (one Wyoming entry
// for speech-to-text and voices), a rooted Echo over ESPHome, and an Anthropic agent in the preferred pipeline
// "Awexa"; plus Home Assistant's own default pipeline.
func Awexa() *HA {
	return &HA{
		Entries: []map[string]any{
			{"entry_id": "e-stt", "domain": "wyoming", "title": "parakeet", "state": "loaded"},
			{"entry_id": "e-echo", "domain": "esphome", "title": "Echo Dot", "state": "loaded"},
			{"entry_id": "e-claude", "domain": "anthropic", "title": "Claude", "state": "loaded"},
		},
		Entities: []map[string]any{
			{"entity_id": "stt.parakeet", "config_entry_id": "e-stt", "platform": "wyoming", "disabled_by": nil},
			{"entity_id": "tts.piper", "config_entry_id": "e-stt", "platform": "wyoming", "disabled_by": nil},
			{"entity_id": "conversation.claude", "config_entry_id": "e-claude", "platform": "anthropic", "disabled_by": nil},
			{"entity_id": "assist_satellite.echo_dot", "config_entry_id": "e-echo", "platform": "esphome", "disabled_by": nil},
		},
		Pipelines: []map[string]any{
			{"id": "p-ha", "name": "Home Assistant", "language": "en", "conversation_engine": "conversation.home_assistant",
				"conversation_language": "en", "stt_engine": nil, "tts_engine": nil, "prefer_local_intents": false},
			{"id": "p-awexa", "name": "Awexa", "language": "en", "conversation_engine": "conversation.claude",
				"conversation_language": "en", "stt_engine": "stt.parakeet", "stt_language": "en", "tts_engine": "tts.piper",
				"tts_language": "en_US", "tts_voice": "en_US-lessac-medium", "prefer_local_intents": true},
		},
		Preferred: "p-awexa",
	}
}
