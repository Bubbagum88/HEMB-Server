package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// network is the way between the controller and the agent, which can be cut and mended.
type network struct {
	ln    net.Listener
	to    string
	mu    sync.Mutex
	conns []net.Conn
	down  bool
}

func between(t *testing.T, c *Client) *network {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	n := &network{ln: ln, to: c.Addr}
	c.Addr, c.reconnect = ln.Addr().String(), 10*time.Second
	t.Cleanup(func() { ln.Close(); n.cut(true) })
	go func() {
		for {
			a, err := ln.Accept()
			if err != nil {
				return
			}
			b, err := net.Dial("tcp", n.to)
			n.mu.Lock()
			if err != nil || n.down {
				a.Close()
				if b != nil {
					b.Close()
				}
			} else {
				n.conns = append(n.conns, a, b)
				go func() { _, _ = io.Copy(a, b); a.Close() }()
				go func() { _, _ = io.Copy(b, a); b.Close() }()
			}
			n.mu.Unlock()
		}
	}()
	return n
}

// cut drops every connection; stay: and lets none through until mend.
func (n *network) cut(stay bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.down = stay
	for _, c := range n.conns {
		c.Close()
	}
	n.conns = nil
}

func (n *network) mend() { n.mu.Lock(); n.down = false; n.mu.Unlock() }

func step(i int) Step {
	return Step{Component: "jellyfin", Label: fmt.Sprintf("step %d", i), Outcome: verbs.Outcome{Status: verbs.Done}}
}

func labels(steps []Step) string {
	var out []string
	for _, s := range steps {
		out = append(out, strings.TrimPrefix(s.Label, "step "))
	}
	return strings.Join(out, " ")
}

