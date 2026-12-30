package ops

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// Removing an app (docs/lifecycle-and-data.md §2.1, §2.5): take down the links HEMB made to and from it with their
// undo steps, stop and remove its containers and network (docker compose down, never -v or --rmi), and take it out
// of the config. Its data, secrets and compose folder stay, so adding it again picks up where it left off. Purge and
// clean (deleting the data) are a separate, later step.

// Break is a route that changes when an app is removed.
type Break struct {
	Consumer string   `json:"consumer"`
	Kind     string   `json:"kind"`
	Optional bool     `json:"optional"`
	NowUses  string   `json:"now_uses,omitempty"`  // another app in the home takes over
	Could    []string `json:"could_use,omitempty"` // nothing in the home does: catalog apps that could
}

func (b Break) String() string {
	switch {
	case b.NowUses != "":
		return fmt.Sprintf("%s's %s will use %s instead", b.Consumer, b.Kind, b.NowUses)
	case len(b.Could) > 0:
		return fmt.Sprintf("%s loses its %s (could use: %s)", b.Consumer, b.Kind, strings.Join(b.Could, ", "))
	}
	return fmt.Sprintf("%s loses its %s", b.Consumer, b.Kind)
}

// Without is the config with one app taken out.
func Without(cfg config.Config, id string) config.Config {
	var keep []config.Instance
	for _, in := range cfg.Components {
		if in.ID != id {
			keep = append(keep, in)
		}
	}
	cfg.Components = keep
	return cfg
}

// Breaks compares the plan with the app (before) and without it (after): the routes it provided, and what each
// consumer does next.
func Breaks(before, after *engine.Plan, id string) []Break {
	var out []Break
	for _, rt := range before.Routes {
		if rt.Provider == nil || rt.Provider.Component.ID != id || rt.Consumer.Component.ID == id {
			continue
		}
		b := Break{Consumer: rt.Consumer.Component.Name, Kind: rt.Need.Kind, Optional: rt.Need.Optional}
		for _, a := range after.Routes {
			// another app of the same kind, in any protocol (Sonarr: Transmission when qBittorrent goes)
			if a.Consumer.Component.ID == rt.Consumer.Component.ID && a.Need.Kind == rt.Need.Kind && a.Provider != nil {
				b.NowUses = a.Provider.Component.Name
			}
		}
		if b.NowUses == "" {
			for _, c := range rt.Candidates {
				if c != id {
					b.Could = append(b.Could, c)
				}
			}
		}
		out = append(out, b)
	}
	return out
}

