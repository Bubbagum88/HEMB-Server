// Package ha is HEMB's one real API client: Home Assistant, where almost every route ends. It checks HA
// answers, lists integrations, and adds an integration through HA's own setup flow (the same flow the
// "Add integration" button runs), so HA validates the connection itself.
package ha

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	URL   string
	Token string
	HTTP  *http.Client
}

func New(url, token string) *Client {
	return &Client{URL: strings.TrimRight(url, "/"), Token: token, HTTP: &http.Client{Timeout: 20 * time.Second}}
}

func (c *Client) HasToken() bool { return c != nil && c.Token != "" }

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("can't reach Home Assistant at %s: %v", c.URL, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == 401:
		return errors.New("Home Assistant refused HEMB's token (make a new long-lived token)")
	case resp.StatusCode >= 300:
		return fmt.Errorf("Home Assistant %s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

// InternalURL is the address Home Assistant gives for itself on the home network (Settings > System > Network,
// "Local network"); empty when it guesses one. Devices like voice satellites fetch spoken replies from it.
func (c *Client) InternalURL(ctx context.Context) (string, error) {
	var cfg struct {
		InternalURL *string `json:"internal_url"`
	}
	if err := c.do(ctx, "GET", "/api/config", nil, &cfg); err != nil {
		return "", err
	}
	if cfg.InternalURL == nil {
		return "", nil
	}
	return *cfg.InternalURL, nil
}

// SetInternalURL changes that address (websocket config/core/update; there's no REST call for it).
func (c *Client) SetInternalURL(ctx context.Context, u string) error {
	ws, err := c.Dial(ctx)
	if err != nil {
		return err
	}
	defer ws.Close()
	return ws.Call(ctx, "config/core/update", map[string]any{"internal_url": u}, nil)
}

// SameURL says whether two addresses are the same place: case, a trailing slash and the scheme's own port
// (80, 443) don't count.
func SameURL(a, b string) bool {
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimRight(strings.TrimSpace(s), "/"))
		if strings.HasPrefix(s, "http://") {
			s = strings.TrimSuffix(s, ":80")
		} else if strings.HasPrefix(s, "https://") {
			s = strings.TrimSuffix(s, ":443")
		}
		return s
	}
	return norm(a) == norm(b)
}

func (c *Client) Ping(ctx context.Context) error {
	var r struct {
		Message string `json:"message"`
	}
	if err := c.do(ctx, "GET", "/api/", nil, &r); err != nil {
		return err
	}
	if r.Message == "" {
		return errors.New("that address answers, but not like Home Assistant")
	}
	return nil
}

type Entry struct {
	EntryID string `json:"entry_id"`
	Domain  string `json:"domain"`
	Title   string `json:"title"`
	State   string `json:"state"`
	// Reason is why Home Assistant couldn't set it up ("Failed to connect to ..."), when it couldn't.
	Reason string `json:"reason"`
	// SupportsReconfigure: the integration can be pointed at a new address in place (its Reconfigure menu item).
	SupportsReconfigure bool `json:"supports_reconfigure"`
}

// Broken says Home Assistant has the entry but can't set it up: the program it points at doesn't answer
// (setup_retry: HA keeps trying) or refused it (setup_error). A disabled entry isn't broken.
func (e Entry) Broken() bool { return e.State == "setup_retry" || e.State == "setup_error" }

// Entries lists the integrations set up in HA (only one domain if domain isn't empty).
func (c *Client) Entries(ctx context.Context, domain string) ([]Entry, error) {
	path := "/api/config/config_entries/entry"
	if domain != "" {
		path += "?domain=" + domain
	}
	var all []Entry
	if err := c.do(ctx, "GET", path, nil, &all); err != nil {
		return nil, err
	}
	var out []Entry
	for _, e := range all {
		if domain == "" || e.Domain == domain {
			out = append(out, e)
		}
	}
	return out, nil
}

type flowResult struct {
	Type       string            `json:"type"` // form, create_entry, abort
	FlowID     string            `json:"flow_id"`
	StepID     string            `json:"step_id"`
	Reason     string            `json:"reason"`
	Errors     map[string]string `json:"errors"`
	Title      string            `json:"title"`
	DataSchema []formField       `json:"data_schema"`
	// MenuOptions are a menu step's choices: a list of step ids, or step id to label.
	MenuOptions json.RawMessage `json:"menu_options"`
}

// MenuChoice is the data key that picks a menu step's option ("broker" in MQTT's add-on-or-broker menu on Home
// Assistant OS). It's never sent as a form field.
const MenuChoice = "_menu"

