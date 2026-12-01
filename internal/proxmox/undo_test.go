package proxmox

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

func TestUndo(t *testing.T) {
	w := &writeFake{get: map[string]string{
		"/nodes/pve2/lxc/105/config":         `{"cores":2,"memory":1024,"tags":"hemb"}`,
		"/nodes/pve2/lxc/105/status/current": `{"status":"running"}`,
	}}
	c := w.start(t)
	state := t.TempDir()
	cfg := config.Default().WithPath(filepath.Join(state, "hemb.json"))
	f := Facts{Guests: []Guest{
		{ID: 105, Name: "hemb-media", Node: "pve2", Kind: "lxc", Tags: []string{"hemb"}},
		{ID: 300, Name: "mine", Node: "pve1", Kind: "lxc"},
	}}
	mk := Maker{Client: c}
	ctx := context.Background()
	if err := mk.Undo(ctx, cfg, f, "mine", state, true); err == nil || !strings.Contains(err.Error(), "wasn't made by HEMB") {
		t.Errorf("someone else's container: %v", err)
	}
	if err := mk.Undo(ctx, cfg, f, "hemb-media", state, false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Errorf("no record: %v", err)
	}
	cfg.Machines = map[string]config.Machine{"192.0.2.60": {ProxmoxGuest: "hemb-media", Agent: &config.AgentLink{Port: 8781, Fingerprint: "x"}}}
	if err := mk.Undo(ctx, cfg, f, "hemb-media", state, true); err == nil || !strings.Contains(err.Error(), "paired") {
		t.Errorf("paired: %v", err)
	}
	cfg.Machines = nil
	if len(w.posts) != 0 {
		t.Fatalf("refusals changed something: %v", w.posts)
	}
	rec := GuestRecord{Name: "hemb-media", Node: "pve2", ID: 105, Phase: PhaseCreated, KeyFile: keyPath(state, "hemb-media"), Started: time.Now()}
	if err := writeRecord(state, rec); err != nil {
		t.Fatal(err)
	}
	if err := mk.Undo(ctx, cfg, f, "hemb-media", state, false); err != nil {
		t.Fatal(err)
	}
	if len(w.posts) != 2 || !strings.HasPrefix(w.posts[0], "POST /nodes/pve2/lxc/105/status/stop") || !strings.HasPrefix(w.posts[1], "DELETE /nodes/pve2/lxc/105?purge=1") {
		t.Errorf("stop then delete: %v", w.posts)
	}
	if _, ok := ReadRecord(state, "hemb-media"); ok {
		t.Error("the record stays after undo")
	}
}

func TestWaitsForNode(t *testing.T) {
	f := Facts{Nodes: []Node{{Name: "pve1", Online: true}, {Name: "pve2", Online: false}}}
	g := GuestPlan{Name: "hemb-media", Node: "pve1", Exists: &Guest{ID: 102, Name: "hemb-media", Node: "pve2"}}
	if why, ok := WaitsForNode(f, g); !ok || !strings.Contains(why, "pve2, which is offline") {
		t.Errorf("%v %q", ok, why)
	}
	g.Exists.Node = "pve1"
	if _, ok := WaitsForNode(f, g); ok {
		t.Error("its node is online")
	}
	if _, ok := WaitsForNode(f, GuestPlan{Name: "new"}); ok {
		t.Error("a guest not made yet doesn't wait")
	}
}

// TestResumeRefusesWithoutRecord: a container that exists unpaired with no record (made by hand, or before HEMB
// kept records) is never touched; the message says how to pair it or undo it.
func TestResumeRefusesWithoutRecord(t *testing.T) {
	state := t.TempDir()
	cfg := config.Default().WithPath(filepath.Join(state, "hemb.json"))
	g := GuestPlan{Name: "hemb-media", Node: "pve2", Exists: &Guest{ID: 102, Name: "hemb-media", Node: "pve2"}}
	err := Maker{}.Make(context.Background(), &cfg, g, state)
	if err == nil || !strings.Contains(err.Error(), "no record of making it") || !strings.Contains(err.Error(), "hemb proxmox undo hemb-media --force") {
		t.Errorf("%v", err)
	}
	if err := writeRecord(state, GuestRecord{Name: "hemb-media", Node: "pve2", ID: 102, KeyFile: keyPath(state, "hemb-media"), Public: "ssh-ed25519 AAAA x"}); err != nil {
		t.Fatal(err)
	}
	err = Maker{}.Make(context.Background(), &cfg, g, state)
	if err == nil || !strings.Contains(err.Error(), "setup key is gone") {
		t.Errorf("key lost: %v", err)
	}
}
