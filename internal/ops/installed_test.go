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

// An option marked change: fixed can't take a new value once HEMB has installed the app; before that, after a
// remove, and for other options it can.
func TestFixedChange(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default().WithPath(filepath.Join(root, "etc", "hemb.json"))
	c := catalog.Component{ID: "app", Name: "App", Options: []catalog.Option{
		{Name: "dir", Label: "Its folder", Type: "path", Change: "fixed"},
		{Name: "gpu", Label: "Graphics", Type: "text"},
	}}
	if err := FixedChange(cfg, c, "dir", "/a", "/b"); err != nil {
		t.Errorf("not installed yet: %v", err)
	}
	if err := recordInstalled(cfg, "app", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := FixedChange(cfg, c, "dir", "/a", "/b"); err == nil {
		t.Error("installed: a fixed option changed")
	}
	if err := FixedChange(cfg, c, "dir", "/a", "/a"); err != nil {
		t.Errorf("same value: %v", err)
	}
	if err := FixedChange(cfg, c, "gpu", "none", "intel-amd"); err != nil {
		t.Errorf("an ordinary option: %v", err)
	}
	if err := markRemoved(cfg, "app"); err != nil {
		t.Fatal(err)
	}
	if err := FixedChange(cfg, c, "dir", "/a", "/b"); err != nil {
		t.Errorf("removed: %v", err)
	}
}
