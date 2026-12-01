// Package journal keeps a record on the disk of the job that's changing this machine (an apply, a removal, making
// guests on a Proxmox cluster), written at its start, after each step and at its end. A job that is still marked
// running when nothing runs it any more was interrupted: the power went off, the machine restarted, HEMB crashed
// or was stopped. The dashboard and `hemb resume` find it here and offer to finish it; every step checks before it
// changes anything, so finishing is running the same job again.
package journal

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
)

// Kinds of job.
const (
	Apply   = "apply"   // install and connect the apps (on this machine, paired ones, or guests: the web page picks)
	Remove  = "remove"  // take one app out (Apps[0])
	Cluster = "cluster" // hemb proxmox apply: make the guests on the cluster
)

// Statuses.
const (
	Running   = "running"
	Done      = "done"
	Stopped   = "stopped"   // ended early on purpose: Ctrl-C, the service stopped it, its time ran out
	Dismissed = "dismissed" // interrupted, and the person chose not to finish it
)

// keepSteps is how many of a job's last steps are kept: enough to show where it stopped.
const keepSteps = 200

// Step is one step's outcome, as the dashboard shows it.
type Step struct {
	Component string `json:"component"`
	Label     string `json:"label"`
	Status    string `json:"status"`
	Detail    string `json:"detail,omitempty"`
}

// Job is the record in <state>/job.json.
type Job struct {
	Kind    string     `json:"kind"`
	Apps    []string   `json:"apps,omitempty"`
	Args    []string   `json:"args,omitempty"` // the command's flags (--prune), to run it the same way again
	By      string     `json:"by"`             // "web" or "terminal"
	Started time.Time  `json:"started"`
	Ended   *time.Time `json:"ended,omitempty"`
	PID     int        `json:"pid"`
	BootID  string     `json:"boot_id,omitempty"`
	Status  string     `json:"status"`
	Steps   []Step     `json:"steps,omitempty"`
}

// Path is the journal file in a state folder.
func Path(state string) string { return filepath.Join(state, "job.json") }

// Journal is a job being recorded. Its methods are safe from several goroutines, and do nothing on nil, so a
// caller that couldn't start one carries on without it.
type Journal struct {
	mu   sync.Mutex
	path string
	job  Job
}

// Start records a new job (replacing the last one) and returns it. by is "web" or "terminal".
func Start(state, kind string, apps, args []string, by string) (*Journal, error) {
	j := &Journal{path: Path(state), job: Job{Kind: kind, Apps: apps, Args: args, By: by, Started: time.Now().UTC(),
		PID: os.Getpid(), BootID: bootID(), Status: Running}}
	return j, j.save()
}

// Step adds a step's outcome.
func (j *Journal) Step(s Step) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.job.Steps = append(j.job.Steps, s)
	if n := len(j.job.Steps); n > keepSteps {
		j.job.Steps = append([]Step(nil), j.job.Steps[n-keepSteps:]...)
	}
	_ = j.saveLocked()
}

// Finish records the end: stopped when the job ended early on purpose (its context was cancelled).
func (j *Journal) Finish(stopped bool) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now().UTC()
	j.job.Ended, j.job.Status = &now, Done
	if stopped {
		j.job.Status = Stopped
	}
	_ = j.saveLocked()
}

func (j *Journal) save() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.saveLocked()
}

func (j *Journal) saveLocked() error {
	b, err := json.MarshalIndent(j.job, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(j.path, b, 0o644)
}

// Last reads the last job recorded in a state folder.
func Last(state string) (Job, bool) {
	var job Job
	b, err := os.ReadFile(Path(state))
	if err != nil || json.Unmarshal(b, &job) != nil || job.Kind == "" {
		return Job{}, false
	}
	return job, true
}

// Interrupted says whether the job ended before its last step without anyone choosing that it should, or was
// stopped early, and why, in words for the dashboard. A job still running in a live process is not interrupted.
func (job Job) Interrupted() (bool, string) {
	switch job.Status {
	case Stopped:
		return true, "it was stopped before it finished (Ctrl-C, the service stopping, or it ran out of time)"
	case Running:
	default:
		return false, ""
	}
	if id := bootID(); id != "" && job.BootID != "" && id != job.BootID {
		return true, "the machine restarted while it ran (a power cut or a reboot)"
	}
	if job.PID == os.Getpid() || alive(job.PID) {
		return false, ""
	}
	return true, "HEMB stopped while it ran (it crashed, was killed, or its service restarted)"
}

// LastStep is the last step the job got to, for "it stopped after ...".
func (job Job) LastStep() string {
	if len(job.Steps) == 0 {
		return ""
	}
	s := job.Steps[len(job.Steps)-1]
	return strings.TrimSpace(s.Component + ": " + s.Label)
}

// Describe is one line for a person: what the job was and when it started.
func (job Job) Describe() string {
	what := "the install"
	switch job.Kind {
	case Remove:
		what = "the removal of " + strings.Join(job.Apps, ", ")
	case Cluster:
		what = "making the guests on the Proxmox cluster"
	}
	from := "from the web page"
	if job.By == "terminal" {
		from = "in a terminal"
	}
	return fmt.Sprintf("%s %s, started %s", what, from, job.Started.Local().Format("Jan 2 15:04"))
}

// Dismiss marks an interrupted job as not to be finished, so it isn't offered again.
func Dismiss(state string) error {
	job, ok := Last(state)
	if !ok {
		return errors.New("no job to dismiss")
	}
	if in, _ := job.Interrupted(); !in {
		return errors.New("the last job wasn't interrupted")
	}
	j := &Journal{path: Path(state), job: job}
	j.job.Status = Dismissed
	return j.save()
}

// bootID is this boot's ID (Linux), "" elsewhere.
func bootID() string {
	b, err := os.ReadFile(bootIDFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// bootIDFile is replaceable in tests.
var bootIDFile = "/proc/sys/kernel/random/boot_id"
