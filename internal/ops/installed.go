package ops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/paths"
)

// The component ledger (docs/lifecycle-and-data.md §2.2): one file per component HEMB installed, in
// state/installed/<id>.json beside the config, recording what HEMB itself made for it. Cleanup only ever
// touches what's listed here, so a folder that was there before HEMB (the family's photos) is never HEMB's.
// Names only, never a secret value.

// Installed is one component's ledger entry.
type Installed struct {
	ID        string    `json:"id"`
	Project   string    `json:"project"` // the Docker Compose project: hemb-<id>
	Installed time.Time `json:"installed"`
	StackDir  string    `json:"stack_dir,omitempty"`
	// FoldersCreated are the folders HEMB made for it (never one that existed already), kept across applies.
	FoldersCreated []string `json:"folders_created,omitempty"`
	// Removed is when hemb remove took it out (its data kept); cleared when it's installed again.
	Removed *time.Time `json:"removed,omitempty"`
}

func installedPath(cfg config.Config, id string) string {
	if cfg.Path() == "" {
		return ""
	}
	return filepath.Join(paths.State(cfg.Path()), "installed", id+".json")
}

// ReadInstalled reads a component's ledger entry; ok is false when HEMB has none for it.
func ReadInstalled(cfg config.Config, id string) (Installed, bool) {
	p := installedPath(cfg, id)
	if p == "" {
		return Installed{}, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return Installed{}, false
	}
	var in Installed
	if json.Unmarshal(b, &in) != nil {
		return Installed{}, false
	}
	return in, true
}

// recordInstalled makes or updates a component's ledger entry, adding the folders made this time.
func recordInstalled(cfg config.Config, id, stackDir string, folders []string) error {
	p := installedPath(cfg, id)
	if p == "" {
		return nil
	}
	in, ok := ReadInstalled(cfg, id)
	if !ok {
		in = Installed{ID: id, Project: "hemb-" + id, Installed: time.Now().UTC()}
	}
	in.Removed = nil
	if stackDir != "" {
		in.StackDir = filepath.Join(stackDir, id)
	}
	seen := map[string]bool{}
	for _, f := range in.FoldersCreated {
		seen[f] = true
	}
	for _, f := range folders {
		if !seen[f] {
			seen[f] = true
			in.FoldersCreated = append(in.FoldersCreated, f)
		}
	}
	sort.Strings(in.FoldersCreated)
	return writeInstalled(cfg, in)
}

// markRemoved notes in the ledger that hemb remove took the app out; the entry stays, so purge and clean know
// what HEMB made for it.
func markRemoved(cfg config.Config, id string) error {
	in, ok := ReadInstalled(cfg, id)
	if !ok {
		return nil
	}
	now := time.Now().UTC()
	in.Removed = &now
	return writeInstalled(cfg, in)
}

func writeInstalled(cfg config.Config, in Installed) error {
	p := installedPath(cfg, in.ID)
	b, _ := json.MarshalIndent(in, "", "  ")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + ".hemb-tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
