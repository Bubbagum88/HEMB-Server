package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/journal"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/paths"
)

// startJournal records a terminal job (internal/journal), first saying so when it finishes one that was cut off.
// A journal that can't be written doesn't stop the job.
func startJournal(path, kind string, apps, args []string) *journal.Journal {
	state := paths.State(path)
	if job, ok := journal.Last(state); ok {
		if in, why := job.Interrupted(); in {
			fmt.Printf("Finishing %s: %s. Steps already done are left alone.\n\n", job.Describe(), why)
		}
	}
	j, err := journal.Start(state, kind, apps, args, "terminal", events.Me)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hemb: couldn't record this job (%v); going on\n", err)
	}
	return j
}

func journalStep(j *journal.Journal, s ops.StepResult) {
	j.Step(journal.Step{Component: s.Component, Label: s.Label, Status: string(s.Outcome.Status), Detail: s.Outcome.Detail})
}

// cmdResume finishes the job that was cut off (a power cut, a crash, Ctrl-C) by running it again the same way.
func cmdResume(path string, args []string) error {
	state := paths.State(path)
	job, ok := journal.Last(state)
	in, why := job.Interrupted()
	if !ok || !in {
		fmt.Println("Nothing to finish: the last job ended.")
		return nil
	}
	if len(args) > 0 && (args[0] == "--dismiss" || args[0] == "-dismiss") {
		if err := journal.Dismiss(state, events.Me); err != nil {
			return err
		}
		fmt.Printf("Left as it is: %s.\n", job.Describe())
		return nil
	}
	fmt.Printf("Last job: %s.\nIt didn't finish: %s.\n", job.Describe(), why)
	if s := job.LastStep(); s != "" {
		fmt.Printf("It got as far as %s.\n", s)
	}
	switch job.Kind {
	case journal.Remove:
		if len(job.Apps) != 1 {
			return errors.New("the interrupted removal names no app: run hemb remove <id> again")
		}
		return cmdRemove(path, append([]string{job.Apps[0], "--yes"}, job.Args...))
	case journal.Cluster:
		return cmdProxmox(path, []string{"apply", "--yes"})
	default:
		return cmdApply(path, job.Args)
	}
}
