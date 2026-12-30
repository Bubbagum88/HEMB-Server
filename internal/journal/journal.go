// Package journal keeps a record on the disk of the job that's changing this machine (an apply, a removal, making
// guests on a Proxmox cluster), written at its start, after each step and at its end. A job that is still marked
// running when nothing runs it any more was interrupted: the power went off, the machine restarted, HEMB crashed
// or was stopped. The dashboard and `hemb resume` find it here and offer to finish it; every step checks before it
// changes anything, so finishing is running the same job again.
package journal

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/events"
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
	ID      string     `json:"id,omitempty"`   // the job's name in HEMB's history (internal/events)
	Who     string     `json:"who,omitempty"`  // who started it, as the history says it
	Started time.Time  `json:"started"`
	Ended   *time.Time `json:"ended,omitempty"`
	PID     int        `json:"pid"`
	BootID  string     `json:"boot_id,omitempty"`
	Status  string     `json:"status"`
	Steps   []Step     `json:"steps,omitempty"`
	// Counts are all its steps by status (Steps keeps only the last ones).
	Counts map[string]int `json:"counts,omitempty"`
	// Noted: the history says already that this job was cut off.
	Noted bool `json:"noted,omitempty"`
}

// Path is the journal file in a state folder.
func Path(state string) string { return filepath.Join(state, "job.json") }

// Journal is a job being recorded. Its methods are safe from several goroutines, and do nothing on nil, so a
// caller that couldn't start one carries on without it.
type Journal struct {
	mu   sync.Mutex
	path string
	job  Job
	who  events.Who
}

// Start records a new job (replacing the last one) and returns it, also when the record can't be written: the history
// has its start and end then. by is "web" or "terminal"; who started it is for the history, which gets the job's ID.
func Start(state, kind string, apps, args []string, by string, who events.Who) (*Journal, error) {
	NoteCut(state)
	now := time.Now()
	who.Job = newID(now)
	j := &Journal{path: Path(state), who: who, job: Job{Kind: kind, Apps: apps, Args: args, By: by, ID: who.Job, Who: who.By,
		Started: now.UTC(), PID: os.Getpid(), BootID: bootID(), Status: Running}}
	text := j.job.what() + " started"
	if len(apps) > 0 && kind != Remove {
		text += ": " + strings.Join(apps, ", ")
	}
	events.Record(who, events.Event{Kind: events.Job, Level: "info", Text: text})
	return j, j.save()
}

// newID is a job's ID: when it started, and four random letters so two never share one.
func newID(t time.Time) string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	return t.Format("20060102-150405-") + hex.EncodeToString(b)
}

// Who is who the job is for, with its ID: what its steps are recorded under.
func (j *Journal) Who() events.Who {
	if j == nil {
		return events.Me
	}
	return j.who
}

// NoteCut writes in the history, once, that the last job was cut off by a power cut or a crash: such a job can't
// write its own end.
func NoteCut(state string) {
	job, ok := Last(state)
	if !ok || job.Status != Running || job.Noted {
		return
	}
	in, why := job.Interrupted()
	if !in {
		return
	}
	text := job.what() + " was cut off: " + why
	if s := job.LastStep(); s != "" {
		text += "; it got as far as " + s
	}
	events.Record(events.Who{By: "HEMB", Job: job.ID}, events.Event{Kind: events.Job, Level: "failed", Text: text})
	job.Noted = true
	_ = (&Journal{path: Path(state), job: job}).save()
}

// Step adds a step's outcome, here and in the history.
func (j *Journal) Step(s Step) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.job.Counts == nil {
		j.job.Counts = map[string]int{}
	}
	j.job.Counts[s.Status]++
	j.job.Steps = append(j.job.Steps, s)
	if n := len(j.job.Steps); n > keepSteps {
		j.job.Steps = append([]Step(nil), j.job.Steps[n-keepSteps:]...)
	}
	_ = j.saveLocked()
	text := s.Component + ": " + s.Label
	if s.Detail != "" {
		text += ": " + s.Detail
	}
	events.Record(j.who, events.Event{Kind: events.Step, Level: s.Status, Text: text})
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
	level, text := "done", j.job.what()+" finished"
	switch {
	case stopped:
		level, text = "needs-you", j.job.what()+" stopped before it finished"
	case j.job.Counts["failed"] > 0:
		level = "failed"
	case j.job.Counts["needs-you"] > 0:
		level = "needs-you"
	}
	text += fmt.Sprintf(" after %s: %d steps done", now.Sub(j.job.Started).Round(time.Second), j.job.Counts["done"])
	if n := j.job.Counts["failed"]; n > 0 {
		text += fmt.Sprintf(", %d failed", n)
	}
	if n := j.job.Counts["needs-you"]; n > 0 {
		text += fmt.Sprintf(", %d need you", n)
	}
	events.Record(j.who, events.Event{Kind: events.Job, Level: level, Text: text})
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
		return true, "it was stopped before it finished (the Stop button, Ctrl-C or the service stopping)"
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
	what := job.what()
	from := "from the web page"
	if job.By == "terminal" {
		from = "in a terminal"
	}
	return fmt.Sprintf("%s %s, started %s", what, from, job.Started.Local().Format("Jan 2 15:04"))
}

func (job Job) what() string {
	switch job.Kind {
	case Remove:
		return "the removal of " + strings.Join(job.Apps, ", ")
	case Cluster:
		return "making the guests on the Proxmox cluster"
	}
	return "the install"
}

// Dismiss marks an interrupted job as not to be finished, so it isn't offered again.
func Dismiss(state string, who events.Who) error {
	job, ok := Last(state)
	if !ok {
		return errors.New("no job to dismiss")
	}
	if in, _ := job.Interrupted(); !in {
		return errors.New("the last job wasn't interrupted")
	}
	j := &Journal{path: Path(state), job: job}
	j.job.Status = Dismissed
	j.who = who
	j.who.Job = job.ID
	events.Record(j.who, events.Event{Kind: events.Job, Level: "done", Text: "left unfinished: " + job.what()})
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
