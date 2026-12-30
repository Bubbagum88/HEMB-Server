package main

import (
	"context"
	"fmt"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/live"
)

// showLive prints what a long step is doing while it runs (a download's progress, silence and when HEMB ends it):
// nothing for the first ten seconds of a step, then a line every fifteen, so a terminal or a log stays readable.
// Run the job with the returned context, and call stop at its end.
func showLive(ctx context.Context) (_ context.Context, stop func()) {
	v := &live.View{}
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		var last time.Time
		for {
			select {
			case <-done:
				return
			case <-t.C:
			}
			if n := v.Now(); n != nil && n.ElapsedSec >= 10 && time.Since(last) >= 15*time.Second {
				last = time.Now()
				fmt.Println(liveLine(n))
			}
		}
	}()
	return live.With(ctx, v.Hear), func() { close(done) }
}

func liveLine(n *live.Now) string {
	secs := func(s int) string { return live.Span(time.Duration(s) * time.Second) }
	what := n.Doing
	if what == "" {
		what = n.Label
	}
	s := fmt.Sprintf("...        %s: %s, %s so far", n.Component, what, secs(n.ElapsedSec))
	if n.SilentSec >= 120 && n.QuietSec > 0 {
		return s + fmt.Sprintf("; nothing new for %s (HEMB ends it at %s)", secs(n.SilentSec), secs(n.QuietSec))
	}
	if n.Note != "" {
		return s + "; " + n.Note
	}
	if len(n.Lines) > 0 {
		return s + "; " + n.Lines[len(n.Lines)-1]
	}
	return s
}
