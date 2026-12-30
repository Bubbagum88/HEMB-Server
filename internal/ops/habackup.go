package ops

import (
	"context"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// HABackupPrefix starts the name of every backup HEMB asks Home Assistant for; the date follows.
const HABackupPrefix = "HEMB before changes "

// haBackupsKept is how many of HEMB's own Home Assistant backups are kept; older ones are deleted. Backups the
// person or Home Assistant made are never touched.
const haBackupsKept = 3

// haBackupPage is Home Assistant's backups page.
const haBackupPage = "/config/backup/backups"

// haBackupWait bounds a backup (a big database on an old machine takes minutes); haBackupPoll is how often
// HEMB asks whether it is done.
var haBackupWait, haBackupPoll = 20 * time.Minute, 2 * time.Second

// haGate backs up Home Assistant once, before the first step of an apply that changes it (an ha- link verb, the
// voice pipeline) (practices.ha_backup,
// on by default; docs/voice-adopt.md, phase 2 step 1). A backup made earlier the same day counts. When the
// backup fails, apply leaves Home Assistant alone and says why.
type haGate struct {
	tried bool
	ok    bool
}

// ready says whether steps that change Home Assistant may run, backing it up first if that hasn't been tried.
func (g *haGate) ready(ctx context.Context, p *engine.Plan, r *verbs.Runner, emit func(StepResult)) bool {
	if g.tried {
		return g.ok
	}
	g.tried, g.ok = true, true
	if !p.Cfg.BackupHA() || !r.HA.HasToken() {
		return true // no token: the steps themselves say what's missing
	}
	if r.DryRun {
		emit(StepResult{"home-assistant", "backup", verbs.Outcome{Status: verbs.Planned,
			Detail: "back up Home Assistant to its own disk before changing it (once a day)"}})
		return true
	}
	o := timed(ctx, r, "home-assistant", "backup", "backing up Home Assistant before changing it", live.Limits{Total: haBackupWait + time.Minute},
		func(ctx context.Context) verbs.Outcome { return backupHA(ctx, p, r) })
	emit(StepResult{"home-assistant", "backup", o})
	g.ok = o.Status == verbs.Done
	return g.ok
}

func backupHA(ctx context.Context, p *engine.Plan, r *verbs.Runner) verbs.Outcome {
	page := strings.TrimRight(p.Cfg.HA.URL, "/") + haBackupPage
	held := "HEMB didn't change Home Assistant. Look at Settings > System > Backups, then run apply again. " +
		"To apply without this backup, set \"practices\": {\"ha_backup\": false} in hemb.json."
	ctx, cancel := context.WithTimeout(ctx, haBackupWait)
	defer cancel()
	ws, err := r.HA.Dial(ctx)
	if err != nil {
		return verbs.Outcome{Status: verbs.Failed, Detail: "couldn't back up Home Assistant: " + err.Error(), Text: held, URL: page}
	}
	defer ws.Close()
	name := HABackupPrefix + time.Now().Format("2006-01-02")
	_, made, err := ws.EnsureBackup(ctx, name, haBackupPoll)
	if err != nil {
		return verbs.Outcome{Status: verbs.Failed, Detail: err.Error(), Text: held, URL: page}
	}
	if !made {
		return verbs.Outcome{Status: verbs.Done, URL: page, Detail: "already backed up today: " + name}
	}
	detail := "backed up to its own disk: " + name
	if n, err := ws.PruneBackups(ctx, HABackupPrefix, haBackupsKept); err != nil {
		detail += " (couldn't remove older HEMB backups: " + err.Error() + ")"
	} else if n > 0 {
		detail += " (older HEMB backups removed, newest 3 kept)"
	}
	return verbs.Outcome{Status: verbs.Done, URL: page, Detail: detail}
}
