// Package proxmox reads a Proxmox VE host or cluster through its API and turns what it reads into rules for placing
// guests (docs/proxmox.md), and makes the planned guests: LXC containers with HEMB's agent, and VMs from ready-made disks.
package proxmox

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client talks to one Proxmox node's API with an API token. Proxmox uses a self-signed certificate, so the client
// accepts only the certificate whose fingerprint was confirmed by the person when connecting.
type Client struct {
	BaseURL     string // https://192.168.1.50:8006
	TokenID     string // user@realm!name
	Secret      string
	Fingerprint string // "sha256:<hex>" of the node's certificate
	HTTP        *http.Client
}

// Fingerprint is "sha256:<hex>" of a certificate's DER bytes (the colon-separated form Proxmox shows under
// Node > System > Certificates is the same hex, see FormatFingerprint).
func Fingerprint(der []byte) string {
	s := sha256.Sum256(der)
	return "sha256:" + hex.EncodeToString(s[:])
}

// FormatFingerprint writes a fingerprint the way Proxmox's web page does: AB:CD:...
func FormatFingerprint(fp string) string {
	h := strings.ToUpper(strings.TrimPrefix(fp, "sha256:"))
	var b strings.Builder
	for i := 0; i < len(h); i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(h[i:min(i+2, len(h))])
	}
	return b.String()
}

// NormalizeFingerprint accepts "sha256:abcd...", "AB:CD:..." or plain hex and returns "sha256:<lower hex>".
func NormalizeFingerprint(s string) (string, error) {
	h := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "sha256:"))
	h = strings.ReplaceAll(h, ":", "")
	if b, err := hex.DecodeString(h); err != nil || len(b) != sha256.Size {
		return "", fmt.Errorf("%q is not a SHA-256 fingerprint", s)
	}
	return "sha256:" + h, nil
}

// NormalizeURL makes "192.168.1.50" or "pve1.lan:8006" into https://host:8006, the API's usual address.
func NormalizeURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%q is not an address", s)
	}
	if u.Scheme != "https" {
		return "", errors.New("the Proxmox API is only on https")
	}
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), "8006")
	}
	u.Path = strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), "/api2/json")
	return strings.TrimSuffix(u.String(), "/"), nil
}

func pinnedTransport(fp string) *http.Transport {
	return &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, // replaced by the fingerprint check below
			MinVersion:         tls.VersionTLS12,
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 {
					return errors.New("the Proxmox host sent no certificate")
				}
				if fp == "" {
					return nil // only for PeerFingerprint, which reads it without sending anything
				}
				if got := Fingerprint(cs.PeerCertificates[0].Raw); got != fp {
					return fmt.Errorf("the Proxmox certificate changed (now %s): if its certificate was renewed, run hemb proxmox connect again; otherwise something else answers at that address", FormatFingerprint(got)[:23])
				}
				return nil
			},
		},
		Proxy: nil, // Proxmox is on the home network: never through a proxy
	}
}

// PeerFingerprint connects once and returns the certificate the host shows, so the person can compare it with the
// one on the Proxmox web page before anything (the token) is sent.
func PeerFingerprint(ctx context.Context, baseURL string) (string, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	d := tls.Dialer{Config: pinnedTransport("").TLSClientConfig}
	conn, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	cs := conn.(*tls.Conn).ConnectionState()
	if len(cs.PeerCertificates) == 0 {
		return "", errors.New("the Proxmox host sent no certificate")
	}
	return Fingerprint(cs.PeerCertificates[0].Raw), nil
}

func (c *Client) client() *http.Client {
	if c.HTTP == nil {
		c.HTTP = &http.Client{Transport: pinnedTransport(c.Fingerprint), Timeout: 20 * time.Second}
	}
	return c.HTTP
}

// APIError is an answer other than 2xx.
type APIError struct {
	Status int
	Path   string
	Msg    string
}

