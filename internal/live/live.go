// Package live is what a running job is doing right now: which step, for how long, and what the commands it runs
// are printing. It travels in the context, so a step, a command deep inside it and an agent on another machine all
// report to whoever started the job (the web page, a terminal). It also bounds steps: one that stops making
// progress is ended and says so, instead of holding up everything after it.
package live

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Kinds of event.
const (
	Start = "start" // a step began
	Line  = "line"  // a line a command printed
	Note  = "note"  // how far the step is; the newest replaces the one before
	End   = "end"   // the step ended (its outcome comes separately)
)

// Event is one thing that happened in a running step.
type Event struct {
	Kind      string `json:"kind"`
	Component string `json:"component,omitempty"`
	Label     string `json:"label,omitempty"` // the step's label, as in its result
	Doing     string `json:"doing,omitempty"` // the step in words: "downloading and starting it"
	Text      string `json:"text,omitempty"`  // line and note
	QuietSec  int    `json:"quiet_sec,omitempty"`
	TotalSec  int    `json:"total_sec,omitempty"`
}

// Limits bound a step. Quiet ends it when it reports nothing for that long; Total ends it whatever it reports.
// Zero: no limit.
type Limits struct{ Quiet, Total time.Duration }

// LimitError is why a step was ended.
type LimitError struct {
	After time.Duration
	Quiet bool   // nothing new for After (false: the whole step took longer than After)
	Last  string // the last thing it said
}

func (e *LimitError) Error() string {
	s := "stopped by HEMB: not finished after " + Span(e.After)
	if e.Quiet {
		s = "stopped by HEMB: no progress for " + Span(e.After)
	}
	if e.Last != "" {
		s += " (the last thing it said: " + e.Last + ")"
	}
	return s
}

type reportKey struct{}
type watchKey struct{}

// With makes fn hear the events of everything run with the returned context. fn may be called from several
// goroutines at once.
func With(ctx context.Context, fn func(Event)) context.Context {
	return context.WithValue(ctx, reportKey{}, fn)
}

// Map changes events on their way to whoever listens (a machine's name in front of the label, a password taken
// out of a line).
func Map(ctx context.Context, change func(Event) Event) context.Context {
	next, _ := ctx.Value(reportKey{}).(func(Event))
	if next == nil {
		return ctx
	}
	return With(ctx, func(e Event) { next(change(e)) })
}

// Send passes an event on (one that came from an agent, or a line). It counts as progress for the step it is in.
func Send(ctx context.Context, e Event) {
	touch(ctx, e.Text)
	if fn, _ := ctx.Value(reportKey{}).(func(Event)); fn != nil {
		fn(e)
	}
}

// Say reports how far the running step is.
func Say(ctx context.Context, note string) { Send(ctx, Event{Kind: Note, Text: note}) }

// watch is a running step's clock.
type watch struct {
	mu   sync.Mutex
	last time.Time
	said string
}

func touch(ctx context.Context, said string) {
	w, _ := ctx.Value(watchKey{}).(*watch)
	if w == nil {
		return
	}
	w.mu.Lock()
	w.last = time.Now()
	if said != "" {
		w.said = said
	}
	w.mu.Unlock()
}

// Begin reports that a step started and holds it to its limits: run the step with the returned context, then call
// end. end returns a *LimitError when the step was ended by a limit, and nil otherwise.
func Begin(ctx context.Context, component, label, doing string, l Limits) (_ context.Context, end func() error) {
	Send(ctx, Event{Kind: Start, Component: component, Label: label, Doing: doing,
		QuietSec: int(l.Quiet.Seconds()), TotalSec: int(l.Total.Seconds())})
	began := time.Now()
	w := &watch{last: began}
	sctx, cancel := context.WithCancelCause(context.WithValue(ctx, watchKey{}, w))
	done := make(chan struct{})
	if l.Quiet > 0 || l.Total > 0 {
		go func() {
			for {
				w.mu.Lock()
				last, said := w.last, w.said
				w.mu.Unlock()
				now := time.Now()
				next := time.Duration(1<<63 - 1)
				if l.Total > 0 {
					left := l.Total - now.Sub(began)
					if left <= 0 {
						cancel(&LimitError{After: l.Total, Last: said})
						return
					}
					next = left
				}
				if l.Quiet > 0 {
					left := l.Quiet - now.Sub(last)
					if left <= 0 {
						cancel(&LimitError{After: l.Quiet, Quiet: true, Last: said})
						return
					}
					next = min(next, left)
				}
				t := time.NewTimer(next)
				select {
				case <-done:
					t.Stop()
					return
				case <-sctx.Done():
					t.Stop()
					return
				case <-t.C:
				}
			}
		}()
	}
	return sctx, func() error {
		close(done)
		cause := context.Cause(sctx)
		cancel(nil)
		Send(ctx, Event{Kind: End, Component: component, Label: label})
		if le, ok := cause.(*LimitError); ok {
			return le
		}
		return nil
	}
}

// Span writes a length of time for a person: "45 s", "12 min", "1 h 5 min".
func Span(d time.Duration) string {
	s := int(d.Round(time.Second).Seconds())
	switch {
	case s < 60:
		return fmt.Sprintf("%d s", s)
	case s < 3600:
		if s%60 != 0 && s < 600 {
			return fmt.Sprintf("%d min %d s", s/60, s%60)
		}
		return fmt.Sprintf("%d min", s/60)
	case s%3600 >= 60:
		return fmt.Sprintf("%d h %d min", s/3600, s%3600/60)
	}
	return fmt.Sprintf("%d h", s/3600)
}
