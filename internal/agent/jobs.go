package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptrace"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/changelock"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/live"
)

// An install or a removal is a job of the agent's, not of the connection that asked for it. When the connection drops
// (Wi-Fi, a router restarting, HEMB itself restarting), the job goes on, and the controller asks again with the same
// job name and the number of steps it has heard: it gets the ones it missed, then follows the rest. Only a stop that
// is asked for (/v1/jobs/stop) ends a job early.

const (
	// beatEvery is how often a streamed answer says the agent is still there.
	beatEvery = 10 * time.Second
	// jobKept is how long an ended job's answer is kept (in memory only) for a controller that was cut off.
	jobKept = time.Hour
	// writeLimit ends an answer nobody reads any more: a connection that died without saying so.
	writeLimit = time.Minute
	// liveQueue is how many lines of live progress wait for a slow connection; steps always wait.
	liveQueue = 500
)

type job struct {
	key    string // who asked for what: the same request again is the same job
	owner  string
	cancel context.CancelFunc

	mu        sync.Mutex
	lines     []installLine // the steps, then the end
	now       []installLine // the running step's start and latest line, for a controller that connects in its middle
	ended     time.Time
	followers map[*follower]bool
}

// follower is one connection hearing a job.
type follower struct {
	queue []installLine
	wake  chan struct{} // holds one: there is something in the queue
}

// send adds a line for every connection that follows. It never waits for them.
func (j *job) send(l installLine) {
	j.mu.Lock()
	defer j.mu.Unlock()
	switch {
	case l.Live != nil && l.Live.Kind == live.Start:
		j.now = []installLine{l}
	case l.Live != nil && l.Live.Kind == live.End:
		j.now = nil
	case l.Live != nil && len(j.now) > 0:
		j.now = []installLine{j.now[0], l}
	case l.Live == nil:
		j.lines = append(j.lines, l)
		if l.Step == nil {
			j.ended = time.Now()
		}
	}
	for f := range j.followers {
		if l.Live != nil && len(f.queue) > liveQueue {
			continue
		}
		f.queue = append(f.queue, l)
		select {
		case f.wake <- struct{}{}:
		default:
		}
	}
}

// follow starts hearing a job, leaving out the first steps (heard already).
func (j *job) follow(heard int) *follower {
	f := &follower{wake: make(chan struct{}, 1)}
	j.mu.Lock()
	defer j.mu.Unlock()
	heard = min(max(heard, 0), len(j.lines))
	f.queue = append(f.queue, installLine{Beat: true, From: &heard})
	f.queue = append(f.queue, j.lines[heard:]...)
	f.queue = append(f.queue, j.now...)
	if j.followers == nil {
		j.followers = map[*follower]bool{}
	}
	j.followers[f] = true
	f.wake <- struct{}{}
	return f
}

func (j *job) leave(f *follower) {
	j.mu.Lock()
	delete(j.followers, f)
	j.mu.Unlock()
}

func (j *job) take(f *follower) []installLine {
	j.mu.Lock()
	defer j.mu.Unlock()
	q := f.queue
	f.queue = nil
	return q
}

// jobRequest is what a controller asked for.
type jobRequest struct {
	id      string // the job's name, made by the controller; "": the job lives as long as this connection
	history string // the controller's own job it is part of (its history's ID)
	what    string // for whoever finds the machine busy: "installing jellyfin"
	request any    // the request without its names, to recognise it when it's asked again
	dry     bool
}

