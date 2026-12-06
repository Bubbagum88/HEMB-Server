package ha

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeMA mimics Home Assistant's Music Assistant flows: reconfigure (a form with url, then the server's id is
// compared) and a new setup that sends the person to Music Assistant's sign-in page (an external step).
func fakeMA(t *testing.T, sameServer bool) (*Client, *[]string) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, r.Method+" "+r.URL.Path)
		reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/config/config_entries/flow" && body["entry_id"] == "old":
			reply(map[string]any{"type": "form", "flow_id": "rc", "step_id": "reconfigure", "data_schema": []map[string]any{{"name": "url", "required": true}}})
		case r.Method == "POST" && r.URL.Path == "/api/config/config_entries/flow/rc":
			if sameServer {
				reply(map[string]any{"type": "abort", "reason": "reconfigure_successful"})
			} else {
				reply(map[string]any{"type": "abort", "reason": "unique_id_mismatch"})
			}
		case r.Method == "POST" && r.URL.Path == "/api/config/config_entries/flow":
			reply(map[string]any{"type": "form", "flow_id": "new", "step_id": "manual", "data_schema": []map[string]any{{"name": "url", "required": true}}})
		case r.Method == "POST" && r.URL.Path == "/api/config/config_entries/flow/new" && body["url"] != nil:
			reply(map[string]any{"type": "external", "flow_id": "new", "step_id": "auth"})
		case r.Method == "POST" && r.URL.Path == "/api/config/config_entries/flow/new" && body["code"] == "session-token":
			reply(map[string]any{"type": "external_done", "flow_id": "new", "step_id": "auth"})
		case r.Method == "GET" && r.URL.Path == "/api/config/config_entries/flow/new":
			reply(map[string]any{"type": "create_entry", "title": "Music Assistant"})
		default:
			w.WriteHeader(200)
			reply(map[string]any{"type": "abort", "reason": "unexpected"})
		}
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "tok"), &calls
}

func TestReconfigureSameServer(t *testing.T) {
	c, _ := fakeMA(t, true)
	msg, err := c.Reconfigure(context.Background(), "old", "music_assistant", map[string]any{"url": "http://10.0.0.9:8095"})
	if err != nil || msg == "" {
		t.Fatalf("%q %v", msg, err)
	}
}

func TestReconfigureOtherServer(t *testing.T) {
	c, _ := fakeMA(t, false)
	_, err := c.Reconfigure(context.Background(), "old", "music_assistant", map[string]any{"url": "http://10.0.0.9:8095"})
	var other ErrOtherServer
	if !errors.As(err, &other) {
		t.Fatalf("want ErrOtherServer, got %v", err)
	}
}

func TestExternalSignIn(t *testing.T) {
	c, calls := fakeMA(t, false)
	msg, err := c.AddIntegration(context.Background(), "music_assistant",
		map[string]any{"url": "http://10.0.0.9:8095", ExternalCode: "session-token"})
	if err != nil || msg != `added "Music Assistant" to Home Assistant` {
		t.Fatalf("%q %v (calls %v)", msg, err, *calls)
	}
	// without a token the sign-in page is the person's, and HEMB's flow is cleaned up
	c, calls = fakeMA(t, false)
	_, err = c.AddIntegration(context.Background(), "music_assistant", map[string]any{"url": "http://10.0.0.9:8095"})
	var np ErrNeedsPerson
	if !errors.As(err, &np) || (*calls)[len(*calls)-1] != "DELETE /api/config/config_entries/flow/new" {
		t.Fatalf("%v, calls %v", err, *calls)
	}
}

func TestBroken(t *testing.T) {
	for state, want := range map[string]bool{"loaded": false, "setup_retry": true, "setup_error": true, "not_loaded": false} {
		if (Entry{State: state}).Broken() != want {
			t.Errorf("%s: want %v", state, want)
		}
	}
}
