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
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

func TestDockerCheck(t *testing.T) {
	for _, c := range []struct {
		d    sysinfo.Docker
		ok   bool
		want string
	}{
		{sysinfo.Docker{}, false, "isn't installed"},
		{sysinfo.Docker{Installed: true, Reachable: true, Version: "27.3"}, false, "Compose v2 plugin is missing"},
		{sysinfo.Docker{Installed: true, Compose: "2.29.7", Problem: "permission denied"}, false, "permission denied"},
		{sysinfo.Docker{Installed: true, Reachable: true, Version: "27.3", Compose: "2.29.7", Rootless: true}, true, "rootless"},
	} {
		got := dockerCheck(c.d)
		if got.OK != c.ok || !strings.Contains(got.Detail, c.want) {
			t.Errorf("%+v: got %+v", c.d, got)
		}
		if !got.OK && got.Fix == "" {
			t.Errorf("%+v: a failed check needs a fix", c.d)
		}
	}
}

func TestHostChecks(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	readDocker = func(context.Context) sysinfo.Docker {
		return sysinfo.Docker{Installed: true, Reachable: true, Version: "27.3", Compose: "2.29.7"}
	}
	defer func() { readDocker = sysinfo.ReadDocker }()
	defer stubSafety(t, "", nil)()
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.Components = []config.Instance{{ID: "jellyfin", Install: true, Vars: map[string]string{"gpu": "intel-amd"}}}

	if got := hostChecks(context.Background(), engine.Build(cfg, cat, sysinfo.Info{})); got != nil {
		t.Fatalf("an unread machine is not checked: %+v", got)
	}
	got := hostChecks(context.Background(), engine.Build(cfg, cat, sysinfo.Info{Probed: true, Graphics: sysinfo.Graphics{RenderGID: -1}}))
	names := map[string]HostCheck{}
	for _, h := range got {
		names[h.Name] = h
	}
	if !names["Docker with Compose v2"].OK {
		t.Errorf("docker: %+v", got)
	}
	if g, ok := names["Jellyfin graphics (intel-amd)"]; !ok || g.OK || !strings.Contains(g.Fix, "gpu=none") {
		t.Errorf("graphics without /dev/dri should fail with a fix: %+v", got)
	}
}

func TestHardlinkCheck(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	cfg := config.Default()
	cfg.MediaDir, cfg.DownloadsDir = filepath.Join(root, "media"), filepath.Join(root, "downloads")
	cfg.Components = []config.Instance{{ID: "jellyfin", Install: true}}
	p := engine.Build(cfg, cat, sysinfo.Info{})
	if _, ok := hardlinkCheck(p, p.Nodes); ok {
		t.Fatal("no download client or *arr app: nothing to check")
	}

	cfg.Components = append(cfg.Components, config.Instance{ID: "sonarr", Install: true})
	p = engine.Build(cfg, cat, sysinfo.Info{})
	if c, ok := hardlinkCheck(p, p.Nodes); !ok || c.OK || !strings.Contains(c.Detail, "doesn't exist yet") {
		t.Fatalf("missing folders: %+v", c)
	}
	for _, d := range []string{cfg.MediaDir, cfg.DownloadsDir} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c, ok := hardlinkCheck(p, p.Nodes)
	if !ok || !c.OK {
		t.Fatalf("two folders in one temp dir should hardlink: %+v", c)
	}
	for _, d := range []string{cfg.MediaDir, cfg.DownloadsDir} {
		if left, _ := os.ReadDir(d); len(left) != 0 {
			t.Fatalf("the check left files behind in %s: %v", d, left)
		}
	}
}
