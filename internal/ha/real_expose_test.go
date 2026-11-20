package ha

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// TestRealExpose runs the Assist exposure calls against a real Home Assistant when one is named (see
// TestRealHomeAssistant). HEMB_TEST_HA_EXPOSE names an integration whose entities it may expose, like
// "local_todo:todo"; it unexposes them, then exposes them again and leaves them exposed.
func TestRealExpose(t *testing.T) {
	url, tokFile, which := os.Getenv("HEMB_TEST_HA_URL"), os.Getenv("HEMB_TEST_HA_TOKEN_FILE"), os.Getenv("HEMB_TEST_HA_EXPOSE")
	if url == "" || tokFile == "" || which == "" {
		t.Skip("set HEMB_TEST_HA_URL, HEMB_TEST_HA_TOKEN_FILE and HEMB_TEST_HA_EXPOSE=integration:entity_domain")
	}
	tok, err := os.ReadFile(tokFile)
	if err != nil {
		t.Fatal(err)
	}
	platform, kind, _ := strings.Cut(which, ":")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ws, err := New(url, strings.TrimSpace(string(tok))).Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ids, err := ws.IntegrationEntities(ctx, platform, kind)
	if err != nil || len(ids) == 0 {
		t.Fatalf("entities of %s: %v %v", which, ids, err)
	}
	before, err := ws.Exposed(ctx, Assist)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %v; exposed before: %v", which, ids, before)
	// start from not exposed, so the expose call itself is tested (some domains are exposed by default)
	if err := ws.Call(ctx, "homeassistant/expose_entity", map[string]any{"assistants": []string{Assist}, "entity_ids": ids, "should_expose": false}, nil); err != nil {
		t.Fatal(err)
	}
	if changed, err := ws.EnsureExposed(ctx, Assist, ids); err != nil || len(changed) != len(ids) {
		t.Fatalf("ensure after unexposing changed %v (%v)", changed, err)
	}
	after, err := ws.Exposed(ctx, Assist)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if !after[id] {
			t.Errorf("%s not exposed after EnsureExposed", id)
		}
	}
	if changed, err := ws.EnsureExposed(ctx, Assist, ids); err != nil || len(changed) != 0 {
		t.Fatalf("second ensure changed %v (%v)", changed, err)
	}
}
