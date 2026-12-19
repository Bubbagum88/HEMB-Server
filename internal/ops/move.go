package ops

import (
	"context"
	"fmt"
	"strings"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// Moving an app to another machine (hemb move <id> --to <host>): it is taken down where it runs now (its remove
// steps, then docker compose down, through that machine's agent when it isn't this one), keeping its data there;
// the config then says it runs on the new machine; its data folders are copied across (CopyData); and apply
// installs it there and points every link at the new address. A copy that is cut off is picked up again by the
// same command (copydata.go). Until apply runs, the old machine still holds
// everything, so moving it back is the same command with the old machine as --to.

// Where is a machine as a move names it: "" for this machine, otherwise a paired machine's host.
func placeLabel(cfg config.Config, host string) string {
	if host == "" {
		return "this machine"
	}
	m, _ := cfg.MachineFor(host)
	return m.Label(host)
}

// DataMove is one data folder of the app, where it is now and where it goes.
type DataMove struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// CopyData copies an app's data folders from one machine to another, machine to machine. The hemb command sets it
// to CopyByAgents; nil: HEMB doesn't copy them, and says how to (rsync).
var CopyData func(ctx context.Context, cfg config.Config, id, from, to string, folders []DataMove, emit func(StepResult)) error

// MovePlan is what a move will do.
type MovePlan struct {
	ID       string     `json:"id"`
	From     string     `json:"from"` // "" for this machine
	To       string     `json:"to"`
	Folders  []DataMove `json:"folders"`
	FromName string     `json:"from_name"`
	ToName   string     `json:"to_name"`
	// Resume: the app was moved already and only its data copy is left (it was cut off): Move copies, then done.
	Resume bool `json:"resume,omitempty"`
}

// PlanMove checks a move can happen and works out the data folders on each side.
func PlanMove(cfg config.Config, cat *catalog.Catalog, id, to string) (MovePlan, error) {
	mp := MovePlan{ID: id}
	var inst *config.Instance
	for i := range cfg.Components {
		if cfg.Components[i].ID == id {
			inst = &cfg.Components[i]
		}
	}
	if inst == nil {
		return mp, fmt.Errorf("%s isn't in this home (hemb plan lists what is)", id)
	}
	if !inst.Install || inst.Stack != "" {
		return mp, fmt.Errorf("HEMB didn't install %s, so it can't move it: move it the way it was set up, then hemb add %s --host <its new address>", id, id)
	}
	if !inst.Local() {
		mp.From = inst.Host
	}
	if to == "local" || strings.EqualFold(to, cfg.ServerIP) {
		to = ""
	}
	if to != "" {
		key := ""
		for k := range cfg.Machines {
			if strings.EqualFold(k, to) {
				key = k
			}
		}
		m, ok := cfg.Machines[key]
		switch {
		case !ok || !m.Paired():
			return mp, fmt.Errorf("%s isn't paired: run hemb agent there, then hemb machine pair %s <code>", to, to)
		case m.Appliance():
			return mp, fmt.Errorf("%s is Home Assistant OS: HEMB never installs into it", to)
		}
		to = key
	}
	if strings.EqualFold(mp.From, to) {
		if pm, ok := PendingMove(cfg, id); ok && strings.EqualFold(pm.To, to) {
			pm.Resume = true
			return pm, nil
		}
		return mp, fmt.Errorf("%s already runs on %s", id, placeLabel(cfg, to))
	}
	mp.To = to
	mp.FromName, mp.ToName = placeLabel(cfg, mp.From), placeLabel(cfg, to)

	from, err := dataFoldersOn(cfg, cat, id, mp.From)
	if err != nil {
		return mp, err
	}
	moved := cfg
	moved.Components = append([]config.Instance(nil), cfg.Components...)
	for i := range moved.Components {
		if moved.Components[i].ID == id {
			moved.Components[i].Host = to
		}
	}
	dest, err := dataFoldersOn(moved, cat, id, to)
	if err != nil {
		return mp, err
	}
	for i, f := range from {
		d := f
		if i < len(dest) {
			d = dest[i]
		}
		mp.Folders = append(mp.Folders, DataMove{From: f, To: d})
	}
	return mp, nil
}

// dataFoldersOn lists the app's data folders as the machine host ("" for this one) sees them: its own data_dir.
func dataFoldersOn(cfg config.Config, cat *catalog.Catalog, id, host string) ([]string, error) {
	c := cfg
	if host != "" {
		c = SubConfig(cfg, host, id)
	}
	p := engine.Build(c, cat, sysinfo.Info{})
	for _, n := range p.Nodes {
		if n.Component.ID == id {
			return verbs.DataFolders(n.Component, p.Vars(n, nil, nil))
		}
	}
	return nil, fmt.Errorf("%s isn't in the catalog", id)
}

// Move takes the app down where it runs, keeps its data there, and saves the config with it on the new machine. It
// then copies its data (CopyData) and reports done = true when the next apply can install it there; otherwise a
// needs-you step says exactly what to copy, and apply comes after that.
func Move(ctx context.Context, cfg config.Config, cat *catalog.Catalog, r *verbs.Runner, mp MovePlan, progress func(StepResult)) (out []StepResult, done bool, err error) {
	emit := func(sr StepResult) {
		out = append(out, sr)
		if progress != nil {
			progress(sr)
		}
	}
	id := mp.ID
	if r.DryRun && mp.Resume {
		for _, f := range mp.Folders {
			emit(StepResult{id, "data", verbs.Outcome{Status: verbs.Planned, Detail: fmt.Sprintf("finish copying %s on %s to %s on %s", f.From, mp.FromName, f.To, mp.ToName)}})
		}
		return out, false, nil
	}
	if r.DryRun {
		emit(StepResult{id, "stop", verbs.Outcome{Status: verbs.Planned, Detail: "take it down on " + mp.FromName + " (docker compose down; its data stays there)"}})
		for _, f := range mp.Folders {
			emit(StepResult{id, "data", verbs.Outcome{Status: verbs.Planned, Detail: fmt.Sprintf("%s on %s to %s on %s", f.From, mp.FromName, f.To, mp.ToName)}})
		}
		emit(StepResult{id, "config", verbs.Outcome{Status: verbs.Planned, Detail: "it runs on " + mp.ToName + " from now on; hemb apply installs it there and points its links at it"}})
		return out, false, nil
	}

	if mp.Resume {
		done, err = copyData(ctx, cfg, mp, emit)
		return out, done, err
	}

	// 1. Down where it runs, data kept. A machine that doesn't answer stops the move here: nothing has changed.
	before := engine.Build(cfg, cat, sysinfo.Info{})
	if mp.From == "" {
		if err := takeDownHere(ctx, before, r, id, true, true, emit); err != nil {
			return out, false, err
		}
	} else {
		var inst config.Instance
		for _, in := range cfg.Components {
			if in.ID == id {
				inst = in
			}
		}
		neverRan := false
		watch := func(sr StepResult) {
			neverRan = neverRan || sr.Outcome.Detail == agent.NotInstalledHere
			emit(sr)
		}
		if err := removeRemote(ctx, cfg, inst, false, watch); err != nil {
			return out, false, err
		}
		if neverRan { // moved there and back before apply: its data never left where it goes now
			mp.Folders = nil
		}
	}

	// 2. The config says where it runs now.
	for i := range cfg.Components {
		if cfg.Components[i].ID == id {
			cfg.Components[i].Host = mp.To
		}
	}
	if err := cfg.Save(cfg.Path()); err != nil {
		emit(StepResult{id, "config", verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}})
		return out, false, fmt.Errorf("%s is down on %s with its data, but the config couldn't be saved: %w (hemb apply starts it there again)", id, mp.FromName, err)
	}
	emit(StepResult{id, "config", verbs.Outcome{Status: verbs.Done, Detail: "it runs on " + mp.ToName + " from now on"}})
	dropMove(cfg, id) // moved back before an earlier copy finished: that copy isn't wanted any more

	// 3. Its data, machine to machine.
	done, err = copyData(ctx, cfg, mp, emit)
	return out, done, err
}

