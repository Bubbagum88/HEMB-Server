package ops

// Copying a moved app's data machine to machine (isaac chose this over a copy through the backup app or none).
// The data goes straight from the machine that has it to the one that gets it: between two paired machines, the
// receiving agent fetches it from the other with a one-time ticket; when this machine is one end, it sends or
// fetches the data itself (agent/data.go). It is checked on the way and only put in place once all of it arrived;
// the old machine keeps its copy until someone deletes it, and a folder already holding files where the data goes
// (an older copy, when an app moves back) is renamed aside, never written over.
//
// While a copy hasn't finished, a note in the state folder (moves/<id>.json) says so: apply leaves the app alone
// (it would start empty on the new machine), and hemb move with the same --to picks the copy up again.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/paths"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// dataAgent is what a copy needs from a paired machine's agent.
type dataAgent interface {
	OfferData(ctx context.Context, req agent.OfferRequest) (agent.Offer, error)
	Source(o agent.Offer) agent.DataSource
	FetchData(ctx context.Context, o agent.Offer) (io.ReadCloser, error)
	ReceiveData(ctx context.Context, req agent.ReceiveRequest, progress func(agent.Step)) error
	SendData(ctx context.Context, version string, folders, to []string, progress func(agent.Step)) error
	DiskOf(ctx context.Context, folder string) (*agent.DiskUse, error)
}

// agentForData reaches a paired machine's agent for a copy (tests replace it).
var agentForData = func(cfg config.Config, host string) (dataAgent, error) {
	return agent.For(cfg, host)
}

// localDisk is the free space on this machine's drive holding path (tests replace it).
var localDisk = func(path string) (free uint64, ok bool) {
	_, free, _, ok = sysinfo.Disk(path)
	return free, ok
}

// CopyByAgents is CopyData: the folders of app id go from machine from to machine to ("" is this machine).
func CopyByAgents(ctx context.Context, cfg config.Config, id, from, to string, folders []DataMove, emit func(StepResult)) error {
	var src, dst []string
	for _, f := range folders {
		src, dst = append(src, f.From), append(dst, f.To)
	}
	where := "data on " + placeLabel(cfg, to)
	step := func(st agent.Step) {
		emit(StepResult{id, where, st.Outcome})
	}

	// What there is to copy, and a ticket for it when it's on a paired machine.
	var size agent.DataSize
	var offer agent.Offer
	var source dataAgent
	if from == "" {
		var err error
		if size, err = agent.MeasureData(src); err != nil {
			return err
		}
	} else {
		var err error
		if source, err = agentForData(cfg, from); err != nil {
			return err
		}
		if offer, err = source.OfferData(ctx, agent.OfferRequest{Version: Version, Folders: src}); err != nil {
			return fmt.Errorf("%s: %w", placeLabel(cfg, from), err)
		}
		size = offer.DataSize
	}
	if len(size.Missing) == len(src) {
		emit(StepResult{id, where, verbs.Outcome{Status: verbs.Done, Detail: "nothing to copy: its data folders aren't there yet on " + placeLabel(cfg, from)}})
		return nil
	}
	emit(StepResult{id, where, verbs.Outcome{Status: verbs.Planned, Detail: fmt.Sprintf("copying %d files, %s, from %s", size.Files, agent.HumanBytes(size.Bytes), placeLabel(cfg, from))}})

	// Room for it there.
	var dest dataAgent
	if to != "" {
		var err error
		if dest, err = agentForData(cfg, to); err != nil {
			return err
		}
	}
	if free, ok := freeAt(ctx, dest, dst); ok && free < need(size.Bytes) {
		return fmt.Errorf("%s has %s free where its data goes and the data is %s: make room there first", placeLabel(cfg, to), agent.HumanBytes(int64(free)), agent.HumanBytes(size.Bytes))
	}

	switch {
	case from != "" && to != "": // machine to machine: the receiving agent fetches it from the other
		return dest.ReceiveData(ctx, agent.ReceiveRequest{Version: Version, To: dst, From: ptr(source.Source(offer))}, step)
	case from == "": // from here
		return dest.SendData(ctx, Version, src, dst, step)
	default: // to here
		body, err := source.FetchData(ctx, offer)
		if err != nil {
			return err
		}
		defer body.Close()
		return agent.ReadData(body, dst, func(c agent.Copied) {
			emit(StepResult{id, where, verbs.Outcome{Status: verbs.Done, Detail: c.Detail()}})
		})
	}
}

func ptr[T any](v T) *T { return &v }

// need is the free space a copy of n bytes wants: the data, a twentieth more for the file system, and 512 MB.
func need(n int64) uint64 { return uint64(n) + uint64(n)/20 + 512<<20 }

// freeAt is the free space where the data goes: the first of each folder and its parents that exists answers.
func freeAt(ctx context.Context, dest dataAgent, folders []string) (uint64, bool) {
	if len(folders) == 0 {
		return 0, false
	}
	for p, n := folders[0], 0; n < 4; p, n = filepath.Dir(p), n+1 {
		if dest == nil {
			if free, ok := localDisk(p); ok {
				return free, true
			}
		} else if d, err := dest.DiskOf(ctx, p); err == nil && d != nil {
			return d.Free, true
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	return 0, false
}

// --- the note for a copy that hasn't finished ---

func movePath(cfg config.Config, id string) string {
	return filepath.Join(paths.State(cfg.Path()), "moves", id+".json")
}

func saveMove(cfg config.Config, mp MovePlan) error {
	b, err := json.MarshalIndent(mp, "", "  ")
	if err != nil {
		return err
	}
	p := movePath(cfg, mp.ID)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return atomicfile.Write(p, append(b, '\n'), 0o644)
}

func dropMove(cfg config.Config, id string) {
	_ = os.Remove(movePath(cfg, id))
}

// PendingMove is the move of app id whose data copy hasn't finished, if there is one.
func PendingMove(cfg config.Config, id string) (MovePlan, bool) {
	var mp MovePlan
	b, err := os.ReadFile(movePath(cfg, id))
	if err != nil {
		return mp, false
	}
	if json.Unmarshal(b, &mp) != nil || mp.ID != id {
		return mp, false
	}
	return mp, true
}

// waitsForCopy is apply's step for an app whose data is still on the old machine.
func waitsForCopy(mp MovePlan) verbs.Outcome {
	return verbs.Outcome{Status: verbs.Manual, Detail: "its data hasn't been copied from " + mp.FromName + " yet, so it isn't started on " + mp.ToName,
		Text: fmt.Sprintf("Finish the move: hemb move %s --to %s (copies the data, then installs it). Or move it back: hemb move %s --to %s", mp.ID, orLocal(mp.To), mp.ID, orLocal(mp.From))}
}
