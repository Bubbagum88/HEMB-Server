package main

import (
	"path/filepath"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/journal"
	"github.com/Bubbagum88/hemb-server/internal/paths"

	"github.com/Bubbagum88/hemb-server/internal/events"
)

func TestResume(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hemb.json")
	if err := config.Default().Save(path); err != nil {
		t.Fatal(err)
	}
	if err := cmdResume(path, nil); err != nil {
		t.Fatalf("nothing to finish is fine: %v", err)
	}
	// an apply cut off by Ctrl-C, run as a dry run so the test changes nothing: resume runs it the same way
	j, err := journal.Start(paths.State(path), journal.Apply, nil, []string{"--dry-run"}, "terminal", events.Me)
	if err != nil {
		t.Fatal(err)
	}
	j.Finish(true)
	if err := cmdResume(path, nil); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if job, _ := journal.Last(paths.State(path)); job.Status != journal.Stopped {
		t.Fatalf("a dry run records nothing, so the cut-off job is still there: %+v", job)
	}
	if err := cmdResume(path, []string{"--dismiss"}); err != nil {
		t.Fatal(err)
	}
	if job, _ := journal.Last(paths.State(path)); job.Status != journal.Dismissed {
		t.Fatalf("dismissed: %+v", job)
	}
}
