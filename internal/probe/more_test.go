package probe

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/ha"
)

func probeCtx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return c
}

// helloResponse is an ESPHome plaintext HelloResponse frame (type 2) with server_info (3) and name (4).
func helloResponse(info, name string) []byte {
	var msg []byte
	field := func(n int, s string) {
		msg = append(msg, byte(n<<3|2), byte(len(s)))
		msg = append(msg, s...)
	}
	msg = append(msg, 1<<3, 1) // field 1, wire type 0 (varint): api_version_major = 1, skipped
	field(3, info)
	field(4, name)
	return append([]byte{0x00, byte(len(msg)), 0x02}, msg...)
}

func TestESPHome(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer []byte
		ok     bool
		want   string
	}{
		{"plaintext with its name", helloResponse("esphome v2024.12.1", "kitchen-voice"), true, `ESPHome device "kitchen-voice" (esphome v2024.12.1)`},
		{"encrypted API", []byte{0x01, 0x00, 0x00}, true, "ESPHome device (encrypted API)"},
		{"another message type", []byte{0x00, 0x00, 0x07}, true, "ESPHome device"},
		{"cut-off answer", []byte{0x00, 0x20, 0x02, 0x1a}, true, "ESPHome device"},
		{"a web server on the port", []byte("HTTP/1.1 400 Bad Request\r\n\r\n"), false, "didn't answer like an ESPHome device"},
		{"silent", nil, false, "didn't answer like an ESPHome device"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, port := listen(t, func(c net.Conn) {
				hello := make([]byte, 3)
				if _, err := io.ReadFull(c, hello); err != nil || hello[0] != 0 || hello[2] != 1 {
					return // not a HelloRequest
				}
				c.Write(tc.answer)
			})
			r := Run(probeCtx(t), Target{Kind: "esphome", Host: host, Port: port})
			if r.OK != tc.ok || !strings.Contains(r.Detail, tc.want) {
				t.Errorf("got %+v, want ok=%v %q", r, tc.ok, tc.want)
			}
		})
	}
}

func TestESPHomeNothingListening(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close()
	r := Run(probeCtx(t), Target{Kind: "esphome", Host: "127.0.0.1", Port: port})
	if r.OK || r.Detail != "nothing is listening there (is it running?)" {
		t.Errorf("%+v", r)
	}
}

func TestReadVarintTooLong(t *testing.T) {
	if _, err := readVarint(strings.NewReader(strings.Repeat("\xff", 11))); err == nil {
		t.Error("an endless varint should fail")
	}
	if f := protoStrings([]byte{3<<3 | 2, 50, 'x'}); f[3] != "" {
		t.Errorf("a field longer than the message is dropped: %q", f[3])
	}
}

