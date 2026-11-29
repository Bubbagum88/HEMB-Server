package ha

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// A WebSocket client for Home Assistant's websocket API: some settings, like Assist pipelines and the entity
// registry, exist only there. The WebSocket protocol itself (RFC 6455: framing, masking, pings, close) is
// github.com/coder/websocket. It talks to one Home Assistant, one command at a time, and is closed after use:
// HEMB never keeps a connection open (checks are light and out of band).

const (
	wsMaxMessage = 32 << 20 // the entity registry of a big home is a few MB
	wsTimeout    = 30 * time.Second
)

// WS is an open, signed-in websocket connection to Home Assistant.
type WS struct {
	conn *websocket.Conn
	id   int
}

// ErrCommand is Home Assistant's answer when a command fails (like not_found or invalid_format).
type ErrCommand struct {
	Type, Code, Message string
}

func (e ErrCommand) Error() string {
	return fmt.Sprintf("Home Assistant %s: %s (%s)", e.Type, e.Message, e.Code)
}

// Dial opens Home Assistant's websocket API (/api/websocket) and signs in with the token.
func (c *Client) Dial(ctx context.Context) (*WS, error) {
	u, err := url.Parse(c.URL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("Home Assistant address %q isn't a full address", c.URL)
	}
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	wsURL := *u
	wsURL.Scheme = map[string]string{"http": "ws", "https": "wss"}[u.Scheme]
	wsURL.Path = strings.TrimRight(u.Path, "/") + "/api/websocket"
	conn, resp, err := websocket.Dial(ctx, wsURL.String(), &websocket.DialOptions{HTTPClient: &http.Client{Timeout: 10 * time.Second}})
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			return nil, fmt.Errorf("Home Assistant's websocket API answered %s (is %s Home Assistant?)", resp.Status, u.Host)
		}
		return nil, fmt.Errorf("can't reach Home Assistant at %s: %v", c.URL, err)
	}
	conn.SetReadLimit(wsMaxMessage)
	ws := &WS{conn: conn}
	if err := ws.auth(ctx, c.Token); err != nil {
		_ = conn.CloseNow() // the sign-in error is the one to report
		return nil, err
	}
	return ws, nil
}

// withTimeout gives ctx a deadline when it has none, so a silent Home Assistant can't hang HEMB.
func withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, wsTimeout)
}

func (ws *WS) auth(ctx context.Context, token string) error {
	var m struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if err := ws.readJSON(ctx, &m); err != nil || m.Type != "auth_required" {
		return fmt.Errorf("Home Assistant's websocket API didn't ask to sign in (%v %s)", err, m.Type)
	}
	if err := ws.writeJSON(ctx, map[string]string{"type": "auth", "access_token": token}); err != nil {
		return err
	}
	if err := ws.readJSON(ctx, &m); err != nil {
		return err
	}
	if m.Type != "auth_ok" {
		return errors.New("Home Assistant refused HEMB's token (make a new long-lived token)")
	}
	return nil
}

// Call sends one command and decodes its result into out (nil: ignore it). Events and other messages that
// arrive meanwhile are skipped.
func (ws *WS) Call(ctx context.Context, typ string, fields map[string]any, out any) error {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	ws.id++
	msg := map[string]any{}
	for k, v := range fields {
		msg[k] = v
	}
	msg["id"], msg["type"] = ws.id, typ
	if err := ws.writeJSON(ctx, msg); err != nil {
		return err
	}
	for {
		var r struct {
			ID      int             `json:"id"`
			Type    string          `json:"type"`
			Success bool            `json:"success"`
			Result  json.RawMessage `json:"result"`
			Error   *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := ws.readJSON(ctx, &r); err != nil {
			return fmt.Errorf("Home Assistant %s: %v", typ, err)
		}
		if r.ID != ws.id || r.Type != "result" {
			continue
		}
		if !r.Success {
			e := ErrCommand{Type: typ, Code: "unknown_error"}
			if r.Error != nil {
				e.Code, e.Message = r.Error.Code, r.Error.Message
			}
			return e
		}
		if out == nil || len(r.Result) == 0 {
			return nil
		}
		return json.Unmarshal(r.Result, out)
	}
}

// Close says goodbye and closes the connection.
func (ws *WS) Close() error {
	return ws.conn.Close(websocket.StatusNormalClosure, "")
}

func (ws *WS) writeJSON(ctx context.Context, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return ws.conn.Write(ctx, websocket.MessageText, b)
}

// readJSON reads one text message (the library answers pings and joins fragments meanwhile).
func (ws *WS) readJSON(ctx context.Context, v any) error {
	for {
		typ, b, err := ws.conn.Read(ctx)
		switch {
		case websocket.CloseStatus(err) == websocket.StatusMessageTooBig || err != nil && strings.Contains(err.Error(), "read limited"):
			return errors.New("Home Assistant sent a message too large to read")
		case websocket.CloseStatus(err) != -1:
			return errors.New("Home Assistant closed the connection")
		case err != nil:
			return err
		case typ != websocket.MessageText:
			continue
		}
		return json.Unmarshal(b, v)
	}
}
