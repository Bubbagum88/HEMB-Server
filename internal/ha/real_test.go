package ha

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// TestRealHomeAssistant runs the websocket client against a real Home Assistant when one is named:
// HEMB_TEST_HA_URL=http://127.0.0.1:8123 HEMB_TEST_HA_TOKEN_FILE=path go test ./internal/ha -run Real
// It makes, changes and removes a pipeline named "HEMB test", makes a backup named "HEMB test <time>" and
// removes it again, and leaves everything else alone.
func TestRealHomeAssistant(t *testing.T) {
	url, tokFile := os.Getenv("HEMB_TEST_HA_URL"), os.Getenv("HEMB_TEST_HA_TOKEN_FILE")
	if url == "" || tokFile == "" {
		t.Skip("set HEMB_TEST_HA_URL and HEMB_TEST_HA_TOKEN_FILE to test against a real Home Assistant")
	}
	tok, err := os.ReadFile(tokFile)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ws, err := New(url, strings.TrimSpace(string(tok))).Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	list, pref, err := ws.Pipelines(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d pipelines, preferred %s", len(list), pref)
	// reading a pipeline and ensuring it as read changes nothing: every field HEMB sets round-trips
	for _, p := range list {
		if _, did, err := ws.EnsurePipeline(ctx, p, false); err != nil || did != "" {
			t.Fatalf("pipeline %q as read: %q %v", p.Name, did, err)
		}
	}
	want := Pipeline{Name: "HEMB test", Language: "en", ConversationEngine: "conversation.home_assistant"}
	id, did, err := ws.EnsurePipeline(ctx, want, false)
	if err != nil || did != "created" {
		t.Fatalf("create: %s %q %v", id, did, err)
	}
	if _, did, err = ws.EnsurePipeline(ctx, want, false); err != nil || did != "" {
		t.Fatalf("unchanged: %q %v", did, err)
	}
	want.PreferLocalIntents = true
	if _, did, err = ws.EnsurePipeline(ctx, want, false); err != nil || did != "updated" {
		t.Fatalf("update: %q %v", did, err)
	}
	if found, err := ws.DeletePipeline(ctx, "HEMB test"); !found || err != nil {
		t.Fatalf("delete: %v %v", found, err)
	}
	if _, err := ws.EntryEntities(ctx, "none", "stt"); err != nil {
		t.Fatal(err)
	}

	// a backup on Home Assistant's own disk, made once: the second call finds it by name
	name := "HEMB test " + time.Now().Format("150405")
	b, made, err := ws.EnsureBackup(ctx, name, time.Second)
	if err != nil || !made || b.ID == "" {
		t.Fatalf("backup: %+v %v %v", b, made, err)
	}
	if again, made, err := ws.EnsureBackup(ctx, name, time.Second); err != nil || made || again.ID != b.ID {
		t.Fatalf("backup again: %+v %v %v", again, made, err)
	}
	t.Logf("backup %s (%s)", b.ID, b.Name)
	if n, err := ws.PruneBackups(ctx, "HEMB test ", 0); err != nil || n < 1 {
		t.Fatalf("removing the test backups: %d %v", n, err)
	}
}