// Remove takes app id out of this home: before is the plan with it, after the plan of Without(cfg, id). The config
// is saved without it only once its containers are down, so a failure leaves everything as it was. A dry run says
// what it would do.
func Remove(ctx context.Context, before, after *engine.Plan, r *verbs.Runner, cat *catalog.Catalog, id string, progress func(StepResult)) ([]StepResult, error) {
	var out []StepResult
	emit := func(sr StepResult) {
		out = append(out, sr)
		if progress != nil {
			progress(sr)
		}
	}
	var inst *config.Instance
	for i := range before.Cfg.Components {
		if before.Cfg.Components[i].ID == id {
			inst = &before.Cfg.Components[i]
		}
	}
	remote := inst != nil && inst.Install && !inst.Local() // installed on a paired machine, through its agent
	_, ledger := ReadInstalled(before.Cfg, id)
	if inst == nil && !ledger && !leftoverStackDir(before.Cfg, id) {
		return nil, fmt.Errorf("%s isn't in this home (hemb plan lists what is)", id)
	}
	for _, b := range Breaks(before, after, id) {
		o := verbs.Outcome{Status: verbs.Done, Detail: b.String()}
		if b.NowUses == "" && !b.Optional {
			o.Status, o.Text = verbs.Manual, b.Consumer+" has nothing for its "+b.Kind+" now"
			if len(b.Could) > 0 {
				o.Text += "; add one of: " + strings.Join(b.Could, ", ")
			}
		}
		emit(StepResult{id, "route", o})
	}

	// The links HEMB made to and from it, taken down with their undo steps (the same as hemb apply --prune).
	out = append(out, pruneWhere(ctx, after, r, cat, progress, func(l LinkRecord) bool { return l.Provider == id || l.Consumer == id })...)

	if ctx.Err() != nil {
		return out, fmt.Errorf("stopped: %s is still in this home; remove it again to finish", id)
	}

	// On a paired machine, its agent runs the remove steps and takes the containers down there.
	if remote {
		if err := removeRemote(ctx, before.Cfg, *inst, r.DryRun, emit); err != nil {
			return out, err
		}
	}

	// Its containers and network. Only for an app HEMB installed here: a connected one (native, another stack) is
	// never stopped, only dropped from the config.
	installedHere := (inst != nil && inst.Install && inst.Local() && inst.Stack == "") || (inst == nil && ledger)
	if err := takeDownHere(ctx, before, r, id, installedHere, installedHere || (inst == nil && leftoverStackDir(before.Cfg, id)), emit); err != nil {
		return out, err
	}

	kept := keptList(before.Cfg, id)
	if remote {
		m, _ := before.Cfg.MachineFor(inst.Host)
		kept = "its data and compose folder on " + m.Label(inst.Host) + ", its secrets here"
	}
	if r.DryRun {
		emit(StepResult{id, "config", verbs.Outcome{Status: verbs.Planned, Detail: "take it out of " + before.Cfg.Path() + "; keep " + kept}})
		return out, nil
	}
	if inst != nil {
		if err := after.Cfg.Save(before.Cfg.Path()); err != nil {
			emit(StepResult{id, "config", verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}})
			return out, err
		}
	}
	if ledger {
		_ = markRemoved(before.Cfg, id)
	}
	emit(StepResult{id, "config", verbs.Outcome{Status: verbs.Done, Detail: "removed from this home; kept " + kept + ". hemb add " + id + " brings it back with its settings"}})
	return out, nil
}

// keptList says what stays behind after a removal, for the person.
func keptList(cfg config.Config, id string) string {
	var kept []string
	if in, ok := ReadInstalled(cfg, id); ok && len(in.FoldersCreated) > 0 {
		kept = append(kept, "its folders ("+strings.Join(topFolders(in.FoldersCreated), ", ")+")")
	} else if cfg.DataDir != "" {
		kept = append(kept, "its data")
	}
	if files, _ := filepath.Glob(cfg.SecretPath(id, "*")); len(files) > 0 {
		kept = append(kept, "its secrets")
	}
	if cfg.StackDir != "" {
		if _, err := os.Stat(filepath.Join(cfg.StackDir, id)); err == nil {
			kept = append(kept, "its compose folder "+filepath.Join(cfg.StackDir, id))
		}
	}
	if len(kept) == 0 {
		return "nothing else (HEMB didn't install it)"
	}
	return strings.Join(kept, ", ")
}

// topFolders drops folders inside another listed one: /srv/hemb/immich covers /srv/hemb/immich/postgres.
func topFolders(list []string) []string {
	sorted := append([]string(nil), list...)
	sort.Strings(sorted)
	var out []string
	for _, f := range sorted {
		if len(out) > 0 && strings.HasPrefix(f, out[len(out)-1]+string(filepath.Separator)) {
			continue
		}
		out = append(out, f)
	}
	return out
}

