package verbs

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
)

// A Home Assistant restored from a backup made elsewhere still points Music Assistant at the old add-on. The new
// server is another one, so the entry can't follow it: HEMB adds a new entry, signing in to Music Assistant
// itself for HA's sign-in page, and removes the broken one.
func TestHAIntegrationReplacesBrokenEntry(t *testing.T) {
	ma := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		if r.URL.Path == "/auth/login" && b["username"] == "admin" && b["password"] == "pw" {
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "ma-session"})
			return
		}
		w.WriteHeader(404)
	}))
	defer ma.Close()
	var calls []string
	removed := false
	haSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, r.Method+" "+r.URL.Path)
		reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch {
		case r.URL.Path == "/api/config/config_entries/entry":
			if removed {
				reply([]any{})
				return
			}
			reply([]map[string]any{{"entry_id": "old", "domain": "music_assistant", "title": "Music Assistant", "state": "setup_retry",
				"reason": "Failed to connect to music assistant server http://d5369777-music-assistant:8094", "supports_reconfigure": true}})
		case r.Method == "POST" && r.URL.Path == "/api/config/config_entries/flow" && body["entry_id"] == "old":
			reply(map[string]any{"type": "form", "flow_id": "rc", "data_schema": []map[string]any{{"name": "url", "required": true}}})
		case r.URL.Path == "/api/config/config_entries/flow/rc" && r.Method == "POST":
			reply(map[string]any{"type": "abort", "reason": "unique_id_mismatch"})
		case r.Method == "POST" && r.URL.Path == "/api/config/config_entries/flow":
			reply(map[string]any{"type": "form", "flow_id": "new", "data_schema": []map[string]any{{"name": "url", "required": true}}})
		case r.Method == "POST" && r.URL.Path == "/api/config/config_entries/flow/new" && body["url"] != nil:
			reply(map[string]any{"type": "external", "flow_id": "new"})
		case r.Method == "POST" && r.URL.Path == "/api/config/config_entries/flow/new" && body["code"] == "ma-session":
			reply(map[string]any{"type": "external_done", "flow_id": "new"})
		case r.Method == "GET" && r.URL.Path == "/api/config/config_entries/flow/new":
			reply(map[string]any{"type": "create_entry", "title": "Music Assistant"})
		case r.Method == "DELETE" && r.URL.Path == "/api/config/config_entries/entry/old":
			removed = true
			reply(map[string]any{"require_restart": false})
		default:
			reply(map[string]any{"type": "abort", "reason": "unexpected " + r.Method + " " + r.URL.Path})
		}
	}))
	defer haSrv.Close()
	u, _ := url.Parse(ma.URL)
	host, port, _ := net.SplitHostPort(u.Host)
	vars := map[string]string{"provider.host": host, "provider.port": port, "ha_url": haSrv.URL,
		"provider.login.session.path": "/auth/login", "provider.login.session.token": "token",
		"provider.login.session.body":                      `{"username": "{admin_user}", "password": "{secret:consumer.admin_password}"}`,
		"provider.opt.admin_user":                          "admin",
		engine.SecretKey("secret:provider.admin_password"): "pw",
	}
	s := catalog.Step{Verb: "ha-integration", Domain: "music_assistant",
		Data: map[string]string{"url": "http://{provider.host}:{provider.port}", ha.ExternalCode: "sign in"}}
	o := (&Runner{HA: ha.New(haSrv.URL, "tok")}).Run(context.Background(), catalog.Component{}, s, vars)
	if o.Status != Done || !removed || !strings.Contains(o.Detail, "removed the old entry") {
		t.Fatalf("%+v removed=%v calls %v", o, removed, calls)
	}
}

