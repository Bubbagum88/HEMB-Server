package ops

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// logLines is how much of an app's own log goes with a step that failed.
const logLines = "30"

// logWait is how long an app that has printed nothing yet gets before its log is read again (tests make it short).
var logWait = 3 * time.Second

// withLog adds the last lines of an app's own log to a step that failed on this machine, and says in plain words
// what they mean when HEMB knows the message. The app's passwords and keys are taken out.
func withLog(ctx context.Context, r *verbs.Runner, n *engine.Node, vars map[string]string, o verbs.Outcome) verbs.Outcome {
	if o.Status != verbs.Failed || r.DryRun || ctx.Err() != nil {
		return o
	}
	if usesDocker(n.Component) {
		lctx, cancel := context.WithTimeout(live.With(ctx, func(live.Event) {}), 20*time.Second)
		defer cancel()
		for try := 0; try < 2 && o.Log == ""; try++ {
			if try > 0 { // a program that only just started may not have said anything yet
				select {
				case <-lctx.Done():
				case <-time.After(logWait):
				}
			}
			out, err := r.Exec(lctx, "docker", "compose", "-p", "hemb-"+n.Component.ID, "logs", "--no-color", "--tail", logLines)
			if err != nil { // no containers yet (the download failed): there's no log, and that's fine
				break
			}
			o.Log = redactor(vars)(strings.TrimSpace(string(out)))
		}
	}
	if why := explain(n.Component, o.Detail+"\n"+o.Log); why != "" {
		o.Text = why
	} else if o.Text == "" {
		o.Text = "HEMB doesn't know this error. Trying again is safe: what's done is left alone."
		if o.Log != "" {
			o.Text = "HEMB doesn't know this error; the app's own log may say more. Trying again is safe: what's done is left alone."
		}
	}
	return o
}

var takenPort = regexp.MustCompile(`:(\d+)(?:/(?:tcp|udp))?:? (?:failed: port is already allocated|address already in use|bind: address already in use)`)

// explain is what a known message from Docker or an app means, and what to do about it ("" when HEMB doesn't know).
func explain(c catalog.Component, text string) string {
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(text, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("port is already allocated", "address already in use"):
		which := "A port " + c.Name + " needs is"
		if m := takenPort.FindStringSubmatch(text); m != nil {
			which = "Port " + m[1] + " is"
		}
		return which + " used by another program on this machine. Stop that program, then try again."
	case has("no space left on device"):
		return "The disk is full. Make room (docker system df shows what Docker uses), then try again."
	case has("Illegal instruction", "x86-64-v2", "CPU does not support"):
		return c.Name + " needs a newer processor than this machine has."
	case has("no matching manifest for"):
		return c.Name + " isn't made for this kind of processor."
	case has("exec format error"):
		return "The downloaded " + c.Name + " is for another kind of processor."
	case has("toomanyrequests"):
		return "Docker Hub limits how much can be downloaded without an account, and this connection reached it. Try again in a few hours."
	case has("manifest unknown", "manifest for", "repository does not exist"):
		return "The version of " + c.Name + " HEMB asked for isn't there any more. Update HEMB, then try again."
	case has("no such host", "Temporary failure in name resolution", "server misbehaving"):
		return "This machine couldn't look up an internet address. Check its internet connection and DNS, then try again."
	case has("TLS handshake timeout", "i/o timeout", "network is unreachable", "no route to host"):
		return "The download server didn't answer. Check this machine's internet connection, then try again."
	case has("Permission denied", "permission denied", "EACCES"):
		return c.Name + " isn't allowed to write to one of its folders. Check who owns them (ls -ln on its data folder), then try again."
	case has("Read-only file system", "read-only file system"):
		return "One of " + c.Name + "'s folders is on a drive or share that can only be read."
	}
	return ""
}

// WithoutLogs is results fit for a file others can read: an app's log can hold things only its owner should see.
func WithoutLogs(results []StepResult) []StepResult {
	out := append([]StepResult(nil), results...)
	for i := range out {
		out[i].Outcome.Log = ""
	}
	return out
}
