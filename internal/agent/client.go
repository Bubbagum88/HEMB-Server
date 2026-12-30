package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
)

// Client talks to one paired agent.
type Client struct {
	Addr        string // host:port
	Fingerprint string // the agent's certificate, pinned at pairing
	Token       string
	silent      time.Duration // agentSilent; tests set another
	reconnect   time.Duration // reconnectFor; tests set another
	Timeout     time.Duration // per request; installs pull images and can take long (0: 30 minutes)
}

// For is the client for a paired machine in the config.
func For(cfg config.Config, host string) (*Client, error) {
	m, ok := cfg.MachineFor(host)
	if !ok || !m.Paired() {
		return nil, fmt.Errorf("%s isn't paired: run hemb agent there, then hemb machine pair %s <code>", host, host)
	}
	tok := cfg.AgentToken(host)
	if tok == "" {
		return nil, fmt.Errorf("the key for %s's agent is missing (%s): pair again", host, "secrets/machine-"+strings.ToLower(host)+".agent-token")
	}
	return &Client{Addr: net.JoinHostPort(host, strconv.Itoa(m.Agent.Port)), Fingerprint: m.Agent.Fingerprint, Token: tok}, nil
}

// pinned is an HTTPS client that accepts only the certificate with fingerprint fp. The agent's certificate is
// self-signed, so it is checked by fingerprint instead of by a certificate authority.
func pinned(fp string, timeout time.Duration) *http.Client {
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, // replaced by the fingerprint check below
			MinVersion:         tls.VersionTLS12,
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 {
					return errors.New("the agent sent no certificate")
				}
				if got := Fingerprint(cs.PeerCertificates[0].Raw); got != fp {
					return wrongCert{fmt.Errorf("the agent's certificate changed (%s, paired with %s): if that machine was reinstalled, pair it again; otherwise something else is answering at its address", short(got), short(fp))}
				}
				return nil
			},
		},
		Proxy: nil, // an agent is on the home network: never through a proxy
		// a machine that's off doesn't refuse, it says nothing: don't wait minutes for it
		DialContext:         (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout: 15 * time.Second,
	}
	return &http.Client{Transport: tr, Timeout: timeout}
}

// wrongCert is another machine at the agent's address, or the same one reinstalled: asking again won't help.
type wrongCert struct{ error }

func short(fp string) string {
	if len(fp) > 19 {
		return fp[:19]
	}
	return fp
}

// peerFingerprint connects once to learn the certificate the agent at addr shows.
func peerFingerprint(ctx context.Context, addr string) (string, error) {
	d := tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}} // only to read it; pairing checks it
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", fmt.Errorf("no HEMB agent answers at %s (is hemb agent running there, and port open?): %w", addr, err)
	}
	defer conn.Close()
	cs := conn.(*tls.Conn).ConnectionState()
	if len(cs.PeerCertificates) == 0 {
		return "", errors.New("the agent sent no certificate")
	}
	return Fingerprint(cs.PeerCertificates[0].Raw), nil
}

// Pair pairs with the agent at addr using the code shown on that machine. It returns the agent's fingerprint and
// the key to keep, and what the agent read from its machine.
func Pair(ctx context.Context, addr, code, controllerName string) (fp, token string, facts Facts, err error) {
	if len(normalize(code)) != 12 {
		return "", "", facts, errors.New("a pairing code has 12 letters and digits, like K7QM-2XRA-PDNE")
	}
	fp, err = peerFingerprint(ctx, addr)
	if err != nil {
		return "", "", facts, err
	}
	nonce, err := randomHex(16)
	if err != nil {
		return "", "", facts, err
	}
	body, _ := json.Marshal(pairRequest{Nonce: nonce, Proof: proof(code, "controller", nonce, fp), Controller: controllerName})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+addr+"/v1/pair", bytes.NewReader(body))
	if err != nil {
		return "", "", facts, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := pinned(fp, 30*time.Second).Do(req)
	if err != nil {
		return "", "", facts, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", facts, answerError(resp)
	}
	var pr pairResponse
	if err := json.NewDecoder(resp.Body).Decode(&pr); err != nil {
		return "", "", facts, fmt.Errorf("the agent's answer: %w", err)
	}
	if !proofOK(code, "agent", nonce, fp, pr.Proof) || len(pr.Token) < 32 {
		return "", "", facts, errors.New("the machine at that address doesn't know this pairing code: not paired")
	}
	return fp, pr.Token, pr.Facts, nil
}

func (c *Client) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+c.Addr+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	t := c.Timeout
	if t == 0 {
		t = 30 * time.Minute
	}
	if d, ok := ctx.Value(dogKey{}).(*watchdog); ok && d != nil {
		t = 0 // a job that reports as it goes: the watchdog ends it when the reports stop, however long it takes
	}
	resp, err := pinned(c.Fingerprint, t).Do(req)
	if err != nil {
		err = fmt.Errorf("the agent at %s: %w", c.Addr, err)
		var other wrongCert
		if errors.As(err, &other) {
			return nil, err
		}
		return nil, lost{err}
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, notFound{answerError(resp)}
		}
		return nil, answerError(resp)
	}
	return resp, nil
}

// Facts asks the agent what its machine is.
func (c *Client) Facts(ctx context.Context) (Facts, error) {
	var f Facts
	resp, err := c.do(ctx, http.MethodGet, "/v1/facts", nil)
	if err != nil {
		return f, err
	}
	defer resp.Body.Close()
	return f, json.NewDecoder(resp.Body).Decode(&f)
}

