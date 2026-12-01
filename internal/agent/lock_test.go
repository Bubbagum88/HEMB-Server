package agent

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/changelock"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

// TestInstallWaitsForLocalApply: an install asked by another HEMB is refused while someone on this machine runs
// hemb apply, and a dry run still answers.
func TestInstallWaitsForLocalApply(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no flock on Windows")
	}
	s := newServer(t)
	s.LockPath = filepath.Join(t.TempDir(), "hemb.lock")
	s.Install = func(context.Context, config.Config, string, bool, func(Step)) (map[string]string, error) {
		return nil, nil
	}
	addr := start(t, s, nil)
	code, _ := NewCode(s.Dir)
	fp, token, _, err := Pair(ctx(t), addr, code, "x")
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{Addr: addr, Fingerprint: fp, Token: token}
	home := config.Default()
	home.Components = []config.Instance{{ID: "immich", Install: true}}

	held, err := changelock.Acquire(s.LockPath, "hemb apply in a terminal")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Install(ctx(t), InstallRequest{Version: "v1", Config: home, ID: "immich"}, nil)
	if err == nil || !strings.Contains(err.Error(), "hemb apply in a terminal") {
		t.Fatalf("install while busy: %v", err)
	}
	if _, err := c.Install(ctx(t), InstallRequest{Version: "v1", Config: home, ID: "immich", DryRun: true}, nil); err != nil {
		t.Fatalf("a dry run changes nothing, so it needn't wait: %v", err)
	}
	held.Release()
	if _, err := c.Install(ctx(t), InstallRequest{Version: "v1", Config: home, ID: "immich"}, nil); err != nil {
		t.Fatalf("after the apply: %v", err)
	}
}
