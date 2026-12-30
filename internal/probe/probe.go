// Package probe tests whether something answers in the protocol it claims: a port, a web page,
// a Wyoming speech service (asks it to describe itself), an MQTT broker (logs in), an ESPHome device
// (says hello), Home Assistant.
package probe

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/ha"
)

type Result struct {
	OK      bool          `json:"ok"`
	Detail  string        `json:"detail"`
	Latency time.Duration `json:"latency_ms"`
}

type Target struct {
	Kind     string // tcp, http, wyoming, mqtt, ha, ha-entry
	Host     string
	Port     string
	Path     string
	User     string // mqtt
	Password string // mqtt
	Domain   string // ha-entry
	HA       *ha.Client
	Scheme   string            // http: "http" (default) or "https"
	Header   map[string]string // http: sent with the request (a login)
	Login    bool              // http: only a 2xx answer counts (the request carries a login to test)
	Contains string            // http: the page must say this too (a program that answers before it's ready)
}

func Run(ctx context.Context, t Target) Result {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var r Result
	switch t.Kind {
	case "tcp":
		r = tcp(ctx, t)
	case "http":
		r = httpProbe(ctx, t)
	case "wyoming":
		r = wyoming(ctx, t)
	case "esphome":
		r = esphome(ctx, t)
	case "mqtt":
		r = mqtt(ctx, t)
	case "ha":
		r = haPing(ctx, t)
	case "ha-entry":
		r = haEntry(ctx, t)
	default:
		r = Result{Detail: "unknown probe " + t.Kind}
	}
	r.Latency = time.Since(start).Round(time.Millisecond)
	return r
}

func dial(ctx context.Context, t Target) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", net.JoinHostPort(t.Host, t.Port))
}

func tcp(ctx context.Context, t Target) Result {
	c, err := dial(ctx, t)
	if err != nil {
		return Result{Detail: friendly(err)}
	}
	c.Close()
	return Result{OK: true, Detail: "port " + t.Port + " open"}
}

func httpProbe(ctx context.Context, t Target) Result {
	scheme := t.Scheme
	if scheme == "" {
		scheme = "http"
	}
	u := fmt.Sprintf("%s://%s/%s", scheme, net.JoinHostPort(t.Host, t.Port), strings.TrimPrefix(t.Path, "/"))
	req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	for k, v := range t.Header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Result{Detail: friendly(err)}
	}
	defer resp.Body.Close()
	if t.Login {
		switch {
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			return Result{OK: true, Detail: fmt.Sprintf("login works (%d)", resp.StatusCode)}
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
			return Result{Detail: fmt.Sprintf("the saved key was refused (%d): make a new one and save it again", resp.StatusCode)}
		default:
			return Result{Detail: fmt.Sprintf("the API answered %d, not the page it should have", resp.StatusCode)}
		}
	}
	if resp.StatusCode >= 500 {
		return Result{Detail: fmt.Sprintf("web page answers with an error (%d)", resp.StatusCode)}
	}
	if t.Contains != "" {
		page, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if !strings.Contains(string(page), t.Contains) {
			return Result{Detail: fmt.Sprintf("answers, but isn't ready yet (its page doesn't say %q)", t.Contains)}
		}
	}
	return Result{OK: true, Detail: fmt.Sprintf("web page answers (%d)", resp.StatusCode)}
}

// wyoming sends {"type":"describe"} and expects an "info" event listing the services offered.
func wyoming(ctx context.Context, t Target) Result {
	data, r := wyomingInfo(ctx, t)
	if !r.OK {
		return r
	}
	return Result{OK: true, Detail: "Wyoming: " + describeInfo(data)}
}

