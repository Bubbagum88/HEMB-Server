// Package backup runs the media backups with restic: nightly backups of app data and chosen media
// folders, old-backup cleanup, and regular restore tests that prove a backup can actually be read back.
package backup

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/manager/internal/config"
)

const StatusFile = "/var/lib/hemb/backup.json"

type Status struct {
	Running         bool      `json:"running"`
	LastRun         time.Time `json:"last_run"`
	LastOK          time.Time `json:"last_ok"`
	OK              bool      `json:"ok"`
	Message         string    `json:"message"`
	AddedBytes      int64     `json:"added_bytes"`
	TotalBytes      int64     `json:"total_bytes"`
	DurationSec     float64   `json:"duration_sec"`
	Snapshot        string    `json:"snapshot"`
	TargetReachable bool      `json:"target_reachable"`
	Paused          bool      `json:"paused"`
	LastRestoreTest time.Time `json:"last_restore_test"`
	RestoreOK       bool      `json:"restore_ok"`
	RestoreMessage  string    `json:"restore_message"`
}

// Runner owns the backup status; one backup or restore test runs at a time.
type Runner struct {
	cfg    config.Config
	path   string
	mu     sync.Mutex
	busy   sync.Mutex
	status Status
	Log    func(string)
}

func New(cfg config.Config, statusPath string) *Runner {
	r := &Runner{cfg: cfg, path: statusPath, Log: func(string) {}}
	if b, err := os.ReadFile(statusPath); err == nil {
		_ = json.Unmarshal(b, &r.status)
	}
	r.status.Running = false
	return r
}

func (r *Runner) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

func (r *Runner) update(f func(*Status)) {
	r.mu.Lock()
	f(&r.status)
	s := r.status
	r.mu.Unlock()
	_ = os.MkdirAll(filepath.Dir(r.path), 0o755)
	b, _ := json.MarshalIndent(s, "", "  ")
	tmp := r.path + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, r.path)
	}
}

func (r *Runner) SetPaused(p bool) { r.update(func(s *Status) { s.Paused = p }) }

func (r *Runner) env() []string {
	return append(os.Environ(), "RESTIC_REPOSITORY="+r.cfg.Backup.Repo, "RESTIC_PASSWORD_FILE="+r.cfg.Backup.PasswordFile)
}

func (r *Runner) restic(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "restic", args...)
	cmd.Env = r.env()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
			msg = msg[i+1:]
		}
		return out, fmt.Errorf("restic %s: %v %s", args[0], err, msg)
	}
	return out, nil
}

// Reachable checks the backup target answers and the password opens it.
func (r *Runner) Reachable(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	_, err := r.restic(ctx, "cat", "config")
	ok := err == nil
	r.update(func(s *Status) { s.TargetReachable = ok })
	return ok
}

// Init creates the restic repository if it doesn't exist yet.
func (r *Runner) Init(ctx context.Context) error {
	if r.Reachable(ctx) {
		return nil
	}
	_, err := r.restic(ctx, "init")
	if err == nil {
		r.Reachable(ctx)
	}
	return err
}

