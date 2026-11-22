// Package adopt takes over a voice assistant that was set up before HEMB (docs/voice-adopt.md). It reads what
// Home Assistant already runs (its Assist pipelines, the integrations behind each engine, the ESPHome devices),
// records it in hemb.json and a snapshot beside it, and changes nothing in Home Assistant. Programs are only
// recognized by asking them, at addresses the person gives; nothing on the network is scanned.
package adopt

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/paths"
)

// HA is what adopt reads from Home Assistant: the pipelines and entity registry (websocket) and the
// integration entries (REST). Source joins the real client and connection.
type HA interface {
	Pipelines(ctx context.Context) ([]ha.Pipeline, string, error)
	Entities(ctx context.Context) ([]ha.RegistryEntity, error)
	Entries(ctx context.Context, domain string) ([]ha.Entry, error)
}

// Source is a Home Assistant client and an open websocket to it.
type Source struct {
	C  *ha.Client
	WS *ha.WS
}

func (s Source) Pipelines(ctx context.Context) ([]ha.Pipeline, string, error) {
	return s.WS.Pipelines(ctx)
}
func (s Source) Entities(ctx context.Context) ([]ha.RegistryEntity, error) { return s.WS.Entities(ctx) }
func (s Source) Entries(ctx context.Context, domain string) ([]ha.Entry, error) {
	return s.C.Entries(ctx, domain)
}

// Engine is one engine a pipeline uses, and the integration entry that made it.
type Engine struct {
	Role       string `json:"role"`   // stt, tts, agent, wake
	Entity     string `json:"entity"` // stt.parakeet, conversation.claude
	Platform   string `json:"platform,omitempty"`
	EntryID    string `json:"entry_id,omitempty"`
	EntryTitle string `json:"entry_title,omitempty"` // for Wyoming: the name the service gives itself
}

// Inventory is the voice setup Home Assistant runs now. It holds names and ids only: no keys, no tokens.
type Inventory struct {
	Taken     string        `json:"taken"`
	Pipelines []ha.Pipeline `json:"pipelines"`
	Preferred string        `json:"preferred"` // the preferred pipeline's id
	Engines   []Engine      `json:"engines"`   // every engine any pipeline uses
	Wyoming   []ha.Entry    `json:"wyoming"`   // Wyoming services Home Assistant is linked to
	ESPHome   []ha.Entry    `json:"esphome"`   // ESPHome devices (voice satellites like a rooted Echo)
}

// Read takes the inventory. It only lists; it never changes anything in Home Assistant.
func Read(ctx context.Context, h HA) (Inventory, error) {
	inv := Inventory{Taken: time.Now().UTC().Format(time.RFC3339)}
	var err error
	if inv.Pipelines, inv.Preferred, err = h.Pipelines(ctx); err != nil {
		return inv, fmt.Errorf("reading the Assist pipelines: %w", err)
	}
	ents, err := h.Entities(ctx)
	if err != nil {
		return inv, fmt.Errorf("reading the entity registry: %w", err)
	}
	entries, err := h.Entries(ctx, "")
	if err != nil {
		return inv, fmt.Errorf("reading the integrations: %w", err)
	}
	title := map[string]string{}
	for _, e := range entries {
		title[e.EntryID] = e.Title
		switch e.Domain {
		case "wyoming":
			inv.Wyoming = append(inv.Wyoming, e)
		case "esphome":
			inv.ESPHome = append(inv.ESPHome, e)
		}
	}
	byID := map[string]ha.RegistryEntity{}
	for _, e := range ents {
		byID[e.EntityID] = e
	}
	seen := map[string]bool{}
	add := func(role, id string) {
		if id == "" || seen[role+" "+id] {
			return
		}
		seen[role+" "+id] = true
		en := Engine{Role: role, Entity: id}
		if r, ok := byID[id]; ok {
			en.Platform, en.EntryID, en.EntryTitle = r.Platform, r.ConfigEntryID, title[r.ConfigEntryID]
		} else if id == "conversation.home_assistant" {
			en.Platform = "homeassistant" // the built-in agent has no registry entry
		}
		inv.Engines = append(inv.Engines, en)
	}
	for _, p := range inv.Pipelines {
		add("stt", p.STTEngine)
		add("tts", p.TTSEngine)
		add("agent", p.ConversationEngine)
		add("wake", p.WakeWordEntity)
	}
	sort.SliceStable(inv.Engines, func(i, j int) bool { return inv.Engines[i].Role < inv.Engines[j].Role })
	return inv, nil
}