// A broken entry the program's new address belongs to (the same server, moved) is reconfigured in place.
func TestHAIntegrationReconfiguresInPlace(t *testing.T) {
	var calls []string
	haSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, r.Method+" "+r.URL.Path)
		reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch {
		case r.URL.Path == "/api/config/config_entries/entry":
			reply([]map[string]any{{"entry_id": "old", "domain": "jellyfin", "title": "hemb-media", "state": "setup_retry", "supports_reconfigure": true}})
		case r.Method == "POST" && r.URL.Path == "/api/config/config_entries/flow" && body["entry_id"] == "old":
			reply(map[string]any{"type": "form", "flow_id": "rc", "data_schema": []map[string]any{{"name": "url", "required": true}}})
		case r.URL.Path == "/api/config/config_entries/flow/rc":
			reply(map[string]any{"type": "abort", "reason": "reconfigure_successful"})
		default:
			reply(map[string]any{"type": "abort", "reason": "unexpected"})
		}
	}))
	defer haSrv.Close()
	s := catalog.Step{Verb: "ha-integration", Domain: "jellyfin", Data: map[string]string{"url": "http://{provider.host}:8096"}}
	vars := map[string]string{"provider.host": "10.0.0.5", "ha_url": haSrv.URL}
	o := (&Runner{HA: ha.New(haSrv.URL, "tok")}).Run(context.Background(), catalog.Component{}, s, vars)
	if o.Status != Done || !strings.Contains(o.Detail, "new address") {
		t.Fatalf("%+v calls %v", o, calls)
	}
	for _, c := range calls {
		if strings.HasPrefix(c, "DELETE") {
			t.Fatalf("nothing should be removed: %v", calls)
		}
	}
}

