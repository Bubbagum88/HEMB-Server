package web

import (
	"path/filepath"
	"runtime"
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

func TestRemoteMediaDrive(t *testing.T) {
	asked := 0
	old := askDisk
	t.Cleanup(func() { askDisk = old })
	askDisk = func(cfg config.Config, host, folder string) (*agent.DiskUse, error) {
		asked++
		if host != "192.168.1.237" || folder != "/mnt/media" {
			t.Errorf("asked %s for %s", host, folder)
		}
		return &agent.DiskUse{Path: folder, Size: 955 << 30, Free: 700 << 30}, nil
	}
	paired := &config.AgentLink{Port: 8781, Fingerprint: "sha256:x"}
	cfg := config.Config{Machines: map[string]config.Machine{
		"192.168.1.50":  {Name: "Proxmox node pve1", Agent: paired},
		"192.168.1.237": {Name: "hemb-files", MediaDir: "/mnt/media", Agent: paired},
		"192.168.1.240": {Name: "not paired", MediaDir: "/mnt/media"},
	}}
	var r remoteMedia
	sys := []Disk{{Name: "System", Path: "/", SizeGB: 31, FreeGB: 28}}
	got := r.withRemoteMedia(cfg, sys)
	if len(got) != 2 || got[0].Name != "Media" || got[0].SizeGB != 955 || got[0].FreeGB != 700 || got[0].Machine == "" {
		t.Fatalf("disks = %+v", got)
	}
	r.withRemoteMedia(cfg, sys)
	if asked != 1 {
		t.Errorf("the agent was asked %d times in a row, want once (cached)", asked)
	}
	local := []Disk{{Name: "Media", Path: "/srv/media", SizeGB: 2000}}
	if got := r.withRemoteMedia(cfg, local); len(got) != 1 || got[0].SizeGB != 2000 {
		t.Errorf("media on this machine should win: %+v", got)
	}
	if got := (&remoteMedia{}).withRemoteMedia(config.Config{}, sys); len(got) != 1 {
		t.Errorf("no machine with media: %+v", got)
	}
}
