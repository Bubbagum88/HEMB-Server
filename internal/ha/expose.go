package ha

import (
	"context"
	"path"
	"sort"
	"strings"
)

// Assist is the assistant id Home Assistant uses for its own voice assistant (Assist) in exposure settings.
const Assist = "conversation"

// IntegrationEntities lists the enabled entities an integration (platform) made whose id starts with
// entityDomain + "." (like "media_player"), sorted. Every entry of that integration counts.
func (ws *WS) IntegrationEntities(ctx context.Context, platform, entityDomain string) ([]string, error) {
	all, err := ws.Entities(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range all {
		if e.Platform == platform && e.DisabledBy == "" && strings.HasPrefix(e.EntityID, entityDomain+".") {
			out = append(out, e.EntityID)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Exposed lists which entities are exposed to an assistant (Assist: "conversation").
func (ws *WS) Exposed(ctx context.Context, assistant string) (map[string]bool, error) {
	var res struct {
		Exposed map[string]map[string]bool `json:"exposed_entities"`
	}
	if err := ws.Call(ctx, "homeassistant/expose_entity/list", nil, &res); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for id, by := range res.Exposed {
		if by[assistant] {
			out[id] = true
		}
	}
	return out, nil
}

// EnsureExposed makes Home Assistant expose these entities to an assistant, check-first: it changes only the
// ones that aren't exposed yet and returns them (none: nothing changed).
func (ws *WS) EnsureExposed(ctx context.Context, assistant string, ids []string) ([]string, error) {
	have, err := ws.Exposed(ctx, assistant)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, id := range ids {
		if !have[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	err = ws.Call(ctx, "homeassistant/expose_entity", map[string]any{
		"assistants": []string{assistant}, "entity_ids": missing, "should_expose": true,
	}, nil)
	if err != nil {
		return nil, err
	}
	return missing, nil
}

// EnsureHidden keeps these entities away from an assistant, check-first: it changes only the ones that are
// exposed and returns them (none: nothing changed).
func (ws *WS) EnsureHidden(ctx context.Context, assistant string, ids []string) ([]string, error) {
	have, err := ws.Exposed(ctx, assistant)
	if err != nil {
		return nil, err
	}
	var shown []string
	for _, id := range ids {
		if have[id] {
			shown = append(shown, id)
		}
	}
	if len(shown) == 0 {
		return nil, nil
	}
	err = ws.Call(ctx, "homeassistant/expose_entity", map[string]any{
		"assistants": []string{assistant}, "entity_ids": shown, "should_expose": false,
	}, nil)
	if err != nil {
		return nil, err
	}
	return shown, nil
}

// MatchingEntities lists the enabled entities an integration (platform) made whose id matches one of the
// patterns (path.Match, like "button.*_identify"), sorted.
func (ws *WS) MatchingEntities(ctx context.Context, platform string, patterns []string) ([]string, error) {
	all, err := ws.Entities(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range all {
		if e.Platform != platform || e.DisabledBy != "" {
			continue
		}
		for _, p := range patterns {
			if ok, _ := path.Match(p, e.EntityID); ok {
				out = append(out, e.EntityID)
				break
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// Features gives every entity's supported features (the supported_features attribute of its state), by entity
// id. Home Assistant keeps writing it while an entity is unavailable, from the last time it was seen.
func (ws *WS) Features(ctx context.Context) (map[string]int, error) {
	var states []struct {
		EntityID   string `json:"entity_id"`
		Attributes struct {
			SupportedFeatures int `json:"supported_features"`
		} `json:"attributes"`
	}
	if err := ws.Call(ctx, "get_states", nil, &states); err != nil {
		return nil, err
	}
	out := make(map[string]int, len(states))
	for _, st := range states {
		out[st.EntityID] = st.Attributes.SupportedFeatures
	}
	return out, nil
}
