// Package events is HEMB's record of what it did and found, kept beside its state as one JSON object per line:
//
//   - history.jsonl: every change, with who made it, which job it was part of, and what it was before and after.
//     Passwords and keys are never in it, only that one was changed.
//   - events.jsonl: what the timed checks saw (a connection broke, or works again).
//
// They are separate files so that a connection that keeps dropping can't push the changes out. Every HEMB process
// (the page, a terminal command, an agent) appends to the same files, so the page shows the terminal's changes too.
package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Kinds of entry. "" is something a check saw.
const (
	Setting = "setting" // the setup, an option, a saved password
	Job     = "job"     // an install, removal or other job started, ended, was stopped or cut off
	Step    = "step"    // one step of a job
	Access  = "access"  // signing in, the page's login, showing a password
)

type Event struct {
	Time    time.Time `json:"time"`
	Level   string    `json:"level"` // done, needs-you, failed, info, ok, broken
	Text    string    `json:"text"`
	Kind    string    `json:"kind,omitempty"`
	By      string    `json:"by,omitempty"`   // who: "isaac (web page)", "isaac (terminal: hemb add)", "HEMB"
	From    string    `json:"from,omitempty"` // the address the request came from
	Job     string    `json:"job,omitempty"`
	Changes []Change  `json:"changes,omitempty"`
}

// Change is one setting before and after. An empty Old was not set before; an empty New is not set any more.
type Change struct {
	What string `json:"what"`
	Old  string `json:"old,omitempty"`
	New  string `json:"new,omitempty"`
}

// Who is behind a change, and the job it belongs to.
type Who struct{ By, From, Job string }

// Me is who changes things in this process when a change doesn't say: the person at the terminal, or HEMB itself
// for the page's timed work. Set once at the start.
var Me = Who{By: "HEMB"}

type whoKey struct{}

// With says who the work done with ctx is for.
func With(ctx context.Context, w Who) context.Context { return context.WithValue(ctx, whoKey{}, w) }

// From is who the work done with ctx is for.
func From(ctx context.Context) Who {
	if w, ok := ctx.Value(whoKey{}).(Who); ok {
		return w
	}
	return Me
}

// file is where the checks' events go; the history is history.jsonl beside it. Empty: memory only.
var file string

// KeepIn says where the events are kept; until then, and with "", they're in memory only. The hemb command calls it
// with this HEMB's state folder.
func KeepIn(path string) {
	mu.Lock()
	defer mu.Unlock()
	file = path
}

func historyFile() string {
	if file == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(file), "history.jsonl")
}

// Each file is rotated when it passes its size, keeping older ones (events.jsonl.1 is the newest), so a small SD
// card never fills up. The history's limit is far beyond what a home makes in years (about 40 MB).
var (
	MaxBytes       int64 = 1 << 20
	Backups              = 3
	HistoryBytes   int64 = 2 << 20
	HistoryBackups       = 19
)

const keep = 300

var (
	mu      sync.Mutex // one writer at a time inside this process, so a rotation doesn't lose a line
	ring    []Event    // the newest, for when there is no file
	unsaved []Event    // couldn't be written yet: written before the next one that can be
	problem string
)

// Add records something this process did or saw by itself.
func Add(level, text string) { Record(Me, Event{Level: level, Text: text}) }

// Log records a change made for whoever ctx says.
func Log(ctx context.Context, kind, level, text string) {
	Record(From(ctx), Event{Kind: kind, Level: level, Text: text})
}

// Record appends an event made by w.
func Record(w Who, e Event) {
	e.Time, e.Text = time.Now(), Clean(e.Text)
	if e.Kind != "" || w != Me {
		e.By, e.From, e.Job = w.By, w.From, w.Job
	}
	mu.Lock()
	defer mu.Unlock()
	if file == "" {
		if ring = append(ring, e); len(ring) > keep {
			ring = ring[len(ring)-keep:]
		}
		return
	}
	unsaved = append(unsaved, e)
	for len(unsaved) > 0 {
		if err := write(unsaved[0]); err != nil {
			if problem == "" {
				log.Printf("HEMB can't write its history: %v", err)
			}
			problem = err.Error()
			if len(unsaved) > keep {
				unsaved = unsaved[len(unsaved)-keep:]
			}
			return
		}
		unsaved = unsaved[1:]
	}
	problem = ""
}

// Stamp differs after anything was recorded, by any HEMB process.
func Stamp() string {
	mu.Lock()
	defer mu.Unlock()
	out := fmt.Sprint(len(ring), len(unsaved), problem)
	if n := len(ring); n > 0 {
		out += ring[n-1].Time.String()
	}
	if file != "" {
		for _, p := range []string{file, historyFile()} {
			if st, err := os.Stat(p); err == nil {
				out += fmt.Sprintf(" %d.%d", st.Size(), st.ModTime().UnixNano())
			}
		}
	}
	return out
}

