package live

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func record() (func(Event), func() []Event) {
	var mu sync.Mutex
	var got []Event
	return func(e Event) { mu.Lock(); got = append(got, e); mu.Unlock() },
		func() []Event { mu.Lock(); defer mu.Unlock(); return append([]Event(nil), got...) }
}

func needSh(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
}

func TestCommandReportsLinesAsTheyCome(t *testing.T) {
	needSh(t)
	hear, got := record()
	ctx := With(context.Background(), hear)
	type res struct {
		out []byte
		err error
	}
	gate := filepath.Join(t.TempDir(), "go")
	done := make(chan res)
	go func() {
		out, err := Command(ctx, "sh", "-c", "echo one; while [ ! -e "+gate+" ]; do sleep 0.02; done; echo two >&2; printf three; exit 3")
		done <- res{out, err}
	}()
	for deadline := time.Now().Add(5 * time.Second); len(got()) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the first line didn't come while the command ran")
		}
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err == nil || string(r.out) != "one\ntwo\nthree" {
		t.Errorf("%q, %v", r.out, r.err)
	}
	var lines []string
	for _, e := range got() {
		lines = append(lines, e.Text)
	}
	if strings.Join(lines, ",") != "one,two,three" {
		t.Errorf("lines: %v", lines)
	}
}

// A stopped command takes what it started with it: docker compose runs in a second process that holds the output.
func TestCommandStopsWhatItStarted(t *testing.T) {
	needSh(t)
	ctx, cancel := context.WithCancel(context.Background())
	mark := filepath.Join(t.TempDir(), "still-running")
	hear, got := record()
	done := make(chan error)
	go func() {
		_, err := Command(With(ctx, hear), "sh", "-c", "(echo up; sleep 2; touch "+mark+") & wait")
		done <- err
	}()
	for len(got()) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	began := time.Now()
	cancel()
	if err := <-done; err == nil {
		t.Error("no error from a stopped command")
	}
	if d := time.Since(began); d > 1500*time.Millisecond {
		t.Errorf("took %s to stop", d)
	}
	time.Sleep(2200*time.Millisecond - time.Since(began))
	if _, err := os.Stat(mark); err == nil {
		t.Error("the second process carried on")
	}
}

func TestLimits(t *testing.T) {
	for _, c := range []struct {
		name  string
		l     Limits
		talk  bool
		quiet bool
		want  bool
	}{
		{"silent too long", Limits{Quiet: 60 * time.Millisecond}, false, true, true},
		{"slow but moving", Limits{Quiet: 200 * time.Millisecond}, true, false, false},
		{"moving forever", Limits{Quiet: 200 * time.Millisecond, Total: 150 * time.Millisecond}, true, false, true},
	} {
		ctx, end := Begin(context.Background(), "x", "step", "", c.l)
		for i := 0; i < 40 && ctx.Err() == nil; i++ {
			if c.talk {
				Say(ctx, "part")
			}
			time.Sleep(10 * time.Millisecond)
		}
		err := end()
		var le *LimitError
		if errors.As(err, &le) != c.want {
			t.Errorf("%s: %v", c.name, err)
		} else if c.want && le.Quiet != c.quiet {
			t.Errorf("%s: %+v", c.name, le)
		}
	}
	// a stop from outside isn't a limit
	out, cancel := context.WithCancel(context.Background())
	_, end := Begin(out, "x", "step", "", Limits{Quiet: time.Hour})
	cancel()
	if err := end(); err != nil {
		t.Errorf("stopped from outside: %v", err)
	}
}

func TestPullIsSummedUp(t *testing.T) {
	var p pull
	for _, l := range []string{"00bfd61f23e6 Pulling fs layer 0B", "a60f705b6f2b Pulling fs layer 0B", "00bfd61f23e6 Downloading 8.389MB",
		"a60f705b6f2b Downloading [==>   ]  2.5MB/30MB", "a60f705b6f2b Download complete 0B"} {
		if !p.add(l) {
			t.Errorf("not a download line: %s", l)
		}
	}
	if got := p.String(); got != "downloading: 1 of 2 parts done, about 11 MB so far" {
		t.Error(got)
	}
	p.add("00bfd61f23e6 Extracting 1B")
	p.add("a60f705b6f2b Pull complete 0B")
	if got := p.String(); got != "downloaded; unpacking, 1 of 2 parts done" {
		t.Error(got)
	}
	for _, l := range []string{"Image python:3.12-slim Pulling", "Container hemb-jellyfin-1 Started"} {
		if p.add(l) {
			t.Errorf("a download line? %s", l)
		}
	}
}

func TestView(t *testing.T) {
	var v View
	if v.Now() != nil {
		t.Error("nothing runs yet")
	}
	ctx, end := Begin(With(context.Background(), v.Hear), "jellyfin", "install step 1 (install)", "downloading and starting it", Limits{Quiet: time.Minute})
	Say(ctx, "half")
	for i := 0; i < keepLines+5; i++ {
		Send(ctx, Event{Kind: Line, Text: strings.Repeat("x", i)})
	}
	n := v.Now()
	if n == nil || n.Component != "jellyfin" || n.Note != "half" || n.QuietSec != 60 || len(n.Lines) != keepLines || len(n.Lines[keepLines-1]) != keepLines+4 {
		t.Fatalf("%+v", n)
	}
	_ = end()
	if v.Now() != nil {
		t.Error("shown after its end")
	}
}

func TestSpan(t *testing.T) {
	for d, want := range map[time.Duration]string{45 * time.Second: "45 s", 72 * time.Second: "1 min 12 s", 15 * time.Minute: "15 min", 65 * time.Minute: "1 h 5 min", 6 * time.Hour: "6 h"} {
		if got := Span(d); got != want {
			t.Errorf("%s: %q", d, got)
		}
	}
}