// copyData copies the moved app's data (CopyData), with a note kept until it is done so apply waits for it and the
// same move command can pick it up again.
func copyData(ctx context.Context, cfg config.Config, mp MovePlan, emit func(StepResult)) (bool, error) {
	id := mp.ID
	if len(mp.Folders) == 0 {
		return true, nil
	}
	if CopyData == nil {
		emit(StepResult{id, "data", verbs.Outcome{Status: verbs.Manual, Detail: "copy its data before it starts there",
			Text: copyInstructions(cfg, mp)}})
		return false, nil
	}
	mp.Resume = false
	if err := saveMove(cfg, mp); err != nil {
		return false, fmt.Errorf("%s is down on %s with its data, but the note for its copy couldn't be saved: %w", id, mp.FromName, err)
	}
	if err := CopyData(ctx, cfg, id, mp.From, mp.To, mp.Folders, emit); err != nil {
		emit(StepResult{id, "data", verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}})
		return false, fmt.Errorf("copying %s's data: %w (it is still all on %s; run the same move again to finish it, or move it back with hemb move %s --to %s)", id, err, mp.FromName, id, orLocal(mp.From))
	}
	dropMove(cfg, id)
	return true, nil
}

func orLocal(host string) string {
	if host == "" {
		return "local"
	}
	return host
}

// copyInstructions says how to copy the data folders by hand: on the new machine, rsync pulls from the old one
// (owners and permissions kept), then hemb apply.
func copyInstructions(cfg config.Config, mp MovePlan) string {
	src := mp.From
	if src == "" {
		src = cfg.ServerIP
	}
	var b strings.Builder
	fmt.Fprintf(&b, "On %s, as root:", mp.ToName)
	for _, f := range mp.Folders {
		fmt.Fprintf(&b, "\n  mkdir -p %s && rsync -aHAX --numeric-ids root@%s:%s/ %s/", f.To, src, f.From, f.To)
	}
	fmt.Fprintf(&b, "\nThen here: hemb apply (installs %s on %s and points its links there). Its data stays on %s until you delete it.", mp.ID, mp.ToName, mp.FromName)
	return b.String()
}
