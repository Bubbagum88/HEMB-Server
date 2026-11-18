package ops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

func removeHome(t *testing.T, ids ...string) (config.Config, *catalog.Catalog, string) {
	t.Helper()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	cfg := config.Default().WithPath(filepath.Join(root, "etc", "hemb.json"))
	cfg.DataDir = filepath.Join(root, "hemb")
	cfg.MediaDir = filepath.Join(root, "hemb", "media")
	cfg.DownloadsDir = filepath.Join(root, "hemb", "downloads")
	cfg.StackDir = filepath.Join(root, "stack")
	for _, id := range ids {
		cfg.Components = append(cfg.Components, config.Instance{ID: id, Install: true})
	}
	if err := cfg.Save(cfg.Path()); err != nil {
		t.Fatal(err)
	}
	return cfg, cat, root
}

func TestRemoveKeepsTheData(t *testing.T) {
	cfg, cat, _ := removeHome(t, "navidrome", "sonarr")
	var docker [][]string
	r := verbs.New(nil, cfg.StackDir, false)
	r.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		docker = append(docker, append([]string{name}, args...))
		return nil, nil
	}
	r.Chown = func(string, int, int) error { return nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // install only as far as the folders and compose files
	Apply(ctx, engine.Build(cfg, cat, sysinfo.Info{}), r, nil)
	data := filepath.Join(cfg.DataDir, "navidrome")
	if _, err := os.Stat(data); err != nil {
		t.Fatalf("apply didn't make %s: %v", data, err)
	}

	docker = nil
	before := engine.Build(cfg, cat, sysinfo.Info{})
	after := engine.Build(Without(cfg, "navidrome"), cat, sysinfo.Info{})
	res, err := Remove(context.Background(), before, after, r, cat, "navidrome", nil)
	if err != nil {
		t.Fatalf("%v %+v", err, res)
	}
	if len(docker) != 1 || strings.Join(docker[0], " ") != "docker compose -p hemb-navidrome down" {
		t.Fatalf("docker calls: %v (want only compose down, never -v or --rmi)", docker)
	}
	saved, err := config.Load(cfg.Path())
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Components) != 1 || saved.Components[0].ID != "sonarr" {
		t.Errorf("config after remove: %+v", saved.Components)
	}
	for _, keep := range []string{data, filepath.Join(cfg.StackDir, "navidrome", "compose.yaml")} {
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("remove deleted %s", keep)
		}
	}
	if in, ok := ReadInstalled(cfg, "navidrome"); !ok || in.Removed == nil || len(in.FoldersCreated) == 0 {
		t.Errorf("ledger after remove: %+v %v", in, ok)
	}
	last := res[len(res)-1].Outcome
	if last.Status != verbs.Done || !strings.Contains(last.Detail, "hemb add navidrome") {
		t.Errorf("last step: %+v", last)
	}

	// hemb check: the kept compose folder is listed as left over, and says how to bring it back.
	left := LeftoverStacks(saved, nil)
	if len(left) != 1 || left[0].ID != "navidrome" || left[0].Removed == nil || !strings.Contains(left[0].Fix, "hemb add navidrome") {
		t.Errorf("leftovers: %+v", left)
	}
	// Adding it again clears the removal.
	_ = recordInstalled(cfg, "navidrome", cfg.StackDir, nil)
	if in, _ := ReadInstalled(cfg, "navidrome"); in.Removed != nil {
		t.Error("a reinstall kept the removed mark")
	}
}

func TestRemoveStopsNothingWhenDockerFails(t *testing.T) {
	cfg, cat, _ := removeHome(t, "navidrome")
	r := verbs.New(nil, cfg.StackDir, false)
	r.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte("Cannot connect to the Docker daemon"), os.ErrPermission
	}
	before := engine.Build(cfg, cat, sysinfo.Info{})
	after := engine.Build(Without(cfg, "navidrome"), cat, sysinfo.Info{})
	if _, err := Remove(context.Background(), before, after, r, cat, "navidrome", nil); err == nil {
		t.Fatal("no error")
	}
	if saved, _ := config.Load(cfg.Path()); len(saved.Components) != 1 {
		t.Error("the app was taken out of the config though its containers are still there")
	}
}

func TestRemoveDryRunChangesNothing(t *testing.T) {
	cfg, cat, _ := removeHome(t, "navidrome")
	r := verbs.New(nil, cfg.StackDir, true)
	r.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		t.Errorf("dry run ran %s %v", name, args)
		return nil, nil
	}
	before := engine.Build(cfg, cat, sysinfo.Info{})
	after := engine.Build(Without(cfg, "navidrome"), cat, sysinfo.Info{})
	res, err := Remove(context.Background(), before, after, r, cat, "navidrome", nil)
	if err != nil || len(res) == 0 {
		t.Fatalf("%v %+v", err, res)
	}
	if saved, _ := config.Load(cfg.Path()); len(saved.Components) != 1 {
		t.Error("a dry run changed the config")
	}
}

func TestRemoveUnknownApp(t *testing.T) {
	cfg, cat, _ := removeHome(t, "navidrome")
	p := engine.Build(cfg, cat, sysinfo.Info{})
	if _, err := Remove(context.Background(), p, p, verbs.New(nil, cfg.StackDir, true), cat, "plex", nil); err == nil {
		t.Error("removing an app that isn't here should say so")
	}
}

func TestBreaksNamesWhatTakesOver(t *testing.T) {
	cfg, cat, _ := removeHome(t, "sonarr", "qbittorrent", "transmission")
	before := engine.Build(cfg, cat, sysinfo.Info{})
	after := engine.Build(Without(cfg, "qbittorrent"), cat, sysinfo.Info{})
	var got []string
	for _, b := range Breaks(before, after, "qbittorrent") {
		got = append(got, b.String())
	}
	if !containsLine(got, "Sonarr's download-client will use Transmission instead") {
		t.Errorf("breaks: %v", got)
	}
	after = engine.Build(Without(Without(cfg, "transmission"), "qbittorrent"), cat, sysinfo.Info{})
	got = nil
	for _, b := range Breaks(before, after, "qbittorrent") {
		got = append(got, b.String())
	}
	if !containsLine(got, "Sonarr loses its download-client") {
		t.Errorf("breaks: %v", got)
	}
}

func containsLine(list []string, s string) bool {
	for _, x := range list {
		if strings.HasPrefix(x, s) {
			return true
		}
	}
	return false
}

func TestLeftoverStacksFindsRunningProjects(t *testing.T) {
	cfg, _, _ := removeHome(t, "navidrome")
	projects := []stacks.Project{
		{Name: "hemb-navidrome", HEMB: true, Services: []stacks.Service{{Name: "navidrome"}}},
		{Name: "hemb-plex", HEMB: true, Services: []stacks.Service{{Name: "plex"}}},
		{Name: "media", HEMB: false, Services: []stacks.Service{{Name: "jellyfin"}}},
	}
	left := LeftoverStacks(cfg, projects)
	if len(left) != 1 || left[0].ID != "plex" || !left[0].Running || !strings.Contains(left[0].Fix, "hemb remove plex") {
		t.Errorf("%+v", left)
	}
}
