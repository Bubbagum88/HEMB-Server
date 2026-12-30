package ops

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
)

// Proxmox's backups of the guests change once a night, and listing them can wake a sleeping NAS, so a good answer
// is kept for an hour. A bad one is looked at again sooner, so a fix shows.
const (
	guestBackupsGood = time.Hour
	guestBackupsBad  = 5 * time.Minute
)

var guestBackupsSeen struct {
	sync.Mutex
	key   string
	at    time.Time
	state proxmox.BackupState
}

// guestBackups is how the backups of the Proxmox guests stand; nil when HEMB doesn't look after them.
func guestBackups(ctx context.Context, cfg config.Config, now time.Time) *proxmox.BackupState {
	p := cfg.Proxmox
	if p == nil || p.Backup == nil || p.URL == "" {
		return nil
	}
	b, _ := json.Marshal(p.Backup)
	key := p.URL + " " + string(b)
	seen := &guestBackupsSeen
	seen.Lock()
	defer seen.Unlock()
	keep := guestBackupsBad
	if seen.state.OK {
		keep = guestBackupsGood
	}
	if seen.key == key && now.Sub(seen.at) < keep {
		st := seen.state
		return &st
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c := &proxmox.Client{BaseURL: p.URL, TokenID: p.TokenID, Secret: cfg.ProxmoxSecret(), Fingerprint: p.Fingerprint}
	st, err := proxmox.ReadBackups(ctx, c, *p.Backup, now)
	if err != nil {
		st = proxmox.BackupState{Detail: "can't ask Proxmox: " + err.Error(), Fix: "check that " + p.URL + " answers"}
	}
	seen.key, seen.at, seen.state = key, now, st
	return &st
}