// offers says whether a menu's options include id.
func (r flowResult) offers(id string) bool {
	var list []string
	if json.Unmarshal(r.MenuOptions, &list) == nil {
		for _, o := range list {
			if o == id {
				return true
			}
		}
		return false
	}
	var named map[string]string
	_ = json.Unmarshal(r.MenuOptions, &named)
	_, ok := named[id]
	return ok
}

// formField is one field of a config-flow form. A section (type "expandable", Sonarr's collapsed "more options")
// holds fields of its own, sent as a nested object.
type formField struct {
	Name     string      `json:"name"`
	Required bool        `json:"required"`
	Type     string      `json:"type"`
	Schema   []formField `json:"schema"`
	Default  any         `json:"default"` // a required field with a default takes it when HEMB sends none
}

// fillForm picks the form's fields out of data. A section's fields come from the same data, so a manifest never
// needs to know how a program's form groups them; a section with nothing to fill is sent empty, and its fields
// keep their defaults. missing names a required field HEMB has no value for.
func fillForm(schema []formField, data map[string]any) (fields map[string]any, missing string) {
	fields = map[string]any{}
	for _, f := range schema {
		if f.Type == "expandable" {
			inner, m := fillForm(f.Schema, data)
			if m != "" {
				return nil, m
			}
			fields[f.Name] = inner
			continue
		}
		if v, ok := data[f.Name]; ok {
			fields[f.Name] = v
		} else if f.Required && f.Default == nil {
			return nil, f.Name
		}
	}
	return fields, ""
}

const alreadySetUp = "already set up in Home Assistant"

// ExternalCode is the data key for what HEMB answers an external sign-in step with. Some setups send the person
// to the program's own sign-in page, which hands Home Assistant a token as "code" (Music Assistant). When HEMB
// has the program's login it signs in itself and gives Home Assistant that token, the same way the page would.
const ExternalCode = "_code"

// ErrOtherServer means a reconfigure found another instance of the program at the new address (Home Assistant
// aborted with unique_id_mismatch): the entry can't follow it, a new entry is needed.
type ErrOtherServer struct{ Domain string }

func (e ErrOtherServer) Error() string {
	return fmt.Sprintf("the %s at the new address is another server than the one Home Assistant had", e.Domain)
}

// ErrNeedsPerson means HA wants something HEMB can't fill in (a login, a choice, a device button):
// the step becomes a manual one with a link to HA's integrations page.
type ErrNeedsPerson struct{ Why string }

func (e ErrNeedsPerson) Error() string { return e.Why }

// AddIntegration runs HA's setup flow for domain with the given fields. "Already configured" counts
// as success. Anything the flow asks that isn't in data is handed back as ErrNeedsPerson.
func (c *Client) AddIntegration(ctx context.Context, domain string, data map[string]any) (string, error) {
	var r flowResult
	if err := c.do(ctx, "POST", "/api/config/config_entries/flow", map[string]any{"handler": domain, "show_advanced_options": false}, &r); err != nil {
		return "", err
	}
	return c.drive(ctx, r, domain, data, true)
}

// Reconfigure points an existing entry at the data given, through the integration's own reconfigure flow (the
// entry's Reconfigure menu item), so its devices, entities and their names stay as they are. ErrOtherServer
// means the program at that address isn't the one the entry was made for.
func (c *Client) Reconfigure(ctx context.Context, entryID, domain string, data map[string]any) (string, error) {
	var r flowResult
	if err := c.do(ctx, "POST", "/api/config/config_entries/flow",
		map[string]any{"handler": domain, "show_advanced_options": false, "entry_id": entryID}, &r); err != nil {
		return "", err
	}
	msg, err := c.drive(ctx, r, domain, data, true)
	if err == nil && msg == alreadySetUp {
		// Home Assistant has a flow going for the server at the new address (its discovery card for it):
		// that server isn't the one this entry was made for, or HA wouldn't be offering it as new.
		return "", ErrOtherServer{domain}
	}
	return msg, err
}

// RemoveEntry deletes an integration entry from Home Assistant (its devices and entities go with it).
func (c *Client) RemoveEntry(ctx context.Context, entryID string) error {
	return c.do(ctx, "DELETE", "/api/config/config_entries/entry/"+entryID, nil, nil)
}

