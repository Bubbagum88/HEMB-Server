package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/paths"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// The links ledger records the links HEMB made itself (every step automatic and done), so a link that's no longer
// wanted (its provider removed from the config, or swapped for another) can be found and reported, and taken down
// with its undo steps when the person asks. HEMB never takes a link down on its own, and never touches a link a
// person made by hand: those aren't in the ledger.

// LinkRecord is one link HEMB made. Hosts and ports only; never a key or password.
type LinkRecord struct {
	Consumer     string    `json:"consumer"`
	Kind         string    `json:"kind"`
	Protocol     string    `json:"protocol"`
	Provider     string    `json:"provider"`
	ProviderName string    `json:"provider_name"`
	ProviderHost string    `json:"provider_host"`
	ProviderPort int       `json:"provider_port"`
	Template     string    `json:"template,omitempty"`
	Made         time.Time `json:"made"`
}

func (l LinkRecord) key() string {
	return l.Consumer + "|" + l.Kind + "|" + l.Protocol + "|" + l.Provider
}

// Leftover is a link HEMB made that the plan no longer wants.
type Leftover struct {
	LinkRecord
	Why    string `json:"why"`
	FixURL string `json:"fix_url,omitempty"` // the consumer's settings page, where it can also be removed by hand
}

func ledgerPath(cfg config.Config) string {
	if cfg.Path() == "" {
		return ""
	}
	return filepath.Join(paths.State(cfg.Path()), "links.json")
}

