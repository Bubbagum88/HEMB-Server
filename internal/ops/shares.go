package ops

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// Shares: a NAS folder becomes a systemd mount unit (systemd mounts it at boot, after the network) and Docker is
// told to wait for it (RequiresMountsFor in a drop-in), so no app starts on an empty folder. HEMB doesn't mount
// anything itself or touch /etc/fstab; systemd does the work, and hemb check reads the result.

// unitDir is where the units go (tests point it at a temporary folder).
var unitDir = "/etc/systemd/system"

// mountHelper is the program the kernel mount needs for each share type, and the Debian package that has it.
var mountHelper = map[string][2]string{"nfs": {"mount.nfs", "nfs-common"}, "smb": {"mount.cifs", "cifs-utils"}}

var lookPath = exec.LookPath // tests replace it

// shareUnit is the mount unit for one share.
func shareUnit(cfg config.Config, s config.Share) string {
	typ := "nfs"
	opts := []string{"_netdev", "nofail"}
	if s.Type() == "smb" {
		typ = "cifs"
		opts = append(opts, fmt.Sprintf("uid=%d", cfg.PUID), fmt.Sprintf("gid=%d", cfg.PGID), "file_mode=0664", "dir_mode=0775",
			"credentials="+cfg.SecretPath(s.SecretName(), "cifs"))
	}
	if s.ReadOnly {
		opts = append(opts, "ro")
	} else {
		opts = append(opts, "rw")
	}
	if s.Options != "" {
		opts = append(opts, s.Options)
	}
	return fmt.Sprintf(`# Written by HEMB (hemb.json "shares"); hemb apply rewrites it.
[Unit]
Description=HEMB share %s
Wants=network-online.target
After=network-online.target

[Mount]
What=%s
Where=%s
Type=%s
Options=%s
TimeoutSec=90

[Install]
WantedBy=remote-fs.target
`, s.Source, s.Source, filepathClean(s.At), typ, strings.Join(opts, ","))
}

func filepathClean(p string) string { return filepath.ToSlash(filepath.Clean(p)) }

// dockerDropIn makes Docker wait for every share at boot.
func dockerDropIn(shares []config.Share) string {
	var at []string
	for _, s := range shares {
		at = append(at, filepathClean(s.At))
	}
	sort.Strings(at)
	return "# Written by HEMB: Docker starts the apps only once their shares are mounted.\n[Unit]\nRequiresMountsFor=" + strings.Join(at, " ") + "\n"
}

const mountLimit = 3 * time.Minute

// sharesWait is the install step of an app that waits for this machine's shares.
var sharesWait = verbs.Outcome{Status: verbs.Manual, Waits: true, Detail: "waits for the shares (above), so it doesn't start on an empty folder",
	Text: "Sort out the shares, then run apply again."}

