package web

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

func TestDiskUsageNoMediaFolderHere(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("statfs is read on Linux")
	}
	dir := t.TempDir()
	for _, d := range diskUsage(filepath.Join(dir, "media-not-here"), dir) {
		if d.Name == "Media" {
			t.Fatalf("a missing media folder was shown as the drive above it: %+v", d)
		}
	}
	if d := diskUsage(dir, dir); len(d) == 0 || d[0].Name != "Media" {
		t.Fatalf("an existing media folder should come first: %+v", d)
	}
}

// fakeDisk stands in for the agents; it counts the questions.
func fakeDisk(t *testing.T, answer func(host, folder string) (*agent.DiskUse, error)) *int {
	asked := 0
	old := askDisk
	t.Cleanup(func() { askDisk = old })
	askDisk = func(cfg config.Config, host, folder string) (*agent.DiskUse, error) {
		asked++
		return answer(host, folder)
	}
	return &asked
}

var paired = &config.AgentLink{Port: 8781, Fingerprint: "sha256:x"}

// The Proxmox case: HEMB runs in its own container with no apps; the guests hold the media drive.
func TestStorageMediaOnAnotherMachine(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("statfs is read on Linux")
	}
	asked := fakeDisk(t, func(host, folder string) (*agent.DiskUse, error) {
		if host != "192.168.1.237" || folder != "/mnt/media" {
			t.Errorf("asked %s for %s", host, folder)
		}
		return &agent.DiskUse{Path: folder, Size: 955 << 30, Free: 700 << 30}, nil
	})
	dir := t.TempDir() // HEMB's own media folder exists, but no app here uses it
	cfg := config.Config{MediaDir: dir, DataDir: dir, Components: []config.Instance{{ID: "jellyfin", Host: "192.168.1.239"}},
		Machines: map[string]config.Machine{
			"192.168.1.50":  {Name: "Proxmox node pve1", ProxmoxNode: "pve1", Agent: paired},
			"192.168.1.237": {Name: "hemb-files", MediaDir: "/mnt/media", Agent: paired},
			"192.168.1.240": {Name: "not paired", MediaDir: "/mnt/media"},
		}}
	var r remoteMedia
	got := r.storage(cfg)
	if len(got) < 2 || got[0].Name != "Media" || got[0].SizeGB != 955 || got[0].FreeGB != 700 || got[0].Machine != "hemb-files (192.168.1.237)" || got[0].Note != "" {
		t.Fatalf("disks = %+v", got)
	}
	for _, d := range got[1:] {
		if d.Name == "Media" {
			t.Errorf("HEMB's own folder shown as media too: %+v", got)
		}
	}
	r.storage(cfg)
	if *asked != 1 {
		t.Errorf("the agent was asked %d times in a row, want once (cached)", *asked)
	}
}

func TestStorageLocalMediaWins(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("statfs is read on Linux")
	}
	asked := fakeDisk(t, func(string, string) (*agent.DiskUse, error) { return nil, errors.New("not asked") })
	dir := t.TempDir()
	cfg := config.Config{MediaDir: dir, DataDir: dir, Components: []config.Instance{{ID: "jellyfin"}},
		Machines: map[string]config.Machine{"192.168.1.237": {MediaDir: "/mnt/media", Agent: paired}}}
	if got := (&remoteMedia{}).storage(cfg); len(got) == 0 || got[0].Name != "Media" || got[0].Machine != "" {
		t.Errorf("media here, used by an app here, should win: %+v", got)
	}
	if got := (&remoteMedia{}).storage(config.Config{MediaDir: dir, DataDir: dir}); len(got) == 0 || got[0].Name != "Media" {
		t.Errorf("no other machine with media: %+v", got)
	}
	if *asked != 0 {
		t.Errorf("asked an agent %d times", *asked)
	}
}

func TestStorageSaysWhyNot(t *testing.T) {
	cfg := config.Config{Machines: map[string]config.Machine{"192.168.1.239": {Name: "hemb-media", MediaDir: "/mnt/media", Agent: paired}}}
	for _, c := range []struct {
		name string
		u    *agent.DiskUse
		err  error
		size int
		note string
	}{
		{"unreachable", nil, errors.New("connection refused"), 0, "couldn't ask hemb-media (192.168.1.239)"},
		{"old agent", nil, nil, 0, "older than this HEMB"},
		{"no drive mounted", &agent.DiskUse{Size: 8 << 30, Free: 5 << 30, SystemDisk: true}, nil, 8, "system disk"},
	} {
		fakeDisk(t, func(string, string) (*agent.DiskUse, error) { return c.u, c.err })
		got := (&remoteMedia{}).storage(cfg)
		if len(got) == 0 || got[0].Name != "Media" || got[0].SizeGB != c.size || !strings.Contains(got[0].Note, c.note) {
			t.Errorf("%s: disks = %+v", c.name, got)
		}
	}
}
