package ops

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// Apply makes a component's folders before its first step and records them in its ledger entry; a second apply
// keeps the list (the folders are HEMB's even though it didn't make them this time).
func TestApplyRecordsTheFoldersItMade(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	cfg := config.Default().WithPath(filepath.Join(root, "etc", "hemb.json"))
	cfg.DataDir = filepath.Join(root, "hemb")
	cfg.MediaDir = filepath.Join(root, "hemb", "media")
	cfg.DownloadsDir = filepath.Join(root, "hemb", "downloads")
	cfg.Components = []config.Instance{{ID: "navidrome", Install: true}}
	r := verbs.New(nil, filepath.Join(root, "stack"), false)
	r.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) { return nil, nil }
	r.Chown = func(string, int, int) error { return nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // stop at the first wait-for: only the folders and the compose step matter here
	for i := 0; i < 2; i++ {
		res := Apply(ctx, engine.Build(cfg, cat, sysinfo.Info{}), r, nil)
		if i == 0 && (len(res) == 0 || res[0].Label != "folders" || res[0].Outcome.Status != verbs.Done) {
			t.Fatalf("first step: %+v", res)
		}
		if i == 1 && len(res) > 0 && res[0].Label == "folders" {
			t.Errorf("second apply made folders again: %+v", res[0])
		}
	}
	in, ok := ReadInstalled(cfg, "navidrome")
	if !ok || in.Project != "hemb-navidrome" || in.StackDir != filepath.Join(root, "stack", "navidrome") {
		t.Fatalf("ledger: %+v %v", in, ok)
	}
	want := map[string]bool{filepath.Join(cfg.DataDir, "navidrome"): true, filepath.Join(cfg.MediaDir, "music"): true}
	for _, f := range in.FoldersCreated {
		if f == cfg.DataDir || f == cfg.MediaDir || f == root {
			t.Errorf("the ledger lists %s, which is HEMB's own folder, not navidrome's", f)
		}
		delete(want, f)
	}
	if len(want) != 0 {
		t.Errorf("ledger %v is missing %v", in.FoldersCreated, want)
	}
}
