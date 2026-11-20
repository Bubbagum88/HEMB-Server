package scan

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

func comp(id string, port int, id2 catalog.Identify) catalog.Component {
	return catalog.Component{ID: id, Name: id, Provides: []catalog.Endpoint{{Kind: "x", Protocol: "x", Port: port}}, Identify: &id2}
}

func hostPort(t *testing.T, addr string) (string, int) {
	t.Helper()
	h, p, _ := net.SplitHostPort(addr)
	n, _ := strconv.Atoi(p)
	return h, n
}

func TestIdentifyHTTPPicksTheRightProgramOnASharedPort(t *testing.T) {
	// Jellyfin and Emby share 8096; the answer's product name decides.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/System/Info/Public" {
			io.WriteString(w, `{"ProductName":"Jellyfin Server","ServerName":"d830","Version":"10.11.2"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	host, port := hostPort(t, srv.Listener.Addr().String())
	cands := []catalog.Component{
		comp("jellyfin", port, catalog.Identify{Probe: "http", Path: "/System/Info/Public", Contains: []string{"Jellyfin"}}),
		comp("emby", port, catalog.Identify{Probe: "http", Path: "/System/Info/Public", Contains: []string{"Emby"}, Excludes: []string{"Jellyfin"}}),
		comp("plex", port, catalog.Identify{Probe: "http", Path: "/identity", Contains: []string{"machineIdentifier"}}),
	}
	got := identify(context.Background(), target{host, port}, cands)
	if len(got) != 1 || got[0].ID != "jellyfin" || !got[0].Sure {
		t.Fatalf("want only jellyfin, got %+v", got)
	}
}

func TestIdentifyJSONRPCPost(t *testing.T) {
	// Kodi answers JSONRPC.Ping with "pong", but only to a POST with a JSON body.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method == "POST" && r.Header.Get("Content-Type") == "application/json" && strings.Contains(string(b), "JSONRPC.Ping") {
			io.WriteString(w, `{"id":1,"jsonrpc":"2.0","result":"pong"}`)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	defer srv.Close()
	host, port := hostPort(t, srv.Listener.Addr().String())
	kodi := comp("kodi", port, catalog.Identify{Probe: "http", Path: "/jsonrpc", Method: "POST",
		Body: `{"jsonrpc":"2.0","method":"JSONRPC.Ping","id":1}`, Contains: []string{"pong"}})
	if got := identify(context.Background(), target{host, port}, []catalog.Component{kodi}); len(got) != 1 {
		t.Fatalf("kodi not recognized: %+v", got)
	}
}

func TestIdentifyByHeaders(t *testing.T) {
	// NZBGet only says who it is in the login challenge; Transmission in its 409 answer.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="NZBGet"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	host, port := hostPort(t, srv.Listener.Addr().String())
	nzb := comp("nzbget", port, catalog.Identify{Probe: "http", Path: "/", Contains: []string{"NZBGet"}})
	if got := identify(context.Background(), target{host, port}, []catalog.Component{nzb}); len(got) != 1 {
		t.Fatalf("nzbget not recognized from its login challenge: %+v", got)
	}
}

func TestIdentifyLineGreeting(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			io.WriteString(c, "OK MPD 0.23.5\n")
			c.Close()
		}
	}()
	host, port := hostPort(t, ln.Addr().String())
	mpd := comp("mpd", port, catalog.Identify{Probe: "line", Contains: []string{"OK MPD"}})
	got := identify(context.Background(), target{host, port}, []catalog.Component{mpd})
	if len(got) != 1 || got[0].Detail != "OK MPD 0.23.5" {
		t.Fatalf("mpd greeting not recognized: %+v", got)
	}
}

func TestIdentifyLineSendsFirst(t *testing.T) {
	// Lyrion's CLI says nothing until asked; "version ?" gets "version 9.0.2".
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		q, _ := bufio.NewReader(c).ReadString('\n')
		if strings.TrimSpace(q) == "version ?" {
			io.WriteString(c, "version 9.0.2\n")
		}
	}()
	host, port := hostPort(t, ln.Addr().String())
	lms := comp("lyrion", port, catalog.Identify{Probe: "line", Body: "version ?", Contains: []string{"version"}})
	if got := identify(context.Background(), target{host, port}, []catalog.Component{lms}); len(got) != 1 {
		t.Fatalf("lyrion CLI not recognized: %+v", got)
	}
}

func TestEveryCatalogIdentifyHasAWayToAsk(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range cat.List {
		if c.Identify == nil {
			continue
		}
		n++
		if c.Identify.Probe == "http" && len(c.Identify.Contains) == 0 {
			t.Errorf("%s: an http identify needs words to look for (any web page would match)", c.ID)
		}
	}
	if n < 50 {
		t.Errorf("only %d components can be found by scan", n)
	}
}

func TestHosts(t *testing.T) {
	hs, err := Hosts(netip.MustParsePrefix("192.168.1.77/24"))
	if err != nil || len(hs) != 254 || hs[0].String() != "192.168.1.1" || hs[253].String() != "192.168.1.254" {
		t.Fatalf("got %d hosts (%v), err %v", len(hs), hs[:1], err)
	}
	if _, err := Hosts(netip.MustParsePrefix("10.0.0.0/8")); err == nil {
		t.Fatal("a /8 sweep should be refused")
	}
}

func TestMerge(t *testing.T) {
	Resolve = func(h string) []string {
		if h == "homeassistant.local" {
			return []string{"192.168.1.40", h}
		}
		return []string{h}
	}
	defer func() { Resolve = func(h string) []string { return []string{h} } }()

	old := config.Default()
	old.Components = []config.Instance{
		{ID: "home-assistant", Host: "homeassistant.local"}, // still there under its name
		{ID: "echo-stt", Host: "192.168.1.200"},             // moved to .222
		{ID: "echo-dot", Host: "192.168.1.80"},              // not answering
		{ID: "jellyfin", Install: true},                     // installed by HEMB on the old server: gone
	}
	res := Result{Found: []Found{
		{ID: "home-assistant", Host: "192.168.1.40", Port: 8123, Sure: true},
		{ID: "echo-stt", Host: "192.168.1.222", Port: 10300, Sure: true},
		{ID: "mosquitto", Host: "192.168.1.40", Port: 1883, Sure: true},
		{ID: "navidrome", Host: "192.168.1.60", Port: 4533, Sure: true},
		{ID: "navidrome", Host: "192.168.1.61", Port: 4533, Sure: true},
		{ID: "echo-dot", Host: "192.168.1.90", Port: 6053, Sure: false}, // port only: not trusted
	}}
	cfg, changes := Merge(old, res)
	kinds := map[string]string{}
	for _, c := range changes {
		kinds[c.ID+"@"+c.Host] = c.Kind
	}
	want := map[string]string{
		"home-assistant@homeassistant.local": "found",
		"echo-stt@192.168.1.222":             "moved",
		"echo-dot@192.168.1.80":              "missing",
		"jellyfin@this machine":              "reinstall",
		"mosquitto@192.168.1.40":             "added",
		"navidrome@192.168.1.60":             "added",
		"navidrome@192.168.1.61":             "also",
	}
	for k, v := range want {
		if kinds[k] != v {
			t.Errorf("%s: want %s, got %q (all: %v)", k, v, kinds[k], kinds)
		}
	}
	hosts := map[string]string{}
	for _, in := range cfg.Components {
		hosts[in.ID] = in.Host
	}
	if hosts["echo-stt"] != "192.168.1.222" || hosts["mosquitto"] != "192.168.1.40" || hosts["navidrome"] != "192.168.1.60" {
		t.Errorf("config not updated: %v", hosts)
	}
	if cfg.HA.URL != "http://homeassistant.local:8123" {
		t.Errorf("HA URL = %s", cfg.HA.URL)
	}
	if len(old.Components) != 4 {
		t.Error("Merge changed the caller's config slice length")
	}
}

// A program the person points at on a port it doesn't usually use is still recognized by asking it, and a
// bare open port doesn't count there.
func TestIdentifyAtAMovedPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				bufio.NewReader(c).ReadString('\n')
				data := `{"asr":[{"name":"parakeet","installed":true}]}`
				io.WriteString(c, `{"type":"info","data_length":`+strconv.Itoa(len(data))+"}\n"+data)
			}(c)
		}
	}()
	cat := &catalog.Catalog{List: []catalog.Component{
		comp("echo-stt", 10300, catalog.Identify{Probe: "wyoming", Contains: []string{"parakeet"}}),
		comp("wyoming-whisper", 10300, catalog.Identify{Probe: "wyoming", Contains: []string{"whisper"}}),
		comp("anything", 9999, catalog.Identify{Probe: "tcp"}),
	}}
	host, port := hostPort(t, ln.Addr().String())
	got := IdentifyAt(context.Background(), cat, host, port)
	if len(got) != 1 || got[0].ID != "echo-stt" || !got[0].Sure {
		t.Fatalf("%+v", got)
	}
}