// Pipeline returns the pipeline named name, or the preferred one when name is empty.
func (inv Inventory) Pipeline(name string) (ha.Pipeline, bool) {
	for _, p := range inv.Pipelines {
		if (name == "" && p.ID == inv.Preferred) || (name != "" && p.Name == name) {
			return p, true
		}
	}
	return ha.Pipeline{}, false
}

// Engine returns the engine behind an entity in a role.
func (inv Inventory) Engine(role, entity string) (Engine, bool) {
	for _, e := range inv.Engines {
		if e.Role == role && e.Entity == entity {
			return e, true
		}
	}
	return Engine{}, false
}

// Speech lists the Wyoming services the pipeline's speech-to-text and voice come from (one entry can do both,
// like the Echo speech bridge). These are the programs the person is asked to point at.
func (inv Inventory) Speech(p ha.Pipeline) []Engine {
	var out []Engine
	seen := map[string]bool{}
	for _, role := range []string{"stt", "tts", "wake"} {
		id := map[string]string{"stt": p.STTEngine, "tts": p.TTSEngine, "wake": p.WakeWordEntity}[role]
		e, ok := inv.Engine(role, id)
		if !ok || e.Platform != "wyoming" || seen[e.EntryID] {
			continue
		}
		seen[e.EntryID] = true
		out = append(out, e)
	}
	return out
}

// Program is a program the person pointed HEMB at, recognized by asking it.
type Program struct {
	Component string // catalog id: echo-stt, wyoming-whisper, echo-dot
	Host      string
	Port      int      // 0: the component's usual port
	Kind      string   // the provides kind whose port it is (stt, satellite), for a moved port
	Roles     []string // what the pipeline uses it for (stt, tts, wake): Home Assistant is pointed at it for these
}

// Record writes what was adopted into the config: the programs (connected, never installed: they keep
// running where they are), the voice answers, and the pipeline HEMB keeps from now on. It returns what it
// did, in plain words.
func Record(cfg *config.Config, cat *catalog.Catalog, inv Inventory, p ha.Pipeline, progs []Program) []string {
	var did []string
	agent, _ := inv.Engine("agent", p.ConversationEngine)
	ad := &config.AdoptedPipeline{Name: p.Name, Agent: p.ConversationEngine, AgentPlatform: agent.Platform,
		Preferred: p.ID == inv.Preferred, At: time.Now().Format("2006-01-02")}
	if cfg.Voice == nil {
		cfg.Voice = &config.Voice{}
	}
	v := cfg.Voice
	switch {
	case ad.CloudAgent() && v.Want != "cloud-ok":
		v.Want = "cloud-ok"
		did = append(did, fmt.Sprintf("voice: cloud help allowed, because the %s is a cloud service", agentName(ad)))
	case v.Want != "local" && v.Want != "cloud-ok":
		v.Want = "local"
		did = append(did, "voice: on, fully local")
	}
	if v.Language == "" && p.Language != "" {
		v.Language = p.Language
	}
	v.Adopted = ad
	did = append(did, fmt.Sprintf("keeps your Assist pipeline %q with %s; HEMB won't make its own", p.Name, agentName(ad)))

	have := map[string]int{}
	for i, in := range cfg.Components {
		have[in.ID] = i
	}
	if _, ok := have["home-assistant"]; !ok {
		host := cfg.HA.URL
		if u, err := url.Parse(cfg.HA.URL); err == nil && u.Hostname() != "" {
			host = u.Hostname()
		}
		cfg.Components = append(cfg.Components, config.Instance{ID: "home-assistant", Host: host})
		have["home-assistant"] = len(cfg.Components) - 1
		did = append(did, "home-assistant at "+host+": connected where it runs")
	}
	for _, pr := range progs {
		inst := config.Instance{ID: pr.Component, Host: pr.Host}
		if want := usualPorts(cat, pr.Component); pr.Port != 0 && pr.Kind != "" && want[pr.Kind] != pr.Port {
			inst.Ports = map[string]int{}
			for kind, port := range want {
				if port == want[pr.Kind] {
					inst.Ports[kind] = pr.Port // every endpoint on the same usual port moved with it
				}
			}
		}
		if i, ok := have[pr.Component]; ok {
			old := cfg.Components[i]
			if old.Install {
				did = append(did, fmt.Sprintf("%s: your config already installs one here; left as it is, so check which copy you want", pr.Component))
				continue
			}
			old.Host, old.Ports = inst.Host, inst.Ports
			cfg.Components[i] = old
			did = append(did, fmt.Sprintf("%s: address updated to %s", pr.Component, pr.Host))
			continue
		}
		cfg.Components = append(cfg.Components, inst)
		have[inst.ID] = len(cfg.Components) - 1
		did = append(did, fmt.Sprintf("%s at %s: connected where it runs (HEMB doesn't reinstall it)", pr.Component, pr.Host))
		if pr.Component == "echo-dot" && !contains(v.Devices, "echo") {
			v.Devices = append(v.Devices, "echo")
		}
	}
	// The agent, when the catalog knows its integration (Anthropic): connected, so a rebuilt Home Assistant gets it
	// back. Its key stays in Home Assistant; HEMB only needs one (hemb options) to set up a new Home Assistant.
	if id := agentComponent(cat, ad.AgentPlatform); id != "" {
		if _, ok := have[id]; !ok {
			cfg.Components = append(cfg.Components, config.Instance{ID: id}) // a cloud service: its check names its address
			have[id] = len(cfg.Components) - 1
			did = append(did, id+": the agent, connected through Home Assistant (its key stays there)")
		}
	}
	// Point Home Assistant's speech needs at the adopted programs, so another engine in the config isn't picked.
	hi := have["home-assistant"]
	for _, pr := range progs {
		for _, role := range pr.Roles {
			if role != "stt" && role != "tts" && role != "wake" {
				continue
			}
			use := map[string]string{}
			for k, x := range cfg.Components[hi].Use {
				use[k] = x
			}
			use[role] = pr.Component
			cfg.Components[hi].Use = use
		}
	}
	return did
}

