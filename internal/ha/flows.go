package ha

import (
	"context"
	"errors"
	"sort"
)

// Discovered is a setup card Home Assistant made by itself: it found a device on the network (by zeroconf,
// SSDP, DHCP and so on) and is waiting for someone to press Configure on its integrations page.
type Discovered struct {
	FlowID   string `json:"flow_id"`
	Domain   string `json:"domain"` // the integration, like "cast" or "dlna_dmr"
	Source   string `json:"source"` // how HA found it: zeroconf, ssdp, dhcp, homekit, ...
	Name     string `json:"name"`   // what the device calls itself, when HA's card says
	Step     string `json:"step"`   // the flow's current step, like "confirm"
	UniqueID string `json:"-"`      // HA's id for the device, used to tell two cards apart
}

// DiscoveredFlows lists the cards Home Assistant found by itself and nobody has finished: its own
// "config_entries/flow/progress" command, the list behind the Discovered section of Settings > Devices &
// services. Flows a person started, and reconfigure flows, are not in it.
func (ws *WS) DiscoveredFlows(ctx context.Context) ([]Discovered, error) {
	var raw []struct {
		FlowID  string `json:"flow_id"`
		Handler string `json:"handler"`
		StepID  string `json:"step_id"`
		Context struct {
			Source            string         `json:"source"`
			UniqueID          string         `json:"unique_id"`
			TitlePlaceholders map[string]any `json:"title_placeholders"`
		} `json:"context"`
	}
	if err := ws.Call(ctx, "config_entries/flow/progress", nil, &raw); err != nil {
		return nil, err
	}
	var out []Discovered
	for _, f := range raw {
		name, _ := f.Context.TitlePlaceholders["name"].(string)
		out = append(out, Discovered{
			FlowID: f.FlowID, Domain: f.Handler, Source: f.Context.Source, Name: name, Step: f.StepID,
			UniqueID: f.Context.UniqueID,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Domain != out[j].Domain {
			return out[i].Domain < out[j].Domain
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// FinishDiscovered presses Configure on a card Home Assistant found by itself: it reads the flow's current step
// and answers it the way the integrations page would (most discovered devices ask only "set up this device?").
// When the flow asks for anything else (a PIN shown on a TV, a choice), the card is left in HA for the person
// and the error says what it wants. "Already configured" is success.
func (c *Client) FinishDiscovered(ctx context.Context, flowID, domain string) (string, error) {
	if flowID == "" {
		return "", errors.New("no Home Assistant flow named")
	}
	var r flowResult
	if err := c.do(ctx, "GET", "/api/config/config_entries/flow/"+flowID, nil, &r); err != nil {
		return "", err
	}
	if r.Type == "" {
		r.Type = "form" // HA's GET answers the current step; a form is the only kind a discovered card waits on
	}
	return c.drive(ctx, r, domain, map[string]any{}, false)
}

// IgnoreDiscovered does what the card's "Ignore" button does: HA stops offering that device (it can be
// un-ignored from the integrations page's ignored list).
func (ws *WS) IgnoreDiscovered(ctx context.Context, flowID, title string) error {
	return ws.Call(ctx, "config_entries/ignore_flow", map[string]any{"flow_id": flowID, "title": title}, nil)
}
