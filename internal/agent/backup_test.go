package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestSetBackupJob(t *testing.T) {
	ctx := context.Background()
	exists, broken := false, false
	var cmds []string
	y := System{Exec: func(_ context.Context, name string, args ...string) ([]byte, error) {
		cmds = append(cmds, name+" "+strings.Join(args, " "))
		if args[0] == "get" && broken {
			return []byte("ipcc_send_rec failed: Connection refused"), errors.New("exit status 111")
		}
		if args[0] == "get" && !exists {
			return []byte("No such job 'hemb-guests'"), errors.New("exit status 2")
		}
		return []byte("{}"), nil
	}}
	j := BackupJob{Storage: "nas", Schedule: "sat 03:30", Pool: "hemb", Prune: "keep-daily=3,keep-weekly=2"}
	if _, err := y.SetBackupJob(ctx, j); err != nil || len(cmds) != 2 || !strings.HasPrefix(cmds[1], "pvesh create /cluster/backup --schedule sat 03:30 --storage nas") || !strings.Contains(cmds[1], "--id hemb-guests") {
		t.Errorf("%v %v", err, cmds)
	}
	// asked again after an answer that got lost: it changes the job that is there
	exists, cmds = true, nil
	if _, err := y.SetBackupJob(ctx, j); err != nil || !strings.HasPrefix(cmds[1], "pvesh set /cluster/backup/hemb-guests ") || strings.Contains(cmds[1], "--mode") {
		t.Errorf("%v %v", err, cmds)
	}
	cmds = nil
	if _, err := y.SetBackupJob(ctx, BackupJob{Remove: true}); err != nil || cmds[1] != "pvesh delete /cluster/backup/hemb-guests" {
		t.Errorf("%v %v", err, cmds)
	}
	exists, cmds = false, nil
	if _, err := y.SetBackupJob(ctx, BackupJob{Remove: true}); err != nil || len(cmds) != 1 {
		t.Errorf("gone already: %v %v", err, cmds)
	}
	broken, cmds = true, nil
	if _, err := y.SetBackupJob(ctx, j); err == nil || len(cmds) != 1 {
		t.Errorf("Proxmox doesn't answer, so nothing is made: %v %v", err, cmds)
	}
	broken, cmds = false, nil
	for name, bad := range map[string]BackupJob{
		"an option":  {Storage: "--script", Schedule: "03:30", Prune: "keep-daily=1"},
		"a schedule": {Storage: "nas", Schedule: "03:30; reboot", Prune: "keep-daily=1"},
		"a prune":    {Storage: "nas", Schedule: "03:30", Prune: "keep-all=1"},
		"a pool":     {Storage: "nas", Schedule: "03:30", Prune: "keep-daily=1", Pool: "a b"},
		"nothing":    {},
	} {
		if _, err := y.SetBackupJob(ctx, bad); err == nil || len(cmds) != 0 {
			t.Errorf("%s: %v %v", name, err, cmds)
		}
	}
	if c := j.Command(); !strings.Contains(c, "--schedule 'sat 03:30'") || !strings.Contains(c, "'{{guestname}}'") {
		t.Errorf("for pasting: %s", c)
	}
}