// Paths returns what gets backed up: app settings/databases, calendars, and the chosen media folders.
func (r *Runner) Paths() []string {
	c := r.cfg
	paths := []string{filepath.Join(c.DataDir, "config"), filepath.Join(c.DataDir, "radicale")}
	for _, m := range c.Backup.Media {
		paths = append(paths, filepath.Join(c.MediaDir, m))
	}
	var out []string
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

var ErrBusy = errors.New("a backup or restore test is already running")

// Run makes one backup. stopApps briefly stops apps with databases so their files are consistent.
func (r *Runner) Run(ctx context.Context, stopApps func(bool)) error {
	if !r.busy.TryLock() {
		return ErrBusy
	}
	defer r.busy.Unlock()
	start := time.Now()
	r.update(func(s *Status) { s.Running = true; s.LastRun = start })
	fail := func(err error) error {
		r.update(func(s *Status) {
			s.Running = false
			s.OK = false
			s.Message = err.Error()
			s.DurationSec = time.Since(start).Seconds()
		})
		r.Log("backup failed: " + err.Error())
		return err
	}
	if _, err := exec.LookPath("restic"); err != nil {
		return fail(errors.New("restic is not installed (sudo hemb deploy installs it)"))
	}
	if !r.Reachable(ctx) {
		return fail(fmt.Errorf("backup target %s is not reachable (is the share mounted or the drive plugged in?)", r.cfg.Backup.Repo))
	}
	paths := r.Paths()
	if len(paths) == 0 {
		return fail(errors.New("nothing to back up: none of the folders exist yet"))
	}
	if stopApps != nil {
		stopApps(true)
	}
	args := append([]string{"backup", "--json", "--tag", "hemb", "--exclude-caches",
		"--exclude", filepath.Join(r.cfg.DataDir, "cache")}, paths...)
	out, err := r.restic(ctx, args...)
	if stopApps != nil {
		stopApps(false)
	}
	if err != nil {
		return fail(err)
	}
	sum := ParseSummary(out)
	k := r.cfg.Backup
	if _, err := r.restic(ctx, "forget", "--tag", "hemb", "--prune",
		"--keep-daily", strconv.Itoa(k.KeepDaily), "--keep-weekly", strconv.Itoa(k.KeepWeekly),
		"--keep-monthly", strconv.Itoa(k.KeepMonthly)); err != nil {
		r.Log("cleanup of old backups failed: " + err.Error())
	}
	msg := fmt.Sprintf("backed up %s (%s new)", HumanBytes(sum.TotalBytes), HumanBytes(sum.DataAdded))
	r.update(func(s *Status) {
		s.Running, s.OK, s.LastOK, s.Message = false, true, time.Now(), msg
		s.AddedBytes, s.TotalBytes, s.Snapshot = sum.DataAdded, sum.TotalBytes, sum.SnapshotID
		s.DurationSec = time.Since(start).Seconds()
	})
	r.Log(msg)
	return nil
}

type Summary struct {
	SnapshotID string `json:"snapshot_id"`
	DataAdded  int64  `json:"data_added"`
	TotalBytes int64  `json:"total_bytes_processed"`
}

// ParseSummary finds restic's final "summary" line in `backup --json` output.
func ParseSummary(out []byte) Summary {
	var sum Summary
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var line struct {
			Type string `json:"message_type"`
			Summary
		}
		if json.Unmarshal(sc.Bytes(), &line) == nil && line.Type == "summary" {
			sum = line.Summary
		}
	}
	return sum
}

// RestoreTest reads a few files back out of the latest backup and compares them with the originals.
func (r *Runner) RestoreTest(ctx context.Context) error {
	if !r.busy.TryLock() {
		return ErrBusy
	}
	defer r.busy.Unlock()
	res := func(ok bool, msg string) error {
		r.update(func(s *Status) { s.LastRestoreTest, s.RestoreOK, s.RestoreMessage = time.Now(), ok, msg })
		r.Log("restore test: " + msg)
		if !ok {
			return errors.New(msg)
		}
		return nil
	}
	out, err := r.restic(ctx, "ls", "--json", "latest", "--tag", "hemb")
	if err != nil {
		return res(false, err.Error())
	}
	type node struct {
		Type  string    `json:"type"`
		Path  string    `json:"path"`
		Size  int64     `json:"size"`
		MTime time.Time `json:"mtime"`
	}
	var files []node
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var n node
		if json.Unmarshal(sc.Bytes(), &n) == nil && n.Type == "file" && n.Size > 0 && n.Size < 64<<20 {
			files = append(files, n)
		}
	}
	if len(files) == 0 {
		return res(false, "the latest backup has no files to test")
	}
	rand.Shuffle(len(files), func(i, j int) { files[i], files[j] = files[j], files[i] })
	checked := 0
	for _, f := range files {
		if checked == 3 {
			break
		}
		fi, err := os.Stat(f.Path)
		if err != nil || !fi.ModTime().Equal(f.MTime) || fi.Size() != f.Size {
			continue // changed or gone since the backup: can't compare fairly
		}
		live, err := hashFile(f.Path)
		if err != nil {
			continue
		}
		cmd := exec.CommandContext(ctx, "restic", "dump", "latest", "--tag", "hemb", f.Path)
		cmd.Env = r.env()
		pipe, _ := cmd.StdoutPipe()
		if err := cmd.Start(); err != nil {
			return res(false, "restic dump: "+err.Error())
		}
		h := sha256.New()
		_, _ = io.Copy(h, pipe)
		if err := cmd.Wait(); err != nil {
			return res(false, fmt.Sprintf("could not read %s back from the backup: %v", f.Path, err))
		}
		if fmt.Sprintf("%x", h.Sum(nil)) != live {
			return res(false, fmt.Sprintf("%s in the backup does not match the original", f.Path))
		}
		checked++
	}
	if checked == 0 {
		return res(false, "no unchanged files to compare yet (try again after tonight's backup)")
	}
	return res(true, fmt.Sprintf("%d files read back from the backup and matched", checked))
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func HumanBytes(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "kMGTPE"[exp])
}

// NextRun is the next daily backup time after now.
func NextRun(now time.Time, hhmm string) time.Time {
	h, m, ok := config.ParseHHMM(hhmm)
	if !ok {
		h, m = 3, 30
	}
	t := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if !t.After(now) {
		t = t.Add(24 * time.Hour)
	}
	return t
}
