package config

import (
	"strings"
	"testing"
	"time"
)

func TestProxmoxBackup(t *testing.T) {
	ok := ProxmoxBackup{Storage: "nas", Schedule: "03:30", KeepDaily: 3}
	pbs := ProxmoxBackupServer{Address: "192.0.2.60", Datastore: "main", Username: "hemb@pbs!proxmox", Fingerprint: "sha256:" + strings.Repeat("ab", 32)}
	for name, c := range map[string]struct {
		change func(*ProxmoxBackup)
		want   string
	}{
		"fine":          {func(*ProxmoxBackup) {}, ""},
		"days":          {func(b *ProxmoxBackup) { b.Schedule = "mon,thu 02:00" }, ""},
		"bad day":       {func(b *ProxmoxBackup) { b.Schedule = "someday 02:00" }, "schedule"},
		"bad time":      {func(b *ProxmoxBackup) { b.Schedule = "24:00" }, "schedule"},
		"an option":     {func(b *ProxmoxBackup) { b.Storage = "--script" }, "storage"},
		"keep none":     {func(b *ProxmoxBackup) { b.KeepDaily = 0 }, "at least one"},
		"server":        {func(b *ProxmoxBackup) { s := pbs; b.Server = &s }, ""},
		"server url":    {func(b *ProxmoxBackup) { s := pbs; s.Address = "https://x/"; b.Server = &s }, "address"},
		"server user":   {func(b *ProxmoxBackup) { s := pbs; s.Username = "hemb"; b.Server = &s }, "user"},
		"no confirming": {func(b *ProxmoxBackup) { s := pbs; s.Fingerprint = ""; b.Server = &s }, "fingerprint"},
	} {
		b := ok
		c.change(&b)
		got := strings.Join((&Proxmox{Backup: &b}).validateBackup(), "; ")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
	for s, days := range map[string]int{"03:30": 1, "sat 03:30": 7, "mon,thu 02:00": 4, "sat,sun 02:00": 6, "mon,tue,wed,thu,fri,sat,sun 02:00": 1} {
		if g := (ProxmoxBackup{Schedule: s}).Gap(); g != time.Duration(days)*24*time.Hour {
			t.Errorf("%s: %v", s, g)
		}
	}
}