func leftoverStackDir(cfg config.Config, id string) bool {
	if cfg.StackDir == "" || id == "" || strings.ContainsAny(id, `/\`) {
		return false
	}
	st, err := os.Stat(filepath.Join(cfg.StackDir, id))
	return err == nil && st.IsDir()
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return s
}

// LeftoverStack is something of HEMB's on this machine that the config doesn't have: a hemb-<id> Compose project
// still there, or a compose folder in stack_dir.
type LeftoverStack struct {
	ID      string     `json:"id"`
	Project string     `json:"project"`
	Running bool       `json:"running"`           // it has containers (running or stopped)
	Dir     string     `json:"dir,omitempty"`     // its compose folder, when there is one
	Removed *time.Time `json:"removed,omitempty"` // when hemb remove took it out
	Why     string     `json:"why"`
	Fix     string     `json:"fix"`
}

// LeftoverStacks finds HEMB's own projects and compose folders that no app in the config owns. projects is what
// stacks.List found (nil when Docker didn't answer). It only reads, and lists stack_dir one level.
func LeftoverStacks(cfg config.Config, projects []stacks.Project) []LeftoverStack {
	inConfig := map[string]bool{}
	for _, in := range cfg.Components {
		inConfig[in.ID] = true
	}
	byID := map[string]*LeftoverStack{}
	for _, p := range projects {
		id := strings.TrimPrefix(p.Name, "hemb-")
		if !p.HEMB || inConfig[id] || id == "" {
			continue
		}
		byID[id] = &LeftoverStack{ID: id, Project: p.Name, Running: len(p.Services) > 0}
	}
	if cfg.StackDir != "" {
		entries, _ := os.ReadDir(cfg.StackDir)
		for _, e := range entries {
			if !e.IsDir() || inConfig[e.Name()] || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			if _, err := os.Stat(filepath.Join(cfg.StackDir, e.Name(), "compose.yaml")); err != nil {
				continue // not a folder HEMB wrote
			}
			l := byID[e.Name()]
			if l == nil {
				l = &LeftoverStack{ID: e.Name(), Project: "hemb-" + e.Name()}
				byID[e.Name()] = l
			}
			l.Dir = filepath.Join(cfg.StackDir, e.Name())
		}
	}
	var out []LeftoverStack
	for _, l := range byID {
		if in, ok := ReadInstalled(cfg, l.ID); ok && in.Removed != nil {
			l.Removed = in.Removed
		}
		switch {
		case l.Running:
			l.Why = fmt.Sprintf("the Compose project %s is still on this machine, but %s isn't in the config, so HEMB no longer checks it", l.Project, l.ID)
			l.Fix = "hemb remove " + l.ID + " takes its containers down and keeps its data; hemb add " + l.ID + " keeps it"
		case l.Removed != nil:
			l.Why = fmt.Sprintf("removed on %s; its compose folder, data and secrets were kept", l.Removed.Local().Format("2006-01-02"))
			l.Fix = "hemb add " + l.ID + " brings it back with its settings"
		default:
			l.Why = fmt.Sprintf("a compose folder HEMB wrote for %s, which isn't in the config and has no containers", l.ID)
			l.Fix = "hemb add " + l.ID + " brings it back; deleting the folder is safe once its data isn't wanted"
		}
		out = append(out, *l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// takeDownHere runs an app's remove steps (what it put outside its containers, while it's still there to read from)
// when steps is set, then takes its containers and network down on this machine when down is set. Its data,
// secrets and compose folder stay.
func takeDownHere(ctx context.Context, before *engine.Plan, r *verbs.Runner, id string, steps, down bool, emit func(StepResult)) error {
	if steps {
		for _, n := range before.Nodes {
			if n.Component.ID != id {
				continue
			}
			vars := before.Vars(n, nil, nil)
			for i, s := range n.Component.Remove {
				if !s.Applies(vars) {
					continue
				}
				label := fmt.Sprintf("remove step %d (%s)", i+1, s.Verb)
				o := runStep(ctx, r, n.Component, s, label, vars)
				emit(StepResult{id, label, o})
			}
		}
	}
	if ctx.Err() != nil {
		return fmt.Errorf("stopped: %s is still in this home; remove it again to finish", id)
	}
	if !down {
		return nil
	}
	args := []string{"compose", "-p", "hemb-" + id, "down"}
	if r.DryRun {
		emit(StepResult{id, "stop", verbs.Outcome{Status: verbs.Planned, Detail: "docker " + strings.Join(args, " ") + " (its data, secrets and compose folder stay)"}})
		return nil
	}
	o := timed(ctx, r, id, "stop", "stopping it and taking its containers down", live.Limits{Total: stepLimit}, func(ctx context.Context) verbs.Outcome {
		if out, err := r.Exec(ctx, "docker", args...); err != nil {
			return verbs.Outcome{Status: verbs.Failed, Detail: "docker compose down: " + lastLine(string(out))}
		}
		return verbs.Outcome{Status: verbs.Done, Detail: "containers and network removed (docker compose -p hemb-" + id + " down)"}
	})
	emit(StepResult{id, "stop", o})
	if o.Status != verbs.Done {
		return fmt.Errorf("couldn't take %s's containers down; nothing else was changed", id)
	}
	return nil
}
