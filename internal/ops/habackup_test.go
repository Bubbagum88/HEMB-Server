package ops

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

func stepNamed(res []StepResult, label string) *StepResult {
	for i := range res {
		if res[i].Label == label {
			return &res[i]
		}
	}
	return nil
}

// Before apply first changes Home Assistant, Home Assistant backs itself up (once a day, newest 3 of HEMB's
// kept); when that fails, nothing in Home Assistant is changed.
func TestApplyBacksUpHomeAssistantFirst(t *testing.T) {
	defer func(p time.Duration) { haBackupPoll = p }(haBackupPoll)
	haBackupPoll = 10 * time.Millisecond
	ctx := context.Background()
	cfg, _, wy := setup(t, true)
	f := hatest.Start(t, hatest.Awexa())
	f.Backups = []map[string]any{ // three older HEMB backups and one of the person's own
		{"backup_id": "old1", "name": HABackupPrefix + "2026-11-01", "date": "2026-11-01T10:00:00Z"},
		{"backup_id": "old2", "name": HABackupPrefix + "2026-11-02", "date": "2026-11-02T10:00:00Z"},
		{"backup_id": "old3", "name": HABackupPrefix + "2026-11-03", "date": "2026-11-03T10:00:00Z"},
		{"backup_id": "mine", "name": "Before the kitchen lights", "date": "2026-10-01T10:00:00Z"},
	}
	haHost, haPort, _ := net.SplitHostPort(strings.TrimPrefix(f.URL, "http://"))
	cfg.HA.URL = f.URL
	cfg.Practices = nil // the default: on
	cfg.Components[0] = config.Instance{ID: "home-assistant", Host: haHost, Vars: map[string]string{"port": haPort}}
	cfg.Voice = &config.Voice{Want: "cloud-ok", Adopted: &config.AdoptedPipeline{Name: "Awexa", Agent: "conversation.claude", Preferred: true}}
	run := func(dry bool) []StepResult {
		return Apply(ctx, plan(t, cfg, wy), verbs.New(ha.New(f.URL, hatest.Token), t.TempDir(), dry), nil)
	}

	if s := stepNamed(run(true), "backup"); s == nil || s.Outcome.Status != verbs.Planned {
		t.Fatalf("dry run: %+v", s)
	}
	if len(f.Backups) != 4 {
		t.Fatal("a dry run made a backup")
	}
	res := run(false)
	if res[0].Label != "backup" || res[0].Outcome.Status != verbs.Done || !strings.Contains(res[0].Outcome.Detail, "newest 3 kept") {
		t.Fatalf("the backup comes before every Home Assistant step: %+v", res)
	}
	ids := map[string]bool{}
	for _, b := range f.Backups {
		ids[b["backup_id"].(string)] = true
	}
	if len(f.Backups) != 4 || ids["old1"] || !ids["mine"] {
		t.Fatalf("kept: %v", f.Backups)
	}
	if s := stepNamed(res, "voice pipeline"); s == nil || s.Outcome.Status != verbs.Done {
		t.Fatalf("voice after the backup: %+v", s)
	}
	if s := stepNamed(run(false), "backup"); s == nil || !strings.Contains(s.Outcome.Detail, "already backed up today") || len(f.Backups) != 4 {
		t.Fatalf("second apply the same day: %+v %v", s, f.Backups)
	}

	// a failed backup holds every Home Assistant change
	f.Mu.Lock()
	f.Backups, f.BackupErr, f.Calls = nil, "disk full", nil
	f.Mu.Unlock()
	res = run(false)
	if s := stepNamed(res, "backup"); s == nil || s.Outcome.Status != verbs.Failed || !strings.Contains(s.Outcome.Detail, "disk full") {
		t.Fatalf("failed backup: %+v", s)
	}
	for _, r := range res {
		if (strings.HasPrefix(r.Label, "link") || r.Label == "voice pipeline") && r.Outcome.Status != verbs.Manual {
			t.Fatalf("%s ran after a failed backup: %+v", r.Label, r.Outcome)
		}
	}
	if f.Changed() {
		t.Fatalf("Home Assistant changed: %v", f.Calls)
	}

	// turned off: no backup step at all
	off := false
	cfg.Practices = &config.Practices{HABackup: &off}
	if s := stepNamed(run(false), "backup"); s != nil {
		t.Fatalf("backup with the practice off: %+v", s)
	}
}
