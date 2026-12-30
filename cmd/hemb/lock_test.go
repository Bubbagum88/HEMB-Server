package main

import (
	"runtime"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/changelock"
)

func TestChangeOf(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		args []string
		want bool
	}{
		{"apply", nil, true},
		{"apply", []string{"--prune"}, true},
		{"apply", []string{"--dry-run"}, false},
		{"apply", []string{"-dry-run=true"}, false},
		{"apply", []string{"--dry-run=false"}, true},
		{"remove", []string{"jellyfin", "--yes"}, true},
		{"migrate", []string{"plex", "jellyfin", "--dry-run"}, false},
		{"setup", nil, true},
		{"options", []string{"jellyfin"}, true},
		{"scan", nil, false},
		{"scan", []string{"--write"}, true},
		{"stacks", nil, false},
		{"stacks", []string{"--adopt"}, true},
		{"proxmox", []string{"plan"}, false},
		{"proxmox", []string{"facts"}, false},
		{"proxmox", []string{"apply"}, true},
		{"proxmox", []string{"backup", "storage=nas"}, true},
		{"proxmox", []string{"backup", "now"}, false},
		{"proxmox", []string{"usb"}, false},
		{"proxmox", []string{"usb", "give", "haos"}, true},
		{"proxmox", []string{"node", "pve1", "role=media"}, true},
		{"machine", nil, false},
		{"machine", []string{"list"}, false},
		{"machine", []string{"pair", "10.0.0.5", "123456"}, true},
		{"share", []string{"list"}, false},
		{"share", []string{"add", "x"}, true},
		{"voice", []string{"adopt"}, true},
		{"check", nil, false},
		{"resume", nil, true},
		{"resume", []string{"--dismiss"}, true},
		{"service", []string{"install"}, true},
		{"service", []string{"status"}, false},
		{"plan", nil, false},
		{"serve", nil, false}, // per job, inside the web page
		{"agent", []string{"serve"}, false},
	} {
		if got := changeOf(c.cmd, c.args) != ""; got != c.want {
			t.Errorf("changeOf(%s %v) locks = %v, want %v", c.cmd, c.args, got, c.want)
		}
	}
}

func TestTerminalApplyRefusedWhileAnotherHolds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no flock on Windows")
	}
	state := t.TempDir()
	held, err := changelock.Acquire(changelock.For(state), "the web page's apply")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	_, err = takeChangeLock(state, "apply", nil)
	if !changelock.IsBusy(err) || !strings.Contains(err.Error(), "the web page's apply") {
		t.Fatalf("got %v, want busy naming the web page", err)
	}
	if l, err := takeChangeLock(state, "check", nil); err != nil || l != nil {
		t.Fatalf("check takes no lock: %v %v", l, err)
	}
}