// wyomingInfo asks a Wyoming service to describe itself and returns its info event's data.
func wyomingInfo(ctx context.Context, t Target) ([]byte, Result) {
	c, err := dial(ctx, t)
	if err != nil {
		return nil, Result{Detail: friendly(err)}
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	if _, err := c.Write([]byte(`{"type": "describe"}` + "\n")); err != nil {
		return nil, Result{Detail: friendly(err)}
	}
	r := bufio.NewReader(c)
	for i := 0; i < 8; i++ { // skip anything else it sends first
		line, err := r.ReadBytes('\n')
		if err != nil {
			return nil, Result{Detail: "connected, but it didn't answer like a Wyoming service"}
		}
		var h struct {
			Type          string          `json:"type"`
			Data          json.RawMessage `json:"data"`
			DataLength    int             `json:"data_length"`
			PayloadLength int             `json:"payload_length"`
		}
		if json.Unmarshal(line, &h) != nil {
			return nil, Result{Detail: "connected, but it didn't answer like a Wyoming service"}
		}
		data := h.Data
		if h.DataLength > 0 {
			buf := make([]byte, h.DataLength)
			if _, err := io.ReadFull(r, buf); err != nil {
				return nil, Result{Detail: "Wyoming answer cut off"}
			}
			data = buf
		}
		if h.PayloadLength > 0 {
			_, _ = io.CopyN(io.Discard, r, int64(h.PayloadLength))
		}
		if h.Type == "info" {
			return data, Result{OK: true}
		}
	}
	return nil, Result{Detail: "no Wyoming info answer"}
}

// WyomingName is the name Home Assistant gives a Wyoming service's integration entry: the first installed
// satellite, speech-to-text, voice, wake word, intent or conversation program, in that order (get_name in
// homeassistant/components/wyoming/data.py). HEMB finds the entry for a service by asking the service.
func WyomingName(ctx context.Context, host, port string) (string, error) {
	data, r := wyomingInfo(ctx, Target{Kind: "wyoming", Host: host, Port: port})
	if !r.OK {
		return "", errors.New(r.Detail)
	}
	return wyomingName(data), nil
}

func wyomingName(data []byte) string {
	var info map[string]json.RawMessage
	_ = json.Unmarshal(data, &info)
	type prog struct {
		Name      string `json:"name"`
		Installed bool   `json:"installed"`
	}
	var sat *prog
	if json.Unmarshal(info["satellite"], &sat) == nil && sat != nil && sat.Installed && sat.Name != "" {
		return sat.Name
	}
	for _, k := range []string{"asr", "tts", "wake", "intent", "handle"} {
		var list []prog
		_ = json.Unmarshal(info[k], &list)
		for _, p := range list {
			if p.Installed && p.Name != "" {
				return p.Name
			}
		}
	}
	return ""
}

func describeInfo(data []byte) string {
	var info map[string]json.RawMessage
	_ = json.Unmarshal(data, &info)
	names := map[string]string{"asr": "speech-to-text", "tts": "voices", "wake": "wake words", "handle": "conversation", "intent": "intents", "mic": "microphone", "snd": "speaker"}
	var parts []string
	for _, k := range []string{"asr", "tts", "wake", "handle", "intent", "mic", "snd"} {
		raw, ok := info[k]
		if !ok {
			continue
		}
		var list []struct {
			Name   string `json:"name"`
			Models []any  `json:"models"`
			Voices []any  `json:"voices"`
		}
		if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
			continue
		}
		n := len(list[0].Models) + len(list[0].Voices)
		s := names[k]
		if list[0].Name != "" {
			s += " (" + list[0].Name
			if n > 0 {
				s += fmt.Sprintf(", %d", n)
			}
			s += ")"
		}
		parts = append(parts, s)
	}
	if len(parts) == 0 {
		return "answers"
	}
	return strings.Join(parts, ", ")
}