// DiskOf asks the agent how big the drive holding folder is and how much of it is free. It returns nil when
// the agent can't tell (the folder isn't there, or the agent is older than this question).
func (c *Client) DiskOf(ctx context.Context, folder string) (*DiskUse, error) {
	var f Facts
	resp, err := c.do(ctx, http.MethodGet, "/v1/facts?disk="+url.QueryEscape(folder), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&f); err != nil {
		return nil, err
	}
	return f.Disk, nil
}

// Install has the agent install one app, reporting each step as it finishes, also over a connection that drops in
// between (jobs.go). It returns the app's secrets afterwards. When ctx ends, the agent is told to stop.
func (c *Client) Install(ctx context.Context, req InstallRequest, progress func(Step)) (map[string]string, error) {
	var err error
	if req.Job, err = randomHex(16); err != nil {
		return nil, err
	}
	return c.follow(ctx, "/v1/install", req.Job, req, "install", progress)
}

// Remove has the agent take one app it installed off its machine, like Install.
func (c *Client) Remove(ctx context.Context, req RemoveRequest, progress func(Step)) error {
	var err error
	if req.Job, err = randomHex(16); err != nil {
		return err
	}
	_, err = c.follow(ctx, "/v1/remove", req.Job, req, "removal", progress)
	var nf notFound
	if errors.As(err, &nf) {
		return ErrOldAgent
	}
	return err
}

// Stacks asks the agent for the Compose projects HEMB made on its machine, with Docker's record of each container.
func (c *Client) Stacks(ctx context.Context) ([]stacks.Project, error) {
	resp, err := c.do(ctx, http.MethodGet, "/v1/stacks", nil)
	if err != nil {
		var nf notFound
		if errors.As(err, &nf) {
			return nil, ErrOldAgent
		}
		return nil, err
	}
	defer resp.Body.Close()
	var out []stacks.Project
	return out, json.NewDecoder(resp.Body).Decode(&out)
}

// A streamed job may take hours, so it isn't bounded as a whole. Its agent sends a sign of life every few seconds
// (beatEvery): agentSilent without one and the machine is taken for gone (off, or off the network). firstSign is
// the wait for the first, for an agent too old to send any.
const (
	agentSilent = 90 * time.Second
	firstSign   = 30 * time.Minute
)

type dogKey struct{}

// watchdog ends a streamed job when its agent goes silent.
type watchdog struct {
	mu     sync.Mutex
	timer  *time.Timer
	silent time.Duration
	cancel context.CancelCauseFunc
	ctx    context.Context
	heard  func()    // told of each sign of life; nil: nobody asks
	from   func(int) // told how many steps the answer leaves out
}

// errSilent is a machine that stopped answering in the middle of a job. It counts as a network timeout, so the
// app waits for the machine like one that was off from the start.
type errSilent struct{ addr string }

func (e errSilent) Error() string {
	return "the agent at " + e.addr + " went silent in the middle of the job (that machine is off, or lost the network)"
}
func (errSilent) Timeout() bool   { return true }
func (errSilent) Temporary() bool { return true }

func (c *Client) watch(ctx context.Context) (context.Context, *watchdog) {
	d := &watchdog{silent: c.silent}
	if d.silent == 0 {
		d.silent = agentSilent
	}
	cctx, cancel := context.WithCancelCause(ctx)
	first := firstSign
	if c.Timeout > 0 {
		first = c.Timeout
	}
	d.ctx, d.cancel = cctx, cancel
	d.timer = time.AfterFunc(first, func() { cancel(errSilent{c.Addr}) })
	return context.WithValue(cctx, dogKey{}, d), d
}

// sign is a sign of life from the agent.
func (d *watchdog) sign() {
	d.mu.Lock()
	d.timer.Reset(d.silent)
	d.mu.Unlock()
	if d.heard != nil {
		d.heard()
	}
}

func (d *watchdog) stop() {
	d.timer.Stop()
	d.cancel(nil)
}

// or is the reason a job ended: the agent's silence when that's what cut it, else err.
func (d *watchdog) or(err error) error {
	var s errSilent
	if err != nil && errors.As(context.Cause(d.ctx), &s) {
		return lost{s}
	}
	return err
}

// readSteps reads a streamed answer (newline-delimited JSON): the steps as they finish, with what the running one
// is doing in between (passed on to whoever listens on ctx), then the end.
func readSteps(ctx context.Context, body io.Reader, what string, progress func(Step)) (map[string]string, error) {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	for sc.Scan() {
		var l installLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return nil, fmt.Errorf("the agent's answer: %w", err)
		}
		if d, _ := ctx.Value(dogKey{}).(*watchdog); d != nil && (l.Beat || l.Live != nil) {
			d.sign()
			if l.From != nil && d.from != nil {
				d.from(*l.From)
			}
		}
		switch {
		case l.Live != nil:
			live.Send(ctx, *l.Live)
		case l.Step != nil:
			if progress != nil {
				progress(*l.Step)
			}
		case l.Error != "":
			return nil, errors.New(l.Error)
		case l.Done:
			return l.Saved, nil
		}
	}
	if err := sc.Err(); err != nil {
		return nil, lost{fmt.Errorf("the agent stopped answering: %w", err)}
	}
	return nil, lost{fmt.Errorf("the agent stopped answering before the %s finished", what)}
}

// notFound is a 404 from the agent: an agent older than the question.
type notFound struct{ error }

func answerError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	msg := strings.TrimSpace(string(b))
	if msg == "" {
		msg = resp.Status
	}
	return errors.New(msg)
}