// applyShares sets up this machine's shares: the mount helper is there, the SMB login file, the mount units and
// Docker's wait, then each share is mounted. ok is false while one isn't mounted (the apps wait for it).
func applyShares(ctx context.Context, cfg config.Config, r *verbs.Runner, emit func(StepResult)) (ok bool) {
	if len(cfg.Shares) == 0 || runtime.GOOS != "linux" {
		return true
	}
	ok = true
	step := func(s config.Share, o verbs.Outcome) {
		ok = ok && (o.Status == verbs.Done || o.Status == verbs.Planned)
		emit(StepResult{"shares", s.At, o})
	}
	changed := false
	var ready []config.Share
	for _, s := range cfg.Shares {
		h := mountHelper[s.Type()]
		if _, err := lookPath(h[0]); err != nil {
			step(s, verbs.Outcome{Status: verbs.Manual, Detail: h[0] + " isn't installed, so this machine can't mount " + s.Type() + " shares",
				Text: "sudo apt install " + h[1] + " (or your system's package with " + h[0] + "), then run apply again", Waits: true})
			continue
		}
		if s.Type() == "smb" {
			user, uok := cfg.Secret(s.SecretName(), "username")
			pass, pok := cfg.Secret(s.SecretName(), "password")
			if !uok || !pok {
				step(s, verbs.Outcome{Status: verbs.Manual, Detail: "no login saved for " + s.Source,
					Text: "hemb share login " + s.At + " saves the share's user name and password, then run apply again", Waits: true})
				continue
			}
			if !r.DryRun {
				cred := "username=" + user + "\npassword=" + pass + "\n"
				if err := writeChanged(cfg.SecretPath(s.SecretName(), "cifs"), cred, 0o600); err != nil {
					step(s, verbs.Outcome{Status: verbs.Failed, Detail: "the login file: " + err.Error()})
					continue
				}
			}
		}
		unit := filepath.Join(unitDir, mountUnit(s.At))
		if r.DryRun {
			step(s, verbs.Outcome{Status: verbs.Planned, Detail: fmt.Sprintf("write %s (%s at %s), mount it, and have Docker wait for it at boot", unit, s.Source, s.At)})
			continue
		}
		if err := os.MkdirAll(s.At, 0o755); err != nil {
			step(s, verbs.Outcome{Status: verbs.Failed, Detail: err.Error()})
			continue
		}
		c, err := writeChangedReport(unit, shareUnit(cfg, s), 0o644)
		if err != nil {
			step(s, verbs.Outcome{Status: verbs.Failed, Detail: err.Error()})
			continue
		}
		changed = changed || c
		ready = append(ready, s)
	}
	if r.DryRun || len(ready) == 0 {
		return ok
	}
	c, err := writeChangedReport(filepath.Join(unitDir, "docker.service.d", "hemb-shares.conf"), dockerDropIn(cfg.Shares), 0o644)
	if err != nil {
		emit(StepResult{"shares", "Docker waits for the shares", verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}})
		return false
	}
	changed = changed || c
	if changed {
		if out, err := r.Exec(ctx, "systemctl", "daemon-reload"); err != nil {
			emit(StepResult{"shares", "systemd", verbs.Outcome{Status: verbs.Failed, Detail: "systemctl daemon-reload: " + lastLine(string(out))}})
			return false
		}
	}
	for _, s := range ready {
		u := mountUnit(s.At)
		// systemd gives up on a mount by itself after 90 s; the limit is for a systemd that doesn't answer
		step(s, timed(ctx, r, "shares", s.At, "mounting "+s.Source, live.Limits{Total: mountLimit}, func(ctx context.Context) verbs.Outcome {
			if out, err := r.Exec(ctx, "systemctl", "enable", "--now", u); err != nil {
				return verbs.Outcome{Status: verbs.Failed, Detail: "couldn't mount " + s.Source + ": " + lastLine(string(out)),
					Text: "see why: journalctl -u " + u + " (is " + s.Server() + " on, and does it share that folder with this machine?)"}
			}
			return verbs.Outcome{Status: verbs.Done, Detail: fmt.Sprintf("%s mounted at %s (%s); Docker waits for it at boot", s.Source, s.At, mountUnit(s.At))}
		}))
	}
	return ok
}

func writeChanged(path, content string, mode os.FileMode) error {
	_, err := writeChangedReport(path, content, mode)
	return err
}

// writeChangedReport writes a file only when it differs, and says whether it did.
func writeChangedReport(path, content string, mode os.FileMode) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, []byte(content)) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	return true, atomicfile.Write(path, []byte(content), mode)
}

// shareEntries are the configured shares as mount entries, so hemb check tests them like /etc/fstab's.
func shareEntries(cfg config.Config) []fstabEntry {
	var out []fstabEntry
	for _, s := range cfg.Shares {
		typ := "nfs"
		if s.Type() == "smb" {
			typ = "cifs"
		}
		out = append(out, fstabEntry{dev: s.Source, dir: filepathClean(s.At), typ: typ, opts: map[string]bool{"nofail": true, "_netdev": true}})
	}
	return out
}

// MountUnit is systemd's unit name for a mount point (mnt-media.mount).
func MountUnit(dir string) string { return mountUnit(dir) }