// mqtt logs in (MQTT 3.1.1 CONNECT) and reads the broker's answer.
func mqtt(ctx context.Context, t Target) Result {
	c, err := dial(ctx, t)
	if err != nil {
		return Result{Detail: friendly(err)}
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	str := func(b []byte, s string) []byte { return append(append(b, byte(len(s)>>8), byte(len(s))), s...) }
	var body []byte
	body = str(body, "MQTT")
	flags := byte(0x02)
	if t.User != "" {
		flags |= 0x80
		if t.Password != "" {
			flags |= 0x40
		}
	}
	body = append(body, 4, flags, 0, 30)
	body = str(body, fmt.Sprintf("hemb-probe-%d", time.Now().UnixNano()%100000))
	if t.User != "" {
		body = str(body, t.User)
		if t.Password != "" {
			body = str(body, t.Password)
		}
	}
	if len(body) > 127 {
		return Result{Detail: "username/password too long for the probe"}
	}
	if _, err := c.Write(append([]byte{0x10, byte(len(body))}, body...)); err != nil {
		return Result{Detail: friendly(err)}
	}
	ack := make([]byte, 4)
	if _, err := io.ReadFull(c, ack); err != nil || ack[0] != 0x20 {
		return Result{Detail: "connected, but it didn't answer like an MQTT broker"}
	}
	_, _ = c.Write([]byte{0xE0, 0})
	switch ack[3] {
	case 0:
		return Result{OK: true, Detail: "MQTT broker accepted the login"}
	case 4, 5:
		return Result{Detail: "MQTT broker refused the username or password"}
	default:
		return Result{Detail: fmt.Sprintf("MQTT broker refused the connection (code %d)", ack[3])}
	}
}

func haPing(ctx context.Context, t Target) Result {
	if t.HA == nil || !t.HA.HasToken() {
		return Result{Detail: "no Home Assistant token yet (HA: your profile > Security > Long-lived access tokens)"}
	}
	if err := t.HA.Ping(ctx); err != nil {
		return Result{Detail: err.Error()}
	}
	return Result{OK: true, Detail: "Home Assistant answers and accepts HEMB's token"}
}

func haEntry(ctx context.Context, t Target) Result {
	if t.HA == nil || !t.HA.HasToken() {
		return Result{Detail: "can't check without a Home Assistant token"}
	}
	entries, err := t.HA.Entries(ctx, t.Domain)
	if err != nil {
		return Result{Detail: err.Error()}
	}
	for _, e := range entries {
		if e.State == "loaded" && (t.Host == "" || strings.Contains(strings.ToLower(e.Title), strings.ToLower(t.Host)) || len(entries) == 1) {
			return Result{OK: true, Detail: fmt.Sprintf("Home Assistant has %q (%s) set up", e.Title, t.Domain)}
		}
	}
	if len(entries) > 1 && t.Domain == "wyoming" && t.Host != "" {
		// speech to text, voices and the wake word are an entry each, named after the service, not its address
		if name, err := WyomingName(ctx, t.Host, t.Port); err == nil && name != "" {
			for _, e := range entries {
				if e.State == "loaded" && e.Title == name {
					return Result{OK: true, Detail: fmt.Sprintf("Home Assistant has %q (%s) set up", e.Title, t.Domain)}
				}
			}
		}
	}
	if len(entries) > 1 && t.Host != "" && t.Port != "" { // several, named after the program: which one is at this address?
		if e, err := t.HA.EntryAt(ctx, t.Domain, t.Host, t.Port); err == nil && e != nil {
			return Result{OK: true, Detail: fmt.Sprintf("Home Assistant has %q (%s) set up", e.Title, t.Domain)}
		}
	}
	if len(entries) > 0 {
		broken, mine := entries[0], false // the one for this host when there is one, so its own state is reported
		for _, e := range entries {
			if t.Host != "" && strings.Contains(strings.ToLower(e.Title), strings.ToLower(t.Host)) {
				broken, mine = e, true
				break
			}
		}
		if !mine && broken.State == "loaded" {
			return Result{Detail: fmt.Sprintf("Home Assistant has the %s integration, but not for %s yet", t.Domain, t.Host)}
		}
		return Result{Detail: fmt.Sprintf("Home Assistant has the %s integration, but it isn't working (%s)", t.Domain, broken.State)}
	}
	return Result{Detail: fmt.Sprintf("Home Assistant doesn't have the %s integration yet", t.Domain)}
}

func friendly(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "connection refused"):
		return "nothing is listening there (is it running?)"
	case strings.Contains(s, "no such host"):
		return "that address doesn't exist on the network"
	case strings.Contains(s, "timeout"), strings.Contains(s, "deadline exceeded"):
		return "no answer (machine off, wrong address, or a firewall)"
	case strings.Contains(s, "no route to host"), strings.Contains(s, "network is unreachable"):
		return "can't reach that machine"
	}
	return s
}
