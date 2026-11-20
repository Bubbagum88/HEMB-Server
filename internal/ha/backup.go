package ha

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Backups through Home Assistant's own backup integration (websocket, homeassistant/components/backup/
// websocket.py; checked against Home Assistant 2026.11.2): backup/agents/info lists where backups can go,
// backup/generate starts one and answers with a job id at once, backup/info lists the backups and the
// manager's state ("idle" when nothing runs) and its last event (a create event says completed or failed).
// The local agent is "backup.local" on a Home Assistant container and "hassio.local" on Home Assistant OS.

// Backup is one backup Home Assistant knows.
type Backup struct {
	ID   string `json:"backup_id"`
	Name string `json:"name"`
	Date string `json:"date"`
}

type backupInfo struct {
	Backups    []Backup `json:"backups"`
	State      string   `json:"state"`
	LastAction *struct {
		ManagerState string `json:"manager_state"`
		State        string `json:"state"`
		Reason       string `json:"reason"`
	} `json:"last_action_event"`
}

func (ws *WS) backupInfo(ctx context.Context) (backupInfo, error) {
	var r backupInfo
	err := ws.Call(ctx, "backup/info", nil, &r)
	return r, err
}

// Backups lists the backups Home Assistant has.
func (ws *WS) Backups(ctx context.Context) ([]Backup, error) {
	r, err := ws.backupInfo(ctx)
	return r.Backups, err
}

// LocalBackupAgent is the agent that keeps backups on Home Assistant's own disk.
func (ws *WS) LocalBackupAgent(ctx context.Context) (string, error) {
	var r struct {
		Agents []struct {
			ID string `json:"agent_id"`
		} `json:"agents"`
	}
	if err := ws.Call(ctx, "backup/agents/info", nil, &r); err != nil {
		return "", err
	}
	var ids []string
	for _, a := range r.Agents {
		if strings.HasSuffix(a.ID, ".local") {
			return a.ID, nil
		}
		ids = append(ids, a.ID)
	}
	return "", fmt.Errorf("Home Assistant has no local backup location (it offers: %s)", strings.Join(ids, ", "))
}

// EnsureBackup makes sure Home Assistant has a backup named name, check-first: when one by that name exists
// it is left as it is and made is false. Otherwise it backs up Home Assistant (its settings and database) to
// its own disk and waits until the backup is listed. poll is how often it asks; the context bounds the wait.
func (ws *WS) EnsureBackup(ctx context.Context, name string, poll time.Duration) (b Backup, made bool, err error) {
	info, err := ws.backupInfo(ctx)
	if err != nil {
		return b, false, err
	}
	for _, x := range info.Backups {
		if x.Name == name {
			return x, false, nil
		}
	}
	if info.State != "" && info.State != "idle" {
		return b, false, fmt.Errorf("Home Assistant is busy with another backup or restore (%s): try again when it's done", info.State)
	}
	agent, err := ws.LocalBackupAgent(ctx)
	if err != nil {
		return b, false, err
	}
	fields := map[string]any{"agent_ids": []string{agent}, "name": name, "include_homeassistant": true, "include_database": true}
	if err := ws.Call(ctx, "backup/generate", fields, nil); err != nil {
		return b, false, err
	}
	for {
		select {
		case <-ctx.Done():
			return b, false, fmt.Errorf("Home Assistant's backup %q didn't finish in time; it may still be running (Settings > System > Backups)", name)
		case <-time.After(poll):
		}
		info, err := ws.backupInfo(ctx)
		if err != nil {
			return b, false, err
		}
		if a := info.LastAction; a != nil && a.ManagerState == "create_backup" && a.State == "failed" {
			return b, false, fmt.Errorf("Home Assistant's backup failed (%s)", a.Reason)
		}
		if info.State != "idle" {
			continue
		}
		for _, x := range info.Backups {
			if x.Name == name {
				return x, true, nil
			}
		}
	}
}

// PruneBackups deletes the oldest backups whose names start with prefix, keeping the newest keep of them. Only
// backups HEMB named are ever touched. It returns how many it deleted.
func (ws *WS) PruneBackups(ctx context.Context, prefix string, keep int) (int, error) {
	list, err := ws.Backups(ctx)
	if err != nil {
		return 0, err
	}
	var ours []Backup
	for _, b := range list {
		if strings.HasPrefix(b.Name, prefix) {
			ours = append(ours, b)
		}
	}
	sort.Slice(ours, func(i, j int) bool { return ours[i].Date > ours[j].Date }) // ISO dates: newest first
	n := 0
	for i := keep; i < len(ours); i++ {
		if err := ws.Call(ctx, "backup/delete", map[string]any{"backup_id": ours[i].ID}, nil); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
