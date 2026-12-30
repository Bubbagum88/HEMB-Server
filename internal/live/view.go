package live

import (
	"sync"
	"time"
)

// keepLines is how many of the last lines a View keeps.
const keepLines = 40

// View is the running step as a person sees it, built from events.
type View struct {
	mu    sync.Mutex
	on    bool
	ev    Event
	began time.Time
	heard time.Time
	note  string
	lines []string
}

// Now is a View's snapshot. Times are in seconds, so a page with another clock shows them right.
type Now struct {
	Component  string   `json:"component"`
	Label      string   `json:"label"`
	Doing      string   `json:"doing,omitempty"`
	ElapsedSec int      `json:"elapsed_sec"`
	SilentSec  int      `json:"silent_sec"`          // since it last reported anything
	QuietSec   int      `json:"quiet_sec,omitempty"` // silent this long, HEMB ends it
	TotalSec   int      `json:"total_sec,omitempty"` // running this long, HEMB ends it
	Note       string   `json:"note,omitempty"`
	Lines      []string `json:"lines"`
}

// Hear takes an event in.
func (v *View) Hear(e Event) {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := time.Now()
	switch e.Kind {
	case Start:
		v.on, v.ev, v.began, v.heard, v.note, v.lines = true, e, now, now, "", nil
	case Line:
		v.heard = now
		v.lines = append(v.lines, e.Text)
		if n := len(v.lines); n > keepLines {
			v.lines = append([]string(nil), v.lines[n-keepLines:]...)
		}
	case Note:
		v.heard, v.note = now, e.Text
	case End:
		v.on = false
	}
}

// Now is the running step, or nil between steps.
func (v *View) Now() *Now {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.on {
		return nil
	}
	return &Now{Component: v.ev.Component, Label: v.ev.Label, Doing: v.ev.Doing,
		ElapsedSec: int(time.Since(v.began).Seconds()), SilentSec: int(time.Since(v.heard).Seconds()),
		QuietSec: v.ev.QuietSec, TotalSec: v.ev.TotalSec, Note: v.note, Lines: append([]string{}, v.lines...)}
}
