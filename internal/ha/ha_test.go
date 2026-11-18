package ha

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeHA mimics Home Assistant's config-flow API for one integration.
func fakeHA(t *testing.T, behaviour string) (*Client, *[]string) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.URL.Path == "/api/":
			json.NewEncoder(w).Encode(map[string]string{"message": "API running."})
		case r.Method == "POST" && r.URL.Path == "/api/config/config_entries/flow":
			if behaviour == "already" {
				json.NewEncoder(w).Encode(map[string]any{"type": "abort", "reason": "already_configured"})
				return
			}
			schema := []map[string]any{{"name": "host", "required": true}, {"name": "port", "required": true}}
			if behaviour == "login" {
				schema = append(schema, map[string]any{"name": "password", "required": true})
			}
			json.NewEncoder(w).Encode(map[string]any{"type": "form", "flow_id": "f1", "step_id": "user", "data_schema": schema})
		case r.Method == "POST" && r.URL.Path == "/api/config/config_entries/flow/f1":
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			if body["host"] == "10.0.0.9" && body["port"] == float64(10300) {
				json.NewEncoder(w).Encode(map[string]any{"type": "create_entry", "title": "parakeet"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"type": "form", "flow_id": "f1", "errors": map[string]string{"base": "cannot_connect"}})
		case r.Method == "DELETE":
			w.WriteHeader(200)
		case r.URL.Path == "/api/config/config_entries/entry":
			json.NewEncoder(w).Encode([]Entry{{Domain: "wyoming", Title: "parakeet", State: "loaded"}, {Domain: "mqtt", Title: "Mosquitto", State: "loaded"}})
		}
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "tok"), &calls
}

func TestAddIntegration(t *testing.T) {
	c, _ := fakeHA(t, "ok")
	msg, err := c.AddIntegration(context.Background(), "wyoming", map[string]any{"host": "10.0.0.9", "port": 10300})
	if err != nil || !strings.Contains(msg, "parakeet") {
		t.Fatalf("%q %v", msg, err)
	}
}

func TestAlreadyConfiguredIsSuccess(t *testing.T) {
	c, _ := fakeHA(t, "already")
	if _, err := c.AddIntegration(context.Background(), "wyoming", nil); err != nil {
		t.Fatal(err)
	}
}

func TestMissingFieldNeedsPerson(t *testing.T) {
	c, calls := fakeHA(t, "login")
	_, err := c.AddIntegration(context.Background(), "wyoming", map[string]any{"host": "10.0.0.9", "port": 10300})
	var np ErrNeedsPerson
	if !errors.As(err, &np) || !strings.Contains(err.Error(), "password") {
		t.Fatalf("%v", err)
	}
	if last := (*calls)[len(*calls)-1]; last != "DELETE /api/config/config_entries/flow/f1" {
		t.Fatalf("abandoned flow not cleaned up; last call %s", last)
	}
}

func TestCannotConnectNeedsPerson(t *testing.T) {
	c, _ := fakeHA(t, "ok")
	_, err := c.AddIntegration(context.Background(), "wyoming", map[string]any{"host": "10.0.0.1", "port": 10300})
	var np ErrNeedsPerson
	if !errors.As(err, &np) || !strings.Contains(err.Error(), "cannot_connect") {
		t.Fatalf("%v", err)
	}
}

func TestPingAndEntries(t *testing.T) {
	c, _ := fakeHA(t, "ok")
	if err := c.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	es, err := c.Entries(context.Background(), "wyoming")
	if err != nil || len(es) != 1 || es[0].Title != "parakeet" {
		t.Fatalf("%v %v", es, err)
	}
	bad := New(c.URL, "wrong")
	if err := bad.Ping(context.Background()); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("bad token: %v", err)
	}
}

// A section (Sonarr's collapsed "more options") is sent as a nested object filled from the same data, or empty.
func TestFillFormSections(t *testing.T) {
	schema := []formField{{Name: "url", Required: true}, {Name: "api_key", Required: true},
		{Name: "more_options", Required: true, Type: "expandable", Schema: []formField{{Name: "verify_ssl"}}}}
	got, missing := fillForm(schema, map[string]any{"url": "http://s:8989", "api_key": "k"})
	if missing != "" || got["url"] != "http://s:8989" || len(got["more_options"].(map[string]any)) != 0 {
		t.Fatalf("%v %q", got, missing)
	}
	got, _ = fillForm(schema, map[string]any{"url": "u", "api_key": "k", "verify_ssl": false})
	if got["more_options"].(map[string]any)["verify_ssl"] != false {
		t.Fatalf("section field: %v", got)
	}
	if _, missing = fillForm(schema, map[string]any{"url": "u"}); missing != "api_key" {
		t.Fatalf("missing %q", missing)
	}
}

// A menu step (MQTT on Home Assistant OS: set up the add-on, or a broker) is answered with the data's _menu
// choice; without one it's left to a person. A required field with a default needs no value from HEMB.
func TestMenuAndDefaults(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/config/config_entries/flow":
			json.NewEncoder(w).Encode(map[string]any{"type": "menu", "flow_id": "f1", "step_id": "user", "menu_options": []string{"addon", "broker"}})
		case r.Method == "POST" && body["next_step_id"] == "broker":
			json.NewEncoder(w).Encode(map[string]any{"type": "form", "flow_id": "f1", "step_id": "broker", "data_schema": []map[string]any{
				{"name": "broker", "required": true}, {"name": "port", "required": true, "default": 1883},
				{"name": "protocol", "required": true, "default": "3.1.1"}, {"name": "password"}}})
		case r.Method == "POST":
			got = body
			json.NewEncoder(w).Encode(map[string]any{"type": "create_entry", "title": "10.0.0.5"})
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	if _, err := c.AddIntegration(context.Background(), "mqtt", map[string]any{"broker": "10.0.0.5", "port": 1883}); err == nil {
		t.Fatal("a menu with no choice must need a person")
	}
	msg, err := c.AddIntegration(context.Background(), "mqtt", map[string]any{MenuChoice: "broker", "broker": "10.0.0.5", "password": "p"})
	if err != nil || !strings.Contains(msg, "10.0.0.5") || got["broker"] != "10.0.0.5" || got["password"] != "p" || got[MenuChoice] != nil {
		t.Fatalf("%q %v, sent %v", msg, err, got)
	}
}