// drive answers a flow's steps from data until HA makes the entry or asks for something HEMB can't fill in.
// abortOnStop removes a flow HEMB started when it stops; a flow HA started itself (a discovered device) is left
// in place instead, so its card stays on HA's integrations page for the person to finish.
func (c *Client) drive(ctx context.Context, r flowResult, domain string, data map[string]any, abortOnStop bool) (string, error) {
	stop := func(flowID string) {
		if abortOnStop {
			c.abort(ctx, flowID)
		}
	}
	for step := 0; step < 6; step++ {
		switch r.Type {
		case "create_entry":
			return fmt.Sprintf("added %q to Home Assistant", r.Title), nil
		case "abort":
			switch r.Reason {
			case "already_configured", "already_configured_updates", "already_in_progress", "single_instance_allowed":
				return alreadySetUp, nil
			case "reconfigure_successful":
				return "pointed Home Assistant's entry at the new address", nil
			case "unique_id_mismatch":
				return "", ErrOtherServer{domain}
			}
			return "", ErrNeedsPerson{fmt.Sprintf("Home Assistant stopped the %s setup: %s", domain, r.Reason)}
		case "menu":
			choice, _ := data[MenuChoice].(string)
			if choice == "" || !r.offers(choice) {
				stop(r.FlowID)
				return "", ErrNeedsPerson{fmt.Sprintf("Home Assistant's %s setup asks you to choose (%s step)", domain, r.StepID)}
			}
			id := r.FlowID
			r = flowResult{}
			if err := c.do(ctx, "POST", "/api/config/config_entries/flow/"+id, map[string]any{"next_step_id": choice}, &r); err != nil {
				stop(id)
				return "", err
			}
		case "form":
			fields, missing := fillForm(r.DataSchema, data)
			if missing != "" {
				stop(r.FlowID)
				return "", ErrNeedsPerson{fmt.Sprintf("Home Assistant's %s setup asks for %q, which needs you", domain, missing)}
			}
			if len(r.Errors) > 0 {
				stop(r.FlowID)
				return "", ErrNeedsPerson{fmt.Sprintf("Home Assistant couldn't connect: %v", r.Errors)}
			}
			id := r.FlowID
			r = flowResult{}
			if err := c.do(ctx, "POST", "/api/config/config_entries/flow/"+id, fields, &r); err != nil {
				stop(id)
				return "", err
			}
			if r.Type == "form" && len(r.Errors) > 0 {
				stop(r.FlowID)
				return "", ErrNeedsPerson{fmt.Sprintf("Home Assistant couldn't connect: %v", r.Errors)}
			}
		case "external":
			// a sign-in page of the program's own: HEMB answers it with a token when it could sign in itself
			code, _ := data[ExternalCode].(string)
			if code == "" {
				stop(r.FlowID)
				return "", ErrNeedsPerson{fmt.Sprintf("Home Assistant's %s setup asks you to sign in to the program", domain)}
			}
			id := r.FlowID
			r = flowResult{}
			if err := c.do(ctx, "POST", "/api/config/config_entries/flow/"+id, map[string]any{"code": code}, &r); err != nil {
				stop(id)
				return "", err
			}
			if r.Type == "external_done" {
				// what the page does next: ask the flow for its next step
				r = flowResult{}
				if err := c.do(ctx, "GET", "/api/config/config_entries/flow/"+id, nil, &r); err != nil {
					stop(id)
					return "", err
				}
			}
		default:
			stop(r.FlowID)
			return "", ErrNeedsPerson{fmt.Sprintf("Home Assistant's %s setup needs you (%s step)", domain, r.Type)}
		}
	}
	stop(r.FlowID)
	return "", ErrNeedsPerson{fmt.Sprintf("Home Assistant's %s setup has more steps than HEMB fills in", domain)}
}

func (c *Client) abort(ctx context.Context, flowID string) {
	if flowID != "" {
		_ = c.do(ctx, "DELETE", "/api/config/config_entries/flow/"+flowID, nil, nil)
	}
}

// CheckConfig asks Home Assistant to check its configuration files (the "Check configuration" button). It
// answers whether they are valid and, when not, Home Assistant's errors.
func (c *Client) CheckConfig(ctx context.Context) (valid bool, errs string, err error) {
	var r struct {
		Result string `json:"result"`
		Errors string `json:"errors"`
	}
	if err := c.do(ctx, "POST", "/api/config/core/check_config", nil, &r); err != nil {
		return false, "", err
	}
	return r.Result == "valid", r.Errors, nil
}

// ReloadAll reloads every part of Home Assistant's YAML configuration that can be reloaded without a restart
// (the homeassistant.reload_all action): automations, scripts, templates, helpers and the rest.
func (c *Client) ReloadAll(ctx context.Context) error {
	return c.do(ctx, "POST", "/api/services/homeassistant/reload_all", map[string]any{}, nil)
}