// Problem is why the history can't be written now, "" when it can. The entries wait in memory meanwhile.
func Problem() string {
	mu.Lock()
	defer mu.Unlock()
	return problem
}

func write(e Event) error {
	path, limit, backups := file, MaxBytes, Backups
	if e.Kind != "" {
		path, limit, backups = historyFile(), HistoryBytes, HistoryBackups
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line := append(b, '\n')
	if n := st.Size(); n > 0 { // a power cut left half a line: don't glue this one to it
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, n-1); err == nil && last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	if _, err := f.Write(line); err != nil {
		return err
	}
	if e.Kind != "" && e.Kind != Step { // a job's many steps go out with its end
		if err := f.Sync(); err != nil {
			return err
		}
	}
	// another process may have rotated it since: only the file at the path counts
	if now, err := os.Stat(path); err == nil && now.Size() > limit && os.SameFile(now, st) {
		f.Close()
		if rotate(path, backups) && e.Kind != "" {
			return write(Event{Time: time.Now(), Level: "info", Kind: Setting, By: Me.By,
				Text: fmt.Sprintf("the oldest part of the history was deleted to save space (HEMB keeps about %d MB)", limit*int64(backups+1)>>20)})
		}
	}
	return nil
}

// rotate moves events.jsonl to .1, .1 to .2 and so on, dropping the oldest (dropped: there was one).
func rotate(path string, backups int) (dropped bool) {
	dropped = os.Remove(fmt.Sprintf("%s.%d", path, backups)) == nil
	for i := backups - 1; i >= 1; i-- {
		_ = os.Rename(fmt.Sprintf("%s.%d", path, i), fmt.Sprintf("%s.%d", path, i+1))
	}
	if backups > 0 {
		_ = os.Rename(path, path+".1")
	} else {
		_ = os.Remove(path)
	}
	return dropped
}

// Recent returns the newest events first.
func Recent(n int) []Event {
	out, _, _ := Find(Query{Limit: n})
	return out
}

var (
	urlLogin = regexp.MustCompile(`(://)[^/\s@"']+@`)
	keyValue = regexp.MustCompile(`(?i)\b((?:[a-z0-9]+[_-])*(?:password|passwd|pass|token|secret|api[_-]?key|apikey))(["']\s*:\s*|["']?\s*=\s*)("[^"]*"|'[^']*'|[^\s,;&"']+)`)
	bearer   = regexp.MustCompile(`(?i)\b(bearer )[a-z0-9._~+/=-]{8,}`)
)

// Clean takes logins out of a text: user:password@ in addresses, password=..., "api_key": "..." (another program's
// error message may quote one).
func Clean(s string) string {
	s = urlLogin.ReplaceAllString(s, "${1}(hidden)@")
	s = keyValue.ReplaceAllString(s, "${1}${2}(hidden)")
	return bearer.ReplaceAllString(s, "${1}(hidden)")
}

// missing: that file was never made, or was rotated away.
func missing(err error) bool { return errors.Is(err, os.ErrNotExist) }

// InHome is the value of an app's own entry in a change: the app is in this home.
const InHome = "in this home"

// Settings records a change to the setup made by w: which settings, before and after, or that a secret was saved.
func Settings(w Who, changes []Change, secret string) {
	e := Event{Kind: Setting, Level: "done", Changes: changes, Text: "saved a new secret for " + secret}
	if secret == "" {
		e.Text = summary(changes)
	}
	Record(w, e)
}

// summary says changes in one line: the apps that came and went, then the other settings.
func summary(changes []Change) string {
	var added, gone, other, apps []string
	for _, c := range changes {
		switch {
		case c.Old == "" && c.New == InHome:
			added, apps = append(added, c.What), append(apps, c.What+".")
		case c.Old == InHome && c.New == "":
			gone, apps = append(gone, c.What), append(apps, c.What+".")
		}
	}
	for _, c := range changes {
		if c.Old != InHome && c.New != InHome && !slices.ContainsFunc(apps, func(a string) bool { return strings.HasPrefix(c.What, a) }) {
			other = append(other, c.What)
		}
	}
	var parts []string
	if len(added) > 0 {
		parts = append(parts, "added "+strings.Join(added, ", "))
	}
	if len(gone) > 0 {
		parts = append(parts, "took "+strings.Join(gone, ", ")+" out of this home")
	}
	switch n := len(other); {
	case n > 3:
		parts = append(parts, fmt.Sprintf("changed %d settings", n))
	case n > 0:
		parts = append(parts, "changed "+strings.Join(other, ", "))
	}
	return strings.Join(parts, "; ")
}