// agentComponent is the catalog component that provides a conversation agent through this Home Assistant
// integration, or "".
func agentComponent(cat *catalog.Catalog, platform string) string {
	if platform == "" {
		return ""
	}
	for _, c := range cat.List {
		for _, p := range c.Provides {
			if p.Kind == "agent" && p.Protocol == platform {
				return c.ID
			}
		}
	}
	return ""
}

// usualPorts is each provided kind's usual port.
func usualPorts(cat *catalog.Catalog, id string) map[string]int {
	out := map[string]int{}
	if c, ok := cat.Get(id); ok {
		for _, p := range c.Provides {
			out[p.Kind] = p.Port
		}
	}
	return out
}

func agentName(a *config.AdoptedPipeline) string {
	if a.AgentPlatform == "" || a.AgentPlatform == "homeassistant" {
		return "agent " + a.Agent
	}
	return fmt.Sprintf("agent %s (%s)", a.Agent, a.AgentPlatform)
}

// SnapshotPath is where the inventory is kept: beside the install ledger, in HEMB's state folder.
func SnapshotPath(cfg config.Config) string {
	return filepath.Join(paths.State(cfg.Path()), "voice-adopted.json")
}

// Save writes the inventory, so the pipeline can be put back or rebuilt elsewhere. It holds no secrets.
func Save(cfg config.Config, inv Inventory) (string, error) {
	b, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		return "", err
	}
	p := SnapshotPath(cfg)
	return p, atomicfile.Write(p, append(b, '\n'), 0o600)
}

// Describe is the pipeline in one line per engine, for the person to confirm.
func Describe(inv Inventory, p ha.Pipeline) []string {
	line := func(label, role, id string) string {
		if id == "" {
			return label + ": none"
		}
		e, _ := inv.Engine(role, id)
		s := label + ": " + id
		var from []string
		if e.EntryTitle != "" {
			from = append(from, e.EntryTitle)
		}
		if e.Platform != "" {
			from = append(from, e.Platform)
		}
		if len(from) > 0 {
			s += " (" + strings.Join(from, ", ") + ")"
		}
		return s
	}
	out := []string{
		line("Speech-to-text", "stt", p.STTEngine),
		line("Voice", "tts", p.TTSEngine),
	}
	if p.TTSVoice != "" {
		out[1] += ", voice " + p.TTSVoice
	}
	out = append(out, line("Agent", "agent", p.ConversationEngine))
	if p.WakeWordEntity != "" {
		out = append(out, line("Wake word", "wake", p.WakeWordEntity))
	}
	out = append(out, "Language: "+p.Language)
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
