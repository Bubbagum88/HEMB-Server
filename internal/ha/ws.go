package ha

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// A small WebSocket client (RFC 6455, text messages only) for Home Assistant's websocket API: some settings,
// like Assist pipelines and the entity registry, exist only there. Standard library only, like the rest of
// HEMB. It talks to one Home Assistant, one command at a time, and is closed after use: HEMB never keeps a
// connection open (checks are light and out of band).

const (
	wsGUID       = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	wsMaxMessage = 32 << 20 // the entity registry of a big home is a few MB

	opCont, opText, opClose, opPing, opPong = 0x0, 0x1, 0x8, 0x9, 0xA
)

// WS is an open, signed-in websocket connection to Home Assistant.
type WS struct {
	conn net.Conn
	br   *bufio.Reader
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
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("Home Assistant address %q isn't a full address", c.URL)
	}
	host := u.Host
	if u.Port() == "" {
		if u.Scheme == "https" {
			host += ":443"
		} else {
			host += ":80"
		}
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, fmt.Errorf("can't reach Home Assistant at %s: %v", c.URL, err)
	}
	if u.Scheme == "https" {
		tc := tls.Client(conn, &tls.Config{ServerName: u.Hostname()})
		if err := tc.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, fmt.Errorf("Home Assistant at %s: %v", c.URL, err)
		}
		conn = tc
	}
	ws := &WS{conn: conn, br: bufio.NewReader(conn)}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	} else {
		conn.SetDeadline(time.Now().Add(30 * time.Second))
	}
	if err := ws.handshake(u, strings.TrimRight(u.Path, "/")+"/api/websocket"); err != nil {
		conn.Close()
		return nil, err
	}
	if err := ws.auth(c.Token); err != nil {
		conn.Close()
		return nil, err
	}
	return ws, nil
}

func (ws *WS) handshake(u *url.URL, path string) error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	key := base64.StdEncoding.EncodeToString(nonce[:])
	req := "GET " + path + " HTTP/1.1\r\nHost: " + u.Host + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\n\r\n"
	if _, err := io.WriteString(ws.conn, req); err != nil {
		return err
	}
	resp, err := http.ReadResponse(ws.br, &http.Request{Method: "GET"})
	if err != nil {
		return fmt.Errorf("Home Assistant's websocket API didn't answer: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return fmt.Errorf("Home Assistant's websocket API answered %s (is %s Home Assistant?)", resp.Status, u.Host)
	}
	if resp.Header.Get("Sec-WebSocket-Accept") != acceptKey(key) {
		return errors.New("Home Assistant's websocket answer didn't match the request")
	}
	return nil
}

func acceptKey(key string) string {
	h := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(h[:])
}

func (ws *WS) auth(token string) error {
	var m struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if err := ws.readJSON(&m); err != nil || m.Type != "auth_required" {
		return fmt.Errorf("Home Assistant's websocket API didn't ask to sign in (%v %s)", err, m.Type)
	}
	if err := ws.writeJSON(map[string]string{"type": "auth", "access_token": token}); err != nil {
		return err
	}
	if err := ws.readJSON(&m); err != nil {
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
	if dl, ok := ctx.Deadline(); ok {
		ws.conn.SetDeadline(dl)
	}
	ws.id++
	msg := map[string]any{}
	for k, v := range fields {
		msg[k] = v
	}
	msg["id"], msg["type"] = ws.id, typ
	if err := ws.writeJSON(msg); err != nil {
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
		if err := ws.readJSON(&r); err != nil {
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
	ws.conn.SetDeadline(time.Now().Add(2 * time.Second))
	_ = writeFrame(ws.conn, opClose, []byte{0x03, 0xE8}, true) // 1000: normal closure
	return ws.conn.Close()
}

func (ws *WS) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeFrame(ws.conn, opText, b, true)
}

func (ws *WS) readJSON(v any) error {
	b, err := ws.readMessage()
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// readMessage reads one whole text message, answering pings and joining fragments.
func (ws *WS) readMessage() ([]byte, error) {
	var msg []byte
	for {
		fin, op, payload, err := readFrame(ws.br)
		if err != nil {
			return nil, err
		}
		switch op {
		case opPing:
			if err := writeFrame(ws.conn, opPong, payload, true); err != nil {
				return nil, err
			}
			continue
		case opPong:
			continue
		case opClose:
			return nil, errors.New("Home Assistant closed the connection")
		case opText, opCont:
			msg = append(msg, payload...)
			if len(msg) > wsMaxMessage {
				return nil, errors.New("Home Assistant sent a message too large to read")
			}
			if fin {
				return msg, nil
			}
		default:
			return nil, fmt.Errorf("unexpected websocket frame type %d", op)
		}
	}
}

// writeFrame writes one unfragmented frame. Clients must mask what they send (RFC 6455 5.3); servers must not.
func writeFrame(w io.Writer, op byte, payload []byte, mask bool) error {
	hdr := []byte{0x80 | op, 0}
	var mbit byte
	if mask {
		mbit = 0x80
	}
	switch n := len(payload); {
	case n < 126:
		hdr[1] = mbit | byte(n)
	case n <= 0xFFFF:
		hdr[1] = mbit | 126
		hdr = binary.BigEndian.AppendUint16(hdr, uint16(n))
	default:
		hdr[1] = mbit | 127
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	body := payload
	if mask {
		var key [4]byte
		if _, err := rand.Read(key[:]); err != nil {
			return err
		}
		hdr = append(hdr, key[:]...)
		body = make([]byte, len(payload))
		for i, b := range payload {
			body[i] = b ^ key[i%4]
		}
	}
	_, err := w.Write(append(hdr, body...))
	return err
}

// readFrame reads one frame, unmasking it if it is masked.
func readFrame(r *bufio.Reader) (fin bool, op byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return
	}
	fin, op = h[0]&0x80 != 0, h[0]&0x0F
	n := uint64(h[1] & 0x7F)
	switch n {
	case 126:
		var b [2]byte
		if _, err = io.ReadFull(r, b[:]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err = io.ReadFull(r, b[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if n > wsMaxMessage {
		return false, 0, nil, errors.New("Home Assistant sent a message too large to read")
	}
	var key [4]byte
	masked := h[1]&0x80 != 0
	if masked {
		if _, err = io.ReadFull(r, key[:]); err != nil {
			return
		}
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(r, payload); err != nil {
		return
	}
	if masked {
		for i := range payload {
			payload[i] ^= key[i%4]
		}
	}
	return
}