// runJob starts the job and streams it, or goes on streaming it when it runs or ended already. prepare runs before
// the answer starts, so its error is an ordinary refusal; the function it returns does the work.
func (s *Server) runJob(w http.ResponseWriter, r *http.Request, req jobRequest,
	prepare func(ctx context.Context) (func(ctx context.Context, send func(installLine)) (map[string]string, error), error)) {
	heard, _ := strconv.Atoi(r.URL.Query().Get("heard"))
	owner := bearerSum(r)
	body, _ := json.Marshal(req.request)
	sum := sha256.Sum256(append([]byte(owner+" "+req.what+" "), body...))
	key := hex.EncodeToString(sum[:])

	s.mu.Lock()
	if j := s.jobs[req.id]; j != nil && req.id != "" && j.owner == owner {
		s.mu.Unlock()
		s.stream(w, r, j, j.follow(heard))
		return
	}
	if !s.install.TryLock() {
		for _, j := range s.jobs {
			j.mu.Lock()
			same := j.key == key && j.ended.IsZero()
			j.mu.Unlock()
			if same { // HEMB was restarted and asks again for what still runs: its new name for it
				if req.id != "" {
					s.jobs[req.id] = j
				}
				s.mu.Unlock()
				s.stream(w, r, j, j.follow(0))
				return
			}
		}
		s.mu.Unlock()
		http.Error(w, "this machine is already installing something: try again when it's done", http.StatusConflict)
		return
	}
	s.mu.Unlock()

	var change *changelock.Lock
	unlock := sync.OnceFunc(func() { change.Release(); s.install.Unlock() })
	if !req.dry {
		var err error
		if change, err = s.lock(req.what); err != nil {
			unlock()
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
	}
	who := events.From(r.Context())
	who.Job = req.history
	base := s.base
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithCancel(events.With(base, who))
	run, err := prepare(ctx)
	if err != nil {
		cancel()
		unlock()
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	j := &job{key: key, owner: owner, cancel: cancel}
	s.keep(req.id, j)
	if !req.dry {
		events.Log(ctx, events.Job, "info", req.what+" started")
	}
	f := j.follow(0) // before the work starts, so nothing is missed
	go func() {
		defer cancel()
		defer unlock()
		end := installLine{}
		saved, err := func() (saved map[string]string, err error) {
			defer func() { // a bug in one app's steps mustn't take the agent down
				if v := recover(); v != nil {
					log.Printf("%s crashed: %v\n%s", req.what, v, debug.Stack())
					err = fmt.Errorf("the agent hit a bug: %v (details in its log; please report it)", v)
				}
			}()
			return run(live.With(ctx, func(e live.Event) { j.send(installLine{Live: &e}) }), j.send)
		}()
		level, text := "done", req.what+" ended"
		if err != nil {
			end.Error, level, text = err.Error(), "failed", req.what+" failed: "+err.Error()
		} else {
			end.Done, end.Saved = true, saved
		}
		if !req.dry {
			events.Log(ctx, events.Job, level, text)
		}
		unlock() // before the last line: the controller may ask for the next app as soon as it reads it
		j.send(end)
	}()
	if req.id == "" {
		defer cancel()
	}
	s.stream(w, r, j, f)
}

// keep remembers a job under its name, and forgets the ones that ended long ago.
func (s *Server) keep(id string, j *job) {
	if id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, old := range s.jobs {
		old.mu.Lock()
		gone := !old.ended.IsZero() && time.Since(old.ended) > jobKept
		old.mu.Unlock()
		if gone {
			delete(s.jobs, k)
		}
	}
	if s.jobs == nil {
		s.jobs = map[string]*job{}
	}
	s.jobs[id] = j
}

// stream answers with a job's lines as they come (newline-delimited JSON), and a sign of life every few seconds,
// until the job ends or the connection does.
func (s *Server) stream(w http.ResponseWriter, r *http.Request, j *job, f *follower) {
	defer j.leave(f)
	w.Header().Set("Content-Type", "application/x-ndjson")
	enc, ctl := json.NewEncoder(w), http.NewResponseController(w)
	write := func(l installLine) bool {
		_ = ctl.SetWriteDeadline(time.Now().Add(writeLimit))
		return enc.Encode(l) == nil && ctl.Flush() == nil
	}
	defer func() { _ = ctl.SetWriteDeadline(time.Time{}) }() // the connection may be used again
	every := s.beat
	if every == 0 {
		every = beatEvery
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-t.C:
			if !write(installLine{Beat: true}) {
				return
			}
		case <-f.wake:
			for _, l := range j.take(f) {
				if !write(l) || l.Done || l.Error != "" {
					return
				}
			}
		}
	}
}

// stopJob ends a job early because the person asked: /v1/jobs/stop {"job": name}.
func (s *Server) stopJob(w http.ResponseWriter, r *http.Request) {
	var req stopRequest
	if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil || req.Job == "" {
		http.Error(w, "bad stop request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	j := s.jobs[req.Job]
	s.mu.Unlock()
	if j != nil && j.owner == bearerSum(r) {
		j.cancel()
	}
	writeJSON(w, struct{}{}) // one that isn't here isn't running, which is what was asked
}

// bearerSum is the SHA-256 of the key a request carries: which controller it is.
func bearerSum(r *http.Request) string {
	sum := sha256.Sum256([]byte(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")))
	return hex.EncodeToString(sum[:])
}

// --- the controller's side ---

const (
	// reconnectFor is how long a machine that went away in the middle of a job is waited for: a router or the machine
	// itself restarting. After it the app waits like one whose machine was off from the start.
	reconnectFor = 5 * time.Minute
	stopWait     = 10 * time.Second
)

// lost is a connection that ended without an answer: the job may well go on.
type lost struct{ error }

func (l lost) Unwrap() error { return l.error }

// ErrStopNotHeard: the person stopped the job, but its machine couldn't be told.
var ErrStopNotHeard = errors.New("that machine couldn't be told to stop, so it finishes this app by itself")

// follow asks for a job and hears it to its end, connecting again when the connection drops.
func (c *Client) follow(ctx context.Context, path, id string, req any, what string, progress func(Step)) (map[string]string, error) {
	heard, last := 0, time.Now()
	sent, connected := false, false // sent: the agent may have the request, so the job may run even if no answer came
	give := c.reconnect
	if give == 0 {
		give = reconnectFor
	}
	for try := 0; ; try++ {
		saved, err := c.hear(ctx, fmt.Sprintf("%s?heard=%d", path, heard), req, what, func(st Step) {
			heard++
			if progress != nil {
				progress(st)
			}
		}, func(first bool) {
			// an answer that goes silent again right after its start isn't a machine that's back
			if !first || !connected {
				last, try = time.Now(), 0
			}
			connected = true
		}, func() { sent = true }, func(from int) { heard = min(heard, from) })
		if ctx.Err() != nil {
			if err == nil {
				return saved, nil
			}
			if !sent {
				return nil, context.Cause(ctx)
			}
			return nil, c.stop(ctx, id)
		}
		var l lost
		if !errors.As(err, &l) || !sent {
			return saved, err
		}
		if time.Since(last) > give {
			return nil, errSilent{c.Addr}
		}
		live.Say(ctx, "the connection dropped; the work goes on there, connecting again")
		select {
		case <-ctx.Done():
		case <-time.After(min(time.Second<<min(try, 4), give/4)):
		}
	}
}

// hear is one connection: it asks, and reads until the end or until the connection is lost.
func (c *Client) hear(ctx context.Context, path string, req any, what string, progress func(Step), sign func(first bool), sent func(), from func(int)) (map[string]string, error) {
	ctx, dog := c.watch(ctx)
	defer dog.stop()
	// A machine that's off or away fails before there is a connection.
	reached := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { sent() }})
	resp, err := c.do(reached, http.MethodPost, path, req)
	if err != nil {
		return nil, dog.or(err)
	}
	defer resp.Body.Close()
	first := true
	dog.heard, dog.from = func() { sign(first); first = false }, from
	saved, err := readSteps(ctx, resp.Body, what, progress)
	return saved, dog.or(err)
}

// stop tells the agent to end the job. ctx has ended already, so it isn't used for the call.
func (c *Client) stop(ctx context.Context, id string) error {
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopWait)
	defer cancel()
	resp, err := c.do(sctx, http.MethodPost, "/v1/jobs/stop", stopRequest{Job: id})
	var old notFound
	switch {
	case errors.As(err, &old): // an agent from before this: hanging up stopped it
	case err != nil:
		return fmt.Errorf("%w (%w)", ErrStopNotHeard, err)
	default:
		resp.Body.Close()
	}
	return context.Cause(ctx)
}