// ReadLinks reads the ledger; a missing ledger is empty.
func ReadLinks(cfg config.Config) []LinkRecord {
	p := ledgerPath(cfg)
	if p == "" {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var out []LinkRecord
	_ = json.Unmarshal(b, &out)
	return out
}

func writeLinks(cfg config.Config, list []LinkRecord) error {
	p := ledgerPath(cfg)
	if p == "" {
		return nil
	}
	sort.Slice(list, func(i, j int) bool { return list[i].key() < list[j].key() })
	b, _ := json.MarshalIndent(list, "", "  ")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return atomicfile.Write(p, append(b, '\n'), 0o644)
}

func routeRecord(rt engine.Route) LinkRecord {
	return LinkRecord{Consumer: rt.Consumer.Component.ID, Kind: rt.Need.Kind, Protocol: rt.Need.Protocol,
		Provider: rt.Provider.Component.ID, ProviderName: rt.Provider.Component.Name, ProviderHost: rt.Provider.Host, ProviderPort: rt.Endpoint.Port,
		Template: rt.Need.Template, Made: time.Now().UTC()}
}

// recordLink adds or refreshes one link in the ledger.
func recordLink(cfg config.Config, rec LinkRecord) {
	list := ReadLinks(cfg)
	for i, l := range list {
		if l.key() == rec.key() {
			list[i] = rec
			_ = writeLinks(cfg, list)
			return
		}
	}
	_ = writeLinks(cfg, append(list, rec))
}

// Leftovers lists the ledger's links that no route in the plan wants any more.
func Leftovers(p *engine.Plan) []Leftover {
	wanted := map[string]bool{}
	for _, rt := range p.Routes {
		if rt.Provider != nil {
			wanted[routeRecord(rt).key()] = true
		}
	}
	var out []Leftover
	for _, l := range ReadLinks(p.Cfg) {
		if wanted[l.key()] {
			continue
		}
		lo := Leftover{LinkRecord: l}
		consumer := nodeByID(p, l.Consumer)
		switch {
		case consumer == nil:
			lo.Why = fmt.Sprintf("%s is no longer in this home, so the link went with it", l.Consumer)
		case nodeByID(p, l.Provider) == nil:
			lo.Why = fmt.Sprintf("%s is no longer in this home, but %s still has its %s settings", l.Provider, consumer.Component.Name, l.Kind)
		default:
			lo.Why = fmt.Sprintf("%s now uses another %s, but still has %s's settings", consumer.Component.Name, l.Kind, l.Provider)
		}
		if consumer != nil {
			lo.FixURL = engine.Expand(consumer.Component.Settings.URL, p.Vars(consumer, nil, nil))
		}
		out = append(out, lo)
	}
	return out
}

func nodeByID(p *engine.Plan, id string) *engine.Node {
	for _, n := range p.Nodes {
		if n.Component.ID == id {
			return n
		}
	}
	return nil
}

// Prune takes down the left-over links with their undo steps, and drops them from the ledger once done. A link
// whose consumer is gone is only dropped. Only run when the person asks (hemb apply --prune).
func Prune(ctx context.Context, p *engine.Plan, r *verbs.Runner, cat *catalog.Catalog, progress func(StepResult)) []StepResult {
	return pruneWhere(ctx, p, r, cat, progress, nil)
}

// undoneInProvider says whether a link of c is taken down in the program it leads to, not in c itself.
func undoneInProvider(c catalog.Component, l LinkRecord) bool {
	for _, n := range c.Needs {
		if n.Kind != l.Kind || n.Protocol != l.Protocol {
			continue
		}
		for _, s := range n.UndoSteps() {
			if s.On == "provider" {
				return true
			}
		}
	}
	return false
}

// pruneWhere is Prune for the left-over links only wants (nil: all of them).
func pruneWhere(ctx context.Context, p *engine.Plan, r *verbs.Runner, cat *catalog.Catalog, progress func(StepResult), only func(LinkRecord) bool) []StepResult {
	var out []StepResult
	emit := func(sr StepResult) {
		out = append(out, sr)
		if progress != nil {
			progress(sr)
		}
	}
	gone := map[string]bool{}
	for _, lo := range Leftovers(p) {
		if ctx.Err() != nil {
			break // stopped: the rest stay in the ledger, for the next time
		}
		if only != nil && !only(lo.LinkRecord) {
			continue
		}
		label := fmt.Sprintf("take down %s → %s %s", lo.Provider, lo.Consumer, lo.Kind)
		consumer := nodeByID(p, lo.Consumer)
		if consumer == nil && nodeByID(p, lo.Provider) != nil {
			// The consumer is gone, but a link made inside the provider (a *arr app on Prowlarr's list) stays there
			// until it's taken down.
			if c, ok := cat.Get(lo.Consumer); ok && undoneInProvider(c, lo.LinkRecord) {
				consumer = &engine.Node{Component: c, Instance: config.Instance{ID: c.ID}}
			}
		}
		if consumer == nil {
			gone[lo.key()] = true
			emit(StepResult{lo.Consumer, label, verbs.Outcome{Status: verbs.Done, Detail: lo.Why}})
			continue
		}
		var need *catalog.Need
		for _, n := range consumer.Component.Needs {
			if n.Kind == lo.Kind && n.Protocol == lo.Protocol {
				n := n
				need = &n
			}
		}
		steps := []catalog.Step(nil)
		if need != nil {
			steps = need.UndoSteps()
		}
		if len(steps) == 0 {
			emit(StepResult{lo.Consumer, label, verbs.Outcome{Status: verbs.Manual, Detail: "no undo steps for this link",
				URL: lo.FixURL, Text: fmt.Sprintf("In %s, remove the %s settings for %s.", consumer.Component.Name, lo.Kind, lo.Provider)}})
			continue
		}
		// The provider may be gone from the config: its name and address come from the ledger.
		provider := nodeByID(p, lo.Provider)
		if provider == nil {
			c, ok := cat.Get(lo.Provider)
			if !ok {
				c = catalog.Component{ID: lo.Provider, Name: lo.ProviderName}
			}
			provider = &engine.Node{Component: c, Host: lo.ProviderHost}
		}
		ep := catalog.Endpoint{Kind: lo.Kind, Protocol: lo.Protocol, Port: lo.ProviderPort}
		vars := p.Vars(consumer, provider, &ep)
		ok := true
		for _, s := range steps {
			if !s.Applies(vars) {
				continue
			}
			o := runStep(ctx, r, consumer.Component, s, label, vars)
			emit(StepResult{lo.Consumer, label, o})
			if o.Status != verbs.Done && o.Status != verbs.Planned {
				ok = false
				break
			}
		}
		if ok && !r.DryRun {
			gone[lo.key()] = true
		}
	}
	if len(gone) > 0 {
		var keep []LinkRecord
		for _, l := range ReadLinks(p.Cfg) {
			if !gone[l.key()] {
				keep = append(keep, l)
			}
		}
		_ = writeLinks(p.Cfg, keep)
	}
	return out
}
