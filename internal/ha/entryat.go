package ha

import (
	"context"
	"net"
	"net/url"
	"strings"
)

// EntryAt finds the working entry of an integration that is for the program at host and port. Some integrations
// (Sonarr, Radarr, NZBGet) accept the same program a second time instead of answering "already configured", and
// name their entries after the program, not its address, so the entry list alone can't tell. Home Assistant's
// device list can: a program's device carries the address of its web page. An integration that gives its device
// none is matched by the entry's title, when that is the host. Nil when there's no such entry.
func (c *Client) EntryAt(ctx context.Context, domain, host, port string) (*Entry, error) {
	entries, err := c.Entries(ctx, domain)
	if err != nil {
		return nil, err
	}
	loaded := map[string]Entry{}
	for _, e := range entries {
		if e.State == "loaded" {
			loaded[e.EntryID] = e
		}
	}
	if len(loaded) == 0 {
		return nil, nil
	}
	ws, err := c.Dial(ctx)
	if err != nil {
		return nil, err
	}
	defer ws.Close()
	var devices []struct {
		Entries []string `json:"config_entries"`
		Page    *string  `json:"configuration_url"`
	}
	if err := ws.Call(ctx, "config/device_registry/list", nil, &devices); err != nil {
		return nil, err
	}
	hasPage := map[string]bool{}
	for _, d := range devices {
		if d.Page == nil || *d.Page == "" {
			continue
		}
		for _, id := range d.Entries {
			e, ours := loaded[id]
			if !ours {
				continue
			}
			if servesAt(*d.Page, host, port) {
				return &e, nil
			}
			hasPage[id] = true
		}
	}
	for _, e := range entries {
		if _, ok := loaded[e.EntryID]; ok && !hasPage[e.EntryID] && strings.EqualFold(e.Title, host) {
			return &e, nil
		}
	}
	return nil, nil
}

// servesAt says whether a page's address is on this host and port.
func servesAt(page, host, port string) bool {
	u, err := url.Parse(page)
	if err != nil || u.Host == "" {
		return false
	}
	p := u.Port()
	if p == "" {
		p = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return strings.EqualFold(net.JoinHostPort(u.Hostname(), p), net.JoinHostPort(host, port))
}

// Reload has Home Assistant set an entry up again now, instead of at its next retry (up to minutes away).
func (c *Client) Reload(ctx context.Context, entryID string) error {
	return c.do(ctx, "POST", "/api/config/config_entries/entry/"+entryID+"/reload", nil, nil)
}
