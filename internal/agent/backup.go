package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

// BackupJobID is the one Proxmox backup job HEMB makes and changes; every other job is the person's.
const BackupJobID = "hemb-guests"

// BackupJob asks the agent on a Proxmox node to set up HEMB's backup job for the whole cluster (Proxmox gives the
// right to do that to administrators only, not to HEMB's API token).
type BackupJob struct {
	Remove   bool   `json:"remove,omitempty"` // take the job away; the backups stay
	Storage  string `json:"storage,omitempty"`
	Schedule string `json:"schedule,omitempty"`
	Pool     string `json:"pool,omitempty"` // the guests in this pool; empty: every guest
	Prune    string `json:"prune,omitempty"`
	Exists   bool   `json:"exists,omitempty"` // change the job that is there instead of making one
}

// Param is one setting of the job.
type Param struct{ Key, Value string }

// Params are the job's settings, the same for the API and pvesh. A job that exists keeps what HEMB doesn't look
// after (its mode, compression and notifications), so the person can change those in Proxmox.
func (j BackupJob) Params() []Param {
	p := []Param{{"schedule", j.Schedule}, {"storage", j.Storage}, {"prune-backups", j.Prune}}
	if j.Pool != "" {
		p = append(p, Param{"pool", j.Pool})
	} else {
		p = append(p, Param{"all", "1"})
	}
	if !j.Exists {
		p = append(p, Param{"id", BackupJobID}, Param{"mode", "snapshot"}, Param{"compress", "zstd"}, Param{"repeat-missed", "1"},
			Param{"notes-template", "{{guestname}}"}, Param{"comment", "Made by HEMB"})
	}
	return p
}

// Pvesh is the job as arguments of pvesh, Proxmox's command line for its API.
func (j BackupJob) Pvesh() []string {
	if j.Remove {
		return []string{"delete", "/cluster/backup/" + BackupJobID}
	}
	args := []string{"create", "/cluster/backup"}
	if j.Exists {
		args = []string{"set", "/cluster/backup/" + BackupJobID}
	}
	for _, p := range j.Params() {
		args = append(args, "--"+p.Key, p.Value)
	}
	return args
}

// Command is the same for a person to paste into a node's Shell.
func (j BackupJob) Command() string {
	out := "pvesh"
	for _, a := range j.Pvesh() {
		if plainArg.MatchString(a) {
			out += " " + a
		} else {
			out += " '" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return out
}

var (
	plainArg  = regexp.MustCompile(`^[A-Za-z0-9/_.,:=-]+$`)
	poolName  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,40}$`)
	pruneRule = regexp.MustCompile(`^keep-(daily|weekly|monthly)=[1-9]\d{0,2}(,keep-(daily|weekly|monthly)=[1-9]\d{0,2}){0,2}$`)
)

// SetBackupJob makes, changes or removes HEMB's backup job with pvesh.
func (y System) SetBackupJob(ctx context.Context, j BackupJob) (string, error) {
	if !j.Remove && (!config.ValidStorageID(j.Storage) || !config.ValidBackupSchedule(j.Schedule) || !pruneRule.MatchString(j.Prune) || j.Pool != "" && !poolName.MatchString(j.Pool)) {
		return "", errors.New("bad request: a backup job needs a storage, a time and how many backups to keep")
	}
	// what is there now decides, not what the asker saw: a repeated request changes nothing
	out, err := y.Exec(ctx, "pvesh", "get", "/cluster/backup/"+BackupJobID, "--output-format", "json")
	j.Exists = err == nil
	if err != nil && !strings.Contains(string(out), "No such job") {
		return "", fmt.Errorf("pvesh: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if j.Remove && !j.Exists {
		return "the backup job is gone already", nil
	}
	if out, err := y.Exec(ctx, "pvesh", j.Pvesh()...); err != nil {
		return "", fmt.Errorf("pvesh: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if j.Remove {
		return "removed the backup job; the backups stay", nil
	}
	return "set up the backup job", nil
}

func (s *Server) backupJob(w http.ResponseWriter, r *http.Request) {
	postJSON(w, r, func(j BackupJob) (string, error) { return s.sys().SetBackupJob(r.Context(), j) })
}

// SetBackupJob has the agent (on a Proxmox node) set up HEMB's backup job.
func (c *Client) SetBackupJob(ctx context.Context, j BackupJob) (string, error) {
	return c.post(ctx, "/v1/pve/backup-job", j)
}