// The connection drops twice in the middle of an install, once for a while: the install goes on meanwhile, runs
// once, and the controller hears every step exactly once, and the app's secrets at the end.
func TestInstallSurvivesADroppedConnection(t *testing.T) {
	s := newServer(t)
	var runs atomic.Int32
	reached := make(chan int)
	s.Install = func(ctx context.Context, _ config.Config, _ string, _ bool, progress func(Step)) (map[string]string, error) {
		runs.Add(1)
		for i := 1; i <= 6; i++ {
			progress(step(i))
			select {
			case reached <- i:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return map[string]string{"api_key": "k"}, nil
	}
	c := pairedClient(t, s)
	n := between(t, c)
	go func() {
		<-reached
		<-reached
		n.cut(false)
		<-reached
		n.cut(true)
		<-reached // steps 4 and 5 are done while nobody can hear it
		<-reached
		n.mend()
		<-reached
	}()
	var got []Step
	saved, err := c.Install(ctx(t), installReq(), func(st Step) { got = append(got, st) })
	if err != nil || saved["api_key"] != "k" || labels(got) != "1 2 3 4 5 6" || runs.Load() != 1 {
		t.Fatalf("%v %v, steps %q, %d runs", err, saved, labels(got), runs.Load())
	}
}

// HEMB itself was restarted while the agent worked. Finishing the job asks for the same app again: that joins the
// install that still runs. Another app is refused as before.
func TestAskingAgainJoinsTheRunningInstall(t *testing.T) {
	s := newServer(t)
	var runs atomic.Int32
	begun, finish := make(chan struct{}), make(chan struct{})
	s.Install = func(_ context.Context, _ config.Config, _ string, _ bool, progress func(Step)) (map[string]string, error) {
		runs.Add(1)
		progress(step(1))
		close(begun)
		<-finish
		progress(step(2))
		return nil, nil
	}
	c := pairedClient(t, s)
	n := between(t, c)
	c.reconnect = 50 * time.Millisecond // the old HEMB is gone: it doesn't ask again
	first := make(chan error, 1)
	go func() { _, err := c.Install(ctx(t), installReq(), nil); first <- err }()
	<-begun
	n.cut(true)
	if err := <-first; err == nil {
		t.Fatal("the first should have given up")
	} else if to, ok := err.(interface{ Timeout() bool }); !ok || !to.Timeout() {
		t.Fatalf("given up on a machine that's away: %v", err)
	}
	n.mend()

	other := installReq()
	other.ID = "mealie"
	other.Config.Components[0].ID = "mealie"
	if _, err := c.Install(ctx(t), other, nil); err == nil || !strings.Contains(err.Error(), "already installing") {
		t.Fatalf("another app meanwhile: %v", err)
	}
	var got []Step
	done := make(chan error, 1)
	heard := make(chan struct{}, 2)
	go func() {
		_, err := c.Install(ctx(t), installReq(), func(st Step) { got = append(got, st); heard <- struct{}{} })
		done <- err
	}()
	<-heard
	close(finish)
	if err := <-done; err != nil || labels(got) != "1 2" || runs.Load() != 1 {
		t.Fatalf("%v, steps %q, %d runs", err, labels(got), runs.Load())
	}
}

// Stop pressed while the connection is gone: the person is told the machine didn't hear it.
func TestStopThatCantBeDelivered(t *testing.T) {
	s := newServer(t)
	begun, finish := make(chan struct{}), make(chan struct{})
	defer close(finish)
	s.Install = func(context.Context, config.Config, string, bool, func(Step)) (map[string]string, error) {
		close(begun)
		<-finish
		return nil, nil
	}
	c := pairedClient(t, s)
	n := between(t, c)
	cctx, cancel := context.WithCancel(ctx(t))
	go func() { <-begun; n.cut(true); time.Sleep(100 * time.Millisecond); cancel() }()
	if _, err := c.Install(cctx, installReq(), nil); !errors.Is(err, ErrStopNotHeard) {
		t.Fatalf("%v", err)
	}
}

// Only the controller a job belongs to can stop it or hear it.
func TestJobsBelongToTheirController(t *testing.T) {
	s := newServer(t)
	begun, finish := make(chan struct{}), make(chan struct{})
	s.Install = func(ctx context.Context, _ config.Config, _ string, _ bool, _ func(Step)) (map[string]string, error) {
		close(begun)
		<-finish
		return map[string]string{"api_key": "k"}, ctx.Err()
	}
	c, other := pairedClient(t, s), pairedClient(t, s)
	req := installReq()
	req.Job = "j1"
	done := make(chan error, 1)
	go func() { _, err := c.follow(ctx(t), "/v1/install", "j1", req, "install", nil); done <- err }()
	<-begun
	if err := other.stop(ctx(t), "j1"); err != nil {
		t.Fatalf("answered like one that isn't there: %v", err)
	}
	if saved, err := other.follow(ctx(t), "/v1/install", "j1", req, "install", nil); err == nil || saved != nil {
		t.Fatalf("another controller heard it: %v", saved)
	}
	close(finish)
	if err := <-done; err != nil {
		t.Fatalf("stopped by another controller: %v", err)
	}
}

// A crash in an app's steps is that install's failure, not the agent's end; the next install runs.
func TestACrashIsOneFailedInstall(t *testing.T) {
	s := newServer(t)
	crash := true
	s.Install = func(context.Context, config.Config, string, bool, func(Step)) (map[string]string, error) {
		if crash {
			crash = false
			panic("oops")
		}
		return nil, nil
	}
	c := pairedClient(t, s)
	if _, err := c.Install(ctx(t), installReq(), nil); err == nil || !strings.Contains(err.Error(), "hit a bug") {
		t.Fatalf("%v", err)
	}
	if _, err := c.Install(ctx(t), installReq(), nil); err != nil {
		t.Fatalf("the next one: %v", err)
	}
}

// Live lines to a slow or dead connection are dropped rather than piled up; steps never are.
func TestSlowFollowerKeepsSteps(t *testing.T) {
	j := &job{}
	f := j.follow(0)
	for range 5 * liveQueue {
		j.send(installLine{Live: &live.Event{Kind: live.Line, Text: "x"}})
	}
	st := step(1)
	j.send(installLine{Step: &st})
	q := j.take(f)
	if len(q) > liveQueue+5 || q[len(q)-1].Step == nil {
		t.Fatalf("%d lines waiting", len(q))
	}
}

// The agent's machine restarts in the middle: the install begins again there, and a second drop after that still
// misses no step of the new run.
func TestInstallBeginsAgainAfterTheMachineRestarted(t *testing.T) {
	s := newServer(t)
	var runs atomic.Int32
	at := make(chan int)
	s.Install = func(ctx context.Context, _ config.Config, _ string, _ bool, progress func(Step)) (map[string]string, error) {
		run := int(runs.Add(1))
		for i := 1; i <= 4; i++ {
			progress(step(10*run + i))
			select {
			case at <- i:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return nil, nil
	}
	c := pairedClient(t, s)
	n := between(t, c)
	heard := make(chan string, 20)
	wait := func(want string) {
		for l := range heard {
			if l == want {
				return
			}
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.Install(ctx(t), installReq(), func(st Step) { heard <- st.Label })
		done <- err
	}()
	<-at
	<-at
	wait("step 13")
	n.cut(true)
	s.mu.Lock() // a restart: what ran is gone, and so is the memory of it
	for id, j := range s.jobs {
		j.cancel()
		delete(s.jobs, id)
	}
	s.mu.Unlock()
	for !s.install.TryLock() { // until the old one has let go
		time.Sleep(time.Millisecond)
	}
	s.install.Unlock()
	n.mend()
	<-at
	wait("step 21")
	n.cut(false)
	<-at
	<-at
	<-at
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	close(heard)
	var rest []string
	for l := range heard {
		rest = append(rest, l)
	}
	if got := strings.Join(rest, ","); got != "step 22,step 23,step 24" || runs.Load() != 2 {
		t.Fatalf("after the second drop: %s (%d runs)", got, runs.Load())
	}
}

// A controller that connects in the middle of a step hears which step it is and what it's doing now.
func TestJoiningInTheMiddleOfAStep(t *testing.T) {
	j := &job{}
	j.send(installLine{Live: &live.Event{Kind: live.Start, Text: "starting"}})
	j.send(installLine{Live: &live.Event{Kind: live.Line, Text: "1 of 3"}})
	j.send(installLine{Live: &live.Event{Kind: live.Line, Text: "2 of 3"}})
	q := j.take(j.follow(0))
	if len(q) != 3 || !q[0].Beat || q[1].Live.Text != "starting" || q[2].Live.Text != "2 of 3" {
		t.Fatalf("%+v", q)
	}
	j.send(installLine{Live: &live.Event{Kind: live.End}})
	if q := j.take(j.follow(0)); len(q) != 1 {
		t.Fatalf("between steps: %+v", q)
	}
}