func TestPage(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "<title>Somewhere else</title>")
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, "/login", http.StatusFound) // same host: followed
		case "/login":
			w.Header().Set("Server", "nginx")
			io.WriteString(w, "<html><head><TITLE> Sonarr </TITLE></head></html>")
		case "/away":
			http.Redirect(w, r, other.URL, http.StatusFound) // another host: not followed
		case "/jsonrpc":
			b, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			io.WriteString(w, `{"result":"pong","echo":`+string(b)+`}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))

	status, title, text, err := Page(probeCtx(t), host, port, "/", "", "")
	if err != nil || status != 200 || title != "Sonarr" || !strings.HasPrefix(text, "nginx") {
		t.Errorf("status %d title %q text %q err %v", status, title, text, err)
	}
	status, title, _, err = Page(probeCtx(t), host, port, "away", "", "")
	if err != nil || status != http.StatusFound || title == "Somewhere else" {
		t.Errorf("a redirect to another host must not be followed: %d %q %v", status, title, err)
	}
	_, _, text, err = Page(probeCtx(t), host, port, "/jsonrpc", "POST", `{"method":"JSONRPC.Ping"}`)
	if err != nil || !strings.Contains(text, `"pong"`) {
		t.Errorf("JSON-RPC: %q %v", text, err)
	}
}

func TestLine(t *testing.T) {
	host, port := listen(t, func(c net.Conn) {
		io.WriteString(c, "OK MPD 0.23.5\n")
	})
	if got, err := Line(probeCtx(t), host, port, ""); err != nil || got != "OK MPD 0.23.5" {
		t.Errorf("greeting: %q %v", got, err)
	}
	host, port = listen(t, func(c net.Conn) {
		l, _ := bufio.NewReader(c).ReadString('\n')
		if l == "version ?\n" {
			io.WriteString(c, "version 8.5.0\n")
		}
	})
	if got, err := Line(probeCtx(t), host, port, "version ?"); err != nil || got != "version 8.5.0" {
		t.Errorf("question: %q %v", got, err)
	}
	host, port = listen(t, func(net.Conn) {}) // closes without a word
	if _, err := Line(probeCtx(t), host, port, ""); err == nil {
		t.Error("a silent close is an error")
	}
}

// fakeHA answers the two REST calls the ha probes make, for one token.
func fakeHA(t *testing.T, entries string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, "401: Unauthorized")
			return
		}
		switch r.URL.Path {
		case "/api/":
			io.WriteString(w, `{"message":"API running."}`)
		case "/api/config/config_entries/entry":
			io.WriteString(w, entries)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestHAPing(t *testing.T) {
	url := fakeHA(t, "[]")
	for _, tc := range []struct {
		name   string
		client *ha.Client
		ok     bool
		want   string
	}{
		{"no client", nil, false, "no Home Assistant token"},
		{"no token", ha.New(url, ""), false, "no Home Assistant token"},
		{"wrong token", ha.New(url, "bad"), false, ""},
		{"good", ha.New(url, "good"), true, "accepts HEMB's token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Run(probeCtx(t), Target{Kind: "ha", HA: tc.client})
			if r.OK != tc.ok || !strings.Contains(r.Detail, tc.want) {
				t.Errorf("%+v", r)
			}
		})
	}
	notHA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) }))
	defer notHA.Close()
	if r := Run(probeCtx(t), Target{Kind: "ha", HA: ha.New(notHA.URL, "good")}); r.OK || !strings.Contains(r.Detail, "not like Home Assistant") {
		t.Errorf("something else on the port: %+v", r)
	}
}

func TestHAEntry(t *testing.T) {
	two := `[{"entry_id":"a","domain":"wyoming","title":"piper 192.168.1.54","state":"loaded"},
	         {"entry_id":"b","domain":"wyoming","title":"whisper 192.168.1.55","state":"setup_retry"},
	         {"entry_id":"c","domain":"jellyfin","title":"Jellyfin","state":"loaded"}]`
	for _, tc := range []struct {
		name, entries, domain, host string
		ok                          bool
		want                        string
	}{
		{"the one on that host", two, "wyoming", "192.168.1.54", true, `"piper 192.168.1.54" (wyoming) set up`},
		{"the broken one", two, "wyoming", "192.168.1.55", false, "isn't working (setup_retry)"},
		{"a single entry matches any host", two, "jellyfin", "media.lan", true, `"Jellyfin"`},
		{"only for other hosts", two, "wyoming", "192.168.1.99", false, "but not for 192.168.1.99 yet"},
		{"not added", two, "music_assistant", "", false, "doesn't have the music_assistant integration yet"},
		{"only a broken one", `[{"entry_id":"x","domain":"mqtt","title":"Mosquitto","state":"setup_error"}]`, "mqtt", "", false, "isn't working (setup_error)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Run(probeCtx(t), Target{Kind: "ha-entry", Domain: tc.domain, Host: tc.host, HA: ha.New(fakeHA(t, tc.entries), "good")})
			if r.OK != tc.ok || !strings.Contains(r.Detail, tc.want) {
				t.Errorf("got %+v, want ok=%v %q", r, tc.ok, tc.want)
			}
		})
	}
	if r := Run(probeCtx(t), Target{Kind: "ha-entry", Domain: "mqtt"}); r.OK || !strings.Contains(r.Detail, "without a Home Assistant token") {
		t.Errorf("no token: %+v", r)
	}
}

func TestFriendlyAndUnknown(t *testing.T) {
	for in, want := range map[string]string{
		"dial tcp 10.0.0.9:80: connect: connection refused":     "nothing is listening there",
		"dial tcp: lookup nas.lan: no such host":                "doesn't exist on the network",
		"dial tcp 10.0.0.9:80: i/o timeout":                     "no answer",
		"dial tcp 10.0.0.9:80: connect: no route to host":       "can't reach that machine",
		"dial tcp 10.0.0.9:80: connect: network is unreachable": "can't reach that machine",
		"something new": "something new",
	} {
		if got := friendly(errors.New(in)); !strings.Contains(got, want) {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
	if r := Run(context.Background(), Target{Kind: "carrier-pigeon"}); r.OK || r.Detail != "unknown probe carrier-pigeon" {
		t.Errorf("%+v", r)
	}
}

// Speech to text, voices and the wake word are a Wyoming entry each, named after the service: the check of one
// finds its own entry among them.
func TestHAEntryPicksTheWyomingService(t *testing.T) {
	h, p := listen(t, func(c net.Conn) {
		_, _ = bufio.NewReader(c).ReadString('\n')
		data := `{"asr": [{"name": "parakeet", "installed": true}]}`
		fmt.Fprintf(c, "{\"type\": \"info\", \"data_length\": %d}\n%s", len(data), data)
	})
	check := func(entries string) Result {
		c := ha.New(fakeHA(t, entries), "good")
		return Run(context.Background(), Target{Kind: "ha-entry", Domain: "wyoming", Host: h, Port: p, HA: c})
	}
	if r := check(`[{"domain":"wyoming","title":"openwakeword","state":"loaded"},{"domain":"wyoming","title":"parakeet","state":"loaded"}]`); !r.OK || !strings.Contains(r.Detail, "parakeet") {
		t.Errorf("its entry is there: %+v", r)
	}
	if r := check(`[{"domain":"wyoming","title":"openwakeword","state":"loaded"},{"domain":"wyoming","title":"other","state":"loaded"}]`); r.OK {
		t.Errorf("only other services are there: %+v", r)
	}
}
