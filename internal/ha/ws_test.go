package ha

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeWS is a Home Assistant websocket API with Assist pipelines and an entity registry, speaking real
// WebSocket frames (the server side of ws.go's frame helpers).
type fakeWS struct {
	mu        sync.Mutex
	pipelines []map[string]any
	preferred string
	calls     []string
	nextID    int
}

func (f *fakeWS) handle(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/websocket" || r.Header.Get("Upgrade") != "websocket" {
			w.WriteHeader(404)
			return
		}
		conn, brw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
			acceptKey(r.Header.Get("Sec-WebSocket-Key")) + "\r\n\r\n")
		brw.Flush()
		send := func(v any) { b, _ := json.Marshal(v); writeFrame(conn, opText, b, false) }
		read := func() map[string]any {
			for {
				_, op, p, err := readFrame(brw.Reader)
				if err != nil || op == opClose {
					return nil
				}
				if op == opPong {
					continue
				}
				var m map[string]any
				json.Unmarshal(p, &m)
				return m
			}
		}
		send(map[string]any{"type": "auth_required", "ha_version": "2026.11.0"})
		if m := read(); m["access_token"] != "tok" {
			send(map[string]any{"type": "auth_invalid", "message": "Invalid access token"})
			return
		}
		send(map[string]any{"type": "auth_ok"})
		writeFrame(conn, opPing, []byte("hi"), false) // the client must answer pings and carry on
		for {
			m := read()
			if m == nil {
				return
			}
			id, typ := m["id"], m["type"].(string)
			f.mu.Lock()
			f.calls = append(f.calls, typ)
			ok := func(res any) { send(map[string]any{"id": id, "type": "result", "success": true, "result": res}) }
			fail := func(code, msg string) {
				send(map[string]any{"id": id, "type": "result", "success": false, "error": map[string]string{"code": code, "message": msg}})
			}
			send(map[string]any{"id": 999, "type": "event", "event": map[string]any{}}) // noise to skip
			switch typ {
			case "assist_pipeline/pipeline/list":
				ok(map[string]any{"pipelines": f.pipelines, "preferred_pipeline": f.preferred})
			case "assist_pipeline/pipeline/create":
				f.nextID++
				p := map[string]any{}
				for k, v := range m {
					if k != "id" && k != "type" {
						p[k] = v
					}
				}
				p["id"] = "p" + string(rune('0'+f.nextID))
				f.pipelines = append(f.pipelines, p)
				ok(p)
			case "assist_pipeline/pipeline/update":
				for i, p := range f.pipelines {
					if p["id"] == m["pipeline_id"] {
						for k, v := range m {
							if k != "id" && k != "type" && k != "pipeline_id" {
								f.pipelines[i][k] = v
							}
						}
					}
				}
				ok(nil)
			case "assist_pipeline/pipeline/set_preferred":
				f.preferred = m["pipeline_id"].(string)
				ok(nil)
			case "assist_pipeline/pipeline/delete":
				if m["pipeline_id"] == f.preferred {
					fail("not_allowed", "Item p1 preferred.")
				} else {
					ok(nil)
				}
			case "config/entity_registry/list":
				big := strings.Repeat("x", 70000) // over 64 KB: the 8-byte length form
				ok([]map[string]any{
					{"entity_id": "stt.faster_whisper", "config_entry_id": "e1", "platform": "wyoming", "disabled_by": nil},
					{"entity_id": "tts.piper", "config_entry_id": "e2", "platform": "wyoming", "disabled_by": nil},
					{"entity_id": "stt.old", "config_entry_id": "e1", "platform": "wyoming", "disabled_by": "user"},
					{"entity_id": "sensor.filler", "config_entry_id": "e9", "platform": "x", "name": big},
				})
			default:
				fail("unknown_command", "Unknown command.")
			}
			f.mu.Unlock()
		}
	}
}

func dialFake(t *testing.T, f *fakeWS, token string) (*WS, error) {
	srv := httptest.NewServer(f.handle(t))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return New(srv.URL, token).Dial(ctx)
}

func TestWSAuth(t *testing.T) {
	if _, err := dialFake(t, &fakeWS{}, "wrong"); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("bad token: %v", err)
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if _, err := New(srv.URL, "tok").Dial(context.Background()); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("not Home Assistant: %v", err)
	}
}

func TestEnsurePipeline(t *testing.T) {
	f := &fakeWS{}
	ws, err := dialFake(t, f, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ctx := context.Background()
	want := Pipeline{Name: "HEMB local", Language: "en", ConversationEngine: "conversation.home_assistant",
		STTEngine: "stt.faster_whisper", STTLanguage: "en", TTSEngine: "tts.piper", TTSLanguage: "en_US", TTSVoice: "en_US-hfc_female-medium",
		PreferLocalIntents: true}

	id, did, err := ws.EnsurePipeline(ctx, want, true)
	if err != nil || id != "p1" || did != "created and made preferred" {
		t.Fatalf("first: %s %q %v", id, did, err)
	}
	if p := f.pipelines[0]; p["wake_word_entity"] != nil || p["conversation_language"] != "en" || f.preferred != "p1" {
		t.Fatalf("created as %v, preferred %s", p, f.preferred)
	}
	// again: nothing to do
	if _, did, err = ws.EnsurePipeline(ctx, want, true); err != nil || did != "" {
		t.Fatalf("second: %q %v", did, err)
	}
	// a setting changed: updated in place, same id
	want.STTEngine = "stt.parakeet"
	if id, did, err = ws.EnsurePipeline(ctx, want, false); err != nil || id != "p1" || did != "updated" || f.pipelines[0]["stt_engine"] != "stt.parakeet" {
		t.Fatalf("update: %s %q %v %v", id, did, err, f.pipelines[0])
	}
	// Home Assistant's own error comes back as it is
	if _, err := ws.DeletePipeline(ctx, "HEMB local"); !errors.As(err, &ErrCommand{}) || !strings.Contains(err.Error(), "not_allowed") {
		t.Fatalf("delete preferred: %v", err)
	}
	if found, err := ws.DeletePipeline(ctx, "nope"); found || err != nil {
		t.Fatalf("delete missing: %v %v", found, err)
	}
	// two with HEMB's name: refuse to guess
	f.pipelines = append(f.pipelines, map[string]any{"id": "p9", "name": "HEMB local"})
	if _, _, err := ws.EnsurePipeline(ctx, want, false); err == nil || !strings.Contains(err.Error(), "two Assist pipelines") {
		t.Fatalf("duplicate names: %v", err)
	}
	if err := ws.Call(ctx, "no/such", nil, nil); err == nil || !strings.Contains(err.Error(), "unknown_command") {
		t.Fatalf("unknown command: %v", err)
	}
}

func TestEntryEntities(t *testing.T) {
	ws, err := dialFake(t, &fakeWS{}, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	got, err := ws.EntryEntities(context.Background(), "e1", "stt")
	if err != nil || len(got) != 1 || got[0] != "stt.faster_whisper" {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestFrames(t *testing.T) {
	for _, n := range []int{0, 125, 126, 65535, 65536} {
		var b strings.Builder
		payload := []byte(strings.Repeat("a", n))
		if err := writeFrame(&b, opText, payload, true); err != nil {
			t.Fatal(err)
		}
		fin, op, got, err := readFrame(bufio.NewReader(strings.NewReader(b.String())))
		if err != nil || !fin || op != opText || string(got) != string(payload) {
			t.Fatalf("%d bytes: fin %v op %d len %d err %v", n, fin, op, len(got), err)
		}
	}
}
