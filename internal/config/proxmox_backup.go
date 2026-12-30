package config

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// ProxmoxBackup is the backup of whole guests, made by Proxmox itself every night (docs/proxmox.md, "Backups of the
// guests"). HEMB only sets up the job and checks that new backups appear.
type ProxmoxBackup struct {
	// Storage is the Proxmox storage the backups go to: a folder, a NAS share or a Proxmox Backup Server.
	Storage string `json:"storage"`
	// Schedule is a time (03:30), with days before it for less often than nightly (sat 03:30, mon,thu 02:00).
	Schedule string `json:"schedule"`
	// Keep is how many backups stay of each guest; Proxmox removes older ones after each run.
	KeepDaily   int `json:"keep_daily,omitempty"`
	KeepWeekly  int `json:"keep_weekly,omitempty"`
	KeepMonthly int `json:"keep_monthly,omitempty"`
	// All backs up every guest on the cluster, not only the ones HEMB made.
	All bool `json:"all,omitempty"`
	// Server is a Proxmox Backup Server for HEMB to add to Proxmox as Storage; nil when Storage is there already.
	Server *ProxmoxBackupServer `json:"server,omitempty"`
	// Since is when it was set up: a guest without a backup is a problem only once a run is overdue.
	Since time.Time `json:"since"`
}

// ProxmoxBackupServer is how Proxmox reaches a Proxmox Backup Server. Its password (or API token secret) is kept
// beside the config, never here.
type ProxmoxBackupServer struct {
	Address     string `json:"address"` // 192.168.1.60
	Datastore   string `json:"datastore"`
	Namespace   string `json:"namespace,omitempty"`
	Username    string `json:"username"`    // hemb@pbs, or a token: hemb@pbs!proxmox
	Fingerprint string `json:"fingerprint"` // of its certificate, confirmed by the person: sha256:<hex>
}

// BackupServerSecret is where the Proxmox Backup Server's password is kept (secrets/<this>.password).
const BackupServerSecret = "proxmox-backup-server"

const backupDays = `(mon|tue|wed|thu|fri|sat|sun)`

var (
	backupSchedule = regexp.MustCompile(`^(` + backupDays + `(,` + backupDays + `)* )?([01]\d|2[0-3]):[0-5]\d$`)
	backupStorage  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,60}[A-Za-z0-9]$`)
	backupHost     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.:-]{0,252}$`)
	backupName     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)
	backupSpace    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*){0,7}$`)
	backupUser     = regexp.MustCompile(`^[^\s:/@!]+@[A-Za-z][A-Za-z0-9._-]+(![A-Za-z][A-Za-z0-9._-]+)?$`)
	sha256Print    = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// ValidBackupSchedule: a schedule HEMB gives to Proxmox.
func ValidBackupSchedule(s string) bool { return backupSchedule.MatchString(s) }

// ValidStorageID: a Proxmox storage ID.
func ValidStorageID(s string) bool { return backupStorage.MatchString(s) }

// DefaultKeep fills in how many backups to keep when none is chosen. A Proxmox Backup Server stores only what
// changed, so it keeps as many as HEMB's own backups; elsewhere every backup is a full copy of the guest.
func (b *ProxmoxBackup) DefaultKeep(server bool) {
	if b.KeepDaily+b.KeepWeekly+b.KeepMonthly > 0 {
		return
	}
	b.KeepDaily, b.KeepWeekly, b.KeepMonthly = 3, 2, 1
	if server {
		b.KeepDaily, b.KeepWeekly, b.KeepMonthly = 7, 4, 6
	}
}

// Gap is the longest time between two runs.
func (b ProxmoxBackup) Gap() time.Duration {
	days, _, some := strings.Cut(b.Schedule, " ")
	if !some {
		return 24 * time.Hour
	}
	on := [7]bool{}
	for i, d := range []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"} {
		on[i] = strings.Contains(days, d)
	}
	most, since := 0, 0
	for i := 0; i < 14; i++ { // two weeks, so the gap over the weekend counts
		since++
		if on[i%7] {
			if i >= 7 || most > 0 {
				most = max(most, since)
			} else {
				most = 1
			}
			since = 0
		}
	}
	return time.Duration(most) * 24 * time.Hour
}

func (p *Proxmox) validateBackup() []string {
	if p == nil || p.Backup == nil {
		return nil
	}
	b := p.Backup
	var errs []string
	bad := func(f string, a ...any) { errs = append(errs, "proxmox backup: "+fmt.Sprintf(f, a...)) }
	if !ValidStorageID(b.Storage) {
		bad("storage must be a Proxmox storage ID, like nas-backup")
	}
	if !ValidBackupSchedule(b.Schedule) {
		bad("schedule is a time like 03:30, or days and a time like sat 03:30")
	}
	for _, k := range []int{b.KeepDaily, b.KeepWeekly, b.KeepMonthly} {
		if k < 0 || k > 365 {
			bad("keep between 0 and 365")
		}
	}
	if b.KeepDaily+b.KeepWeekly+b.KeepMonthly < 1 {
		bad("keep at least one backup")
	}
	if s := b.Server; s != nil {
		if !backupHost.MatchString(s.Address) {
			bad("the backup server's address is a name or IP address, without https:// or a port")
		}
		if !backupName.MatchString(s.Datastore) {
			bad("the backup server's datastore is a name, like main")
		}
		if s.Namespace != "" && !backupSpace.MatchString(s.Namespace) {
			bad("the backup server's namespace is a name, like home")
		}
		if !backupUser.MatchString(s.Username) {
			bad("the backup server's user is like hemb@pbs, or a token like hemb@pbs!proxmox")
		}
		if !sha256Print.MatchString(s.Fingerprint) {
			bad("the backup server's certificate fingerprint is missing: confirm it first")
		}
	}
	return errs
}