func (e *APIError) Error() string {
	switch e.Status {
	case http.StatusUnauthorized:
		return "Proxmox refused the token (check the token ID and secret: hemb proxmox connect)"
	case http.StatusForbidden:
		return fmt.Sprintf("the token isn't allowed %s (%s): reading needs the PVEAuditor role on /, creating guests PVEAdmin (docs/proxmox.md)", e.Path, e.Msg)
	}
	if e.Msg != "" {
		return fmt.Sprintf("Proxmox %s: %d %s", e.Path, e.Status, e.Msg)
	}
	return fmt.Sprintf("Proxmox %s: %d", e.Path, e.Status)
}

// RetryWait is the first wait before a read is tried again (doubled each time); tests make it short.
var RetryWait = time.Second

// Get reads one API path (like "/nodes") and decodes its "data" into out. A read that fails on the way (the
// network blinked, the node's proxy restarted, a 5xx) is tried up to three times with growing waits: reading
// changes nothing, so trying again is safe. Writes are never repeated here; their callers check first.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	wait := RetryWait
	for try := 1; ; try++ {
		err := c.do(ctx, http.MethodGet, path, nil, out)
		if err == nil || try == 3 || !transient(err) || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
		wait *= 2
	}
}

// transient: worth trying again: the connection broke, a gateway answered for a node it couldn't reach (502 to
// 504), or Proxmox's own proxy lost the node behind it (595, 596). Proxmox answers 500 for plain refusals ("does
// not exist"), so those, 4xx and answers HEMB can't read aren't tried again.
func transient(err error) bool {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Status == 502 || ae.Status == 503 || ae.Status == 504 || ae.Status == 595 || ae.Status == 596
	}
	// the connection itself: refused, reset, timed out, cut off. A certificate that isn't the pinned one is not.
	var op *net.OpError
	var ne net.Error
	return errors.As(err, &op) || (errors.As(err, &ne) && ne.Timeout()) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
}

// Post sends a form to one API path (creating a guest, starting it) and decodes its "data" (often a task ID) into out.
func (c *Client) Post(ctx context.Context, path string, form url.Values, out any) error {
	return c.do(ctx, http.MethodPost, path, form, out)
}

func (c *Client) do(ctx context.Context, method, path string, form url.Values, out any) error {
	if c.Fingerprint == "" {
		return errors.New("no Proxmox certificate fingerprint: run hemb proxmox connect")
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+"/api2/json"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "PVEAPIToken="+c.TokenID+"="+c.Secret)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return decode(resp, path, out)
}

// decode reads an API answer: its "data" into out, or the reason Proxmox refused.
func decode(resp *http.Response, path string, out any) error {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	var env struct {
		Data    json.RawMessage   `json:"data"`
		Errors  map[string]string `json:"errors"`
		Message string            `json:"message"` // some answers carry the reason here, not only in the status line
	}
	_ = json.Unmarshal(raw, &env) // an error answer may have no JSON body
	if resp.StatusCode/100 != 2 {
		msg := strings.TrimSpace(resp.Status[min(len(resp.Status), 4):])
		if m := strings.TrimSpace(env.Message); m != "" && !strings.Contains(msg, m) {
			msg += ": " + m
		}
		for _, k := range sortedKeys(env.Errors) { // which parameter Proxmox refused, and why
			msg += "; " + k + ": " + strings.TrimSpace(env.Errors[k])
		}
		return &APIError{Status: resp.StatusCode, Path: path, Msg: msg}
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("Proxmox %s: %w", path, err)
	}
	if out == nil || len(env.Data) == 0 || string(env.Data) == "null" {
		return nil
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return fmt.Errorf("Proxmox %s: %w", path, err)
	}
	return nil
}

// Num is a number Proxmox sends either as a JSON number or as a string ("1", "2.5"), which it does for some fields.
type Num float64

func (n *Num) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*n = 0
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("not a number: %s", b)
	}
	*n = Num(f)
	return nil
}