// Music Assistant 2.10 answers its first-admin call, once an admin exists, with 400 "Setup already completed".
func TestHTTPAlreadySays(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"success": false, "error": "Setup already completed"}`))
	}))
	defer srv.Close()
	s := catalog.Step{Verb: "http", Method: "POST", URL: srv.URL, Already: 409, AlreadySays: "Setup already completed"}
	if o := (&Runner{}).Run(context.Background(), catalog.Component{}, s, map[string]string{}); o.Status != Done {
		t.Fatalf("%+v", o)
	}
	s.AlreadySays = "something else"
	if o := (&Runner{}).Run(context.Background(), catalog.Component{}, s, map[string]string{}); o.Status != Failed {
		t.Fatalf("other 400: %+v", o)
	}
}

// Radicale starts with no calendars: its install makes one with CalDAV's MKCALENDAR, signed in, with an XML
// body; a second run gets 409 (the calendar is there) and counts as done.
func TestHTTPBasicAuthMakesCalendar(t *testing.T) {
	made := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "family" || p != "s3cret" || r.Method != "MKCALENDAR" || r.Header.Get("Content-Type") != "application/xml" {
			w.WriteHeader(401)
			return
		}
		if made[r.URL.Path] {
			w.WriteHeader(409)
			return
		}
		made[r.URL.Path] = true
		w.WriteHeader(201)
	}))
	defer srv.Close()
	s := catalog.Step{Verb: "http", Method: "MKCALENDAR", URL: srv.URL + "/{calendar_user}/home/", User: "{calendar_user}",
		Password: "{secret:consumer.calendar_password}", ContentType: "application/xml", Body: "<mkcalendar/>", Already: 409}
	vars := map[string]string{"calendar_user": "family", engine.SecretKey("secret:consumer.calendar_password"): "s3cret"}
	for i, want := range []Status{Done, Done} {
		if o := (&Runner{}).Run(context.Background(), catalog.Component{}, s, vars); o.Status != want {
			t.Fatalf("run %d: %+v", i+1, o)
		}
	}
	if !made["/family/home/"] {
		t.Fatal("no calendar made")
	}
}

// Home Assistant's Sonarr and Radarr setups take the same program twice: an apply that finds the entry for this
// address adds nothing, and the check of the link asks about the provider's address, not Home Assistant's own.
func TestHAIntegrationAlreadyThere(t *testing.T) {
	h := hatest.Start(t, &hatest.HA{})
	h.Mu.Lock()
	h.Entries = []map[string]any{{"entry_id": "a", "domain": "radarr", "title": "Radarr", "state": "loaded"},
		{"entry_id": "b", "domain": "radarr", "title": "Radarr", "state": "loaded"}}
	h.Devices = []map[string]any{{"config_entries": []string{"a"}, "configuration_url": "http://10.0.0.9:7878"},
		{"config_entries": []string{"b"}, "configuration_url": "http://10.0.0.5:7878"}}
	h.Mu.Unlock()
	r := &Runner{HA: ha.New(h.URL, hatest.Token)}
	vars := map[string]string{"host": "10.0.0.2", "port": "8123", "provider.host": "10.0.0.5", "provider.port": "7878", "ha_url": h.URL}
	s := catalog.Step{Verb: "ha-integration", Domain: "radarr", Data: map[string]string{"url": "http://{provider.host}:{provider.port}"}}
	if o := r.Run(context.Background(), catalog.Component{}, s, vars); o.Status != Done || !strings.Contains(o.Detail, "already") {
		t.Fatalf("%+v", o) // the fake answers 404 to a new setup flow, so adding one would fail
	}
	check := catalog.Step{Verb: "test", Probe: "ha-entry", Domain: "radarr"}
	if o := r.Verify(context.Background(), catalog.Component{}, check, vars); o.Status != Done {
		t.Fatalf("check: %+v", o)
	}
	vars["provider.host"] = "10.0.0.7"
	if o := r.Verify(context.Background(), catalog.Component{}, check, vars); o.Status == Done {
		t.Fatalf("no entry for 10.0.0.7, but the check passed: %+v", o)
	}
}

// A switch written in a manifest reaches Home Assistant as a JSON boolean: it would take the text "false" as on.
func TestHAIntegrationSendsSwitchesAsBooleans(t *testing.T) {
	var sent map[string]any
	haSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/api/config/config_entries/entry":
			reply([]any{})
		case "/api/config/config_entries/flow":
			reply(map[string]any{"type": "form", "flow_id": "f", "data_schema": []map[string]any{{"name": "other_settings", "type": "expandable",
				"schema": []map[string]any{{"name": "set_client_cert", "required": true}, {"name": "set_ca_cert", "required": true}}}}})
		default:
			_ = json.NewDecoder(r.Body).Decode(&sent)
			reply(map[string]any{"type": "create_entry", "title": "broker"})
		}
	}))
	defer haSrv.Close()
	s := catalog.Step{Verb: "ha-integration", Domain: "mqtt", Data: map[string]string{"set_client_cert": "false", "set_ca_cert": "off"}}
	o := (&Runner{HA: ha.New(haSrv.URL, "tok")}).Run(context.Background(), catalog.Component{}, s, map[string]string{"ha_url": haSrv.URL})
	got, _ := sent["other_settings"].(map[string]any)
	if o.Status != Done || got["set_client_cert"] != false || got["set_ca_cert"] != "off" {
		t.Fatalf("%+v, sent %v", o, sent)
	}
}

// Mealie after losing its data: Home Assistant still calls the old entry loaded and takes the program as a new one.
// The entry whose login is refused goes; one for another server that is only switched off stays.
func TestHAIntegrationReplacesEntryOfLostServer(t *testing.T) {
	state := map[string]string{"old": "loaded", "other": "loaded"}
	haSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		const entry = "/api/config/config_entries/entry"
		switch {
		case r.URL.Path == entry:
			list := []map[string]any{}
			for id, st := range state {
				list = append(list, map[string]any{"entry_id": id, "domain": "mealie", "title": "Mealie", "state": st})
			}
			reply(list)
		case r.URL.Path == entry+"/old/reload":
			state["old"] = "setup_error"
			reply(map[string]any{})
		case r.URL.Path == entry+"/other/reload":
			state["other"] = "setup_retry"
			reply(map[string]any{})
		case r.Method == "DELETE":
			delete(state, strings.TrimPrefix(r.URL.Path, entry+"/"))
			reply(map[string]any{})
		case r.URL.Path == "/api/config/config_entries/flow":
			reply(map[string]any{"type": "form", "flow_id": "f", "data_schema": []map[string]any{{"name": "host", "required": true}}})
		case r.URL.Path == "/api/config/config_entries/flow/f":
			state["new"] = "loaded"
			reply(map[string]any{"type": "create_entry", "title": "Mealie"})
		default:
			w.WriteHeader(404)
		}
	}))
	defer haSrv.Close()
	s := catalog.Step{Verb: "ha-integration", Domain: "mealie", Data: map[string]string{"host": "http://10.0.0.5:9000"}}
	o := (&Runner{HA: ha.New(haSrv.URL, "tok")}).Run(context.Background(), catalog.Component{}, s, map[string]string{"ha_url": haSrv.URL})
	if o.Status != Done || len(state) != 2 || state["new"] != "loaded" || state["other"] != "setup_retry" {
		t.Fatalf("%+v, entries %v", o, state)
	}
}
