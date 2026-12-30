package ops

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// How long a step may take. Downloads report progress many times a second, so an install is ended for going
// silent, not for being slow: a big app on a slow connection takes as long as it needs. Tests make them short.
var (
	quietLimit   = 15 * time.Minute // install, run: nothing printed for this long
	installLimit = 6 * time.Hour    // install: whatever it prints
	runLimit     = time.Hour        // run
	stepLimit    = 10 * time.Minute // everything else (web requests, Home Assistant's settings)
)

// limitsFor bounds a step by what it does.
func limitsFor(s catalog.Step) live.Limits {
	switch s.Verb {
	case "install":
		return live.Limits{Quiet: quietLimit, Total: installLimit}
	case "run":
		return live.Limits{Quiet: quietLimit, Total: runLimit}
	case "wait-for": // has its own time limit (verbs: 120 s by default); this one is for a probe that hangs
		return live.Limits{Total: time.Duration(max(s.Timeout, 120))*time.Second + time.Minute}
	}
	return live.Limits{Total: stepLimit}
}

// doing says what a step does, in words for the person watching.
func doing(s catalog.Step) string {
	switch s.Verb {
	case "install":
		return "downloading and starting it"
	case "wait-for":
		return "waiting for it to answer"
	case "test":
		return "checking that it answers"
	case "template":
		return "writing its settings"
	case "run", "http", "api-ensure":
		return "setting it up"
	}
	if strings.HasPrefix(s.Verb, "ha-") {
		return "setting it up in Home Assistant"
	}
	return ""
}

// stopped is the outcome of a step cut off because the person stopped the job.
var stopped = verbs.Outcome{Status: verbs.Failed, Detail: "stopped before it finished",
	Text: "Finish it from the dashboard, or run apply again: what's done is left alone."}

// timed runs one piece of work as a reported step, within its limits.
func timed(ctx context.Context, r *verbs.Runner, component, label, what string, l live.Limits, run func(context.Context) verbs.Outcome) verbs.Outcome {
	if r.DryRun {
		return run(ctx)
	}
	sctx, end := live.Begin(ctx, component, label, what, l)
	o := run(sctx)
	limit := end()
	if o.Status == verbs.Done {
		return o
	}
	var le *live.LimitError
	switch {
	case ctx.Err() != nil:
		return stopped
	case errors.As(limit, &le):
		o = verbs.Outcome{Status: verbs.Failed, Detail: limit.Error(),
			Text: "Check that this machine is online and not overloaded, then try again: what's done is left alone."}
	}
	return o
}

// runStep is r.Run as a reported step.
func runStep(ctx context.Context, r *verbs.Runner, c catalog.Component, s catalog.Step, label string, vars map[string]string) verbs.Outcome {
	return timed(hideSecrets(ctx, vars), r, c.ID, label, doing(s), limitsFor(s), func(ctx context.Context) verbs.Outcome {
		return r.Run(ctx, c, s, vars)
	})
}

// hideSecrets keeps an app's passwords and keys out of the lines its commands print.
func hideSecrets(ctx context.Context, vars map[string]string) context.Context {
	redact := redactor(vars)
	return live.Map(ctx, func(e live.Event) live.Event { e.Text = redact(e.Text); return e })
}

// redactor takes the values of an app's secrets out of a text. Very short ones are left: hiding "abc" everywhere
// would only garble it.
func redactor(vars map[string]string) func(string) string {
	var values []string
	for k, v := range vars {
		if strings.HasPrefix(k, "\x00") && len(v) >= 6 { // engine.SecretKey's names
			values = append(values, v)
		}
	}
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) }) // a longer one may hold a shorter one
	var pairs []string
	for _, v := range values {
		pairs = append(pairs, v, "(hidden)")
	}
	return strings.NewReplacer(pairs...).Replace
}
