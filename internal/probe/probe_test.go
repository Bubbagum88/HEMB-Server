package probe

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func listen(t *testing.T, serve func(net.Conn)) (host, port string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); serve(c) }()
		}
	}()
	h, p, _ := net.SplitHostPort(ln.Addr().String())
	return h, p
}

// fakeWyoming answers describe the way wyoming services do: a header line, then the data bytes.
func fakeWyoming(c net.Conn) {
	line, _ := bufio.NewReader(c).ReadString('\n')
	if !strings.Contains(line, `"describe"`) {
		return
	}
	data, _ := json.Marshal(map[string]any{
		"asr": []map[string]any{{"name": "parakeet", "models": []any{map[string]any{"name": "110m"}}}},
		"tts": []map[string]any{{"name": "piper", "voices": []any{1, 2, 3}}},
	})
	fmt.Fprintf(c, "{\"type\": \"info\", \"data_length\": %d}\n", len(data))
	c.Write(data)
}

func TestWyoming(t *testing.T) {
	h, p := listen(t, fakeWyoming)
	r := Run(context.Background(), Target{Kind: "wyoming", Host: h, Port: p})
	if !r.OK || !strings.Contains(r.Detail, "speech-to-text (parakeet, 1)") || !strings.Contains(r.Detail, "voices (piper, 3)") {
		t.Fatalf("%+v", r)
	}
}

func TestWyomingWrongService(t *testing.T) {
	h, p := listen(t, func(c net.Conn) { c.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n")) })
	if r := Run(context.Background(), Target{Kind: "wyoming", Host: h, Port: p}); r.OK {
		t.Fatalf("a web server passed as Wyoming: %+v", r)
	}
}

func TestMQTT(t *testing.T) {
	h, p := listen(t, func(c net.Conn) {
		buf := make([]byte, 256)
		n, _ := c.Read(buf)
		code := byte(5)
		if strings.Contains(string(buf[:n]), "hemb") && strings.Contains(string(buf[:n]), "secret") {
			code = 0
		}
		c.Write([]byte{0x20, 2, 0, code})
	})
	if r := Run(context.Background(), Target{Kind: "mqtt", Host: h, Port: p, User: "hemb", Password: "secret"}); !r.OK {
		t.Fatalf("good login: %+v", r)
	}
	if r := Run(context.Background(), Target{Kind: "mqtt", Host: h, Port: p, User: "hemb", Password: "nope"}); r.OK || !strings.Contains(r.Detail, "refused") {
		t.Fatalf("bad login: %+v", r)
	}
}

func TestHTTPAndTCP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.Write([]byte("Healthy"))
			return
		}
		w.WriteHeader(500)
	}))
	defer srv.Close()
	h, p, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if r := Run(context.Background(), Target{Kind: "http", Host: h, Port: p, Path: "/health"}); !r.OK {
		t.Fatalf("health: %+v", r)
	}
	if r := Run(context.Background(), Target{Kind: "http", Host: h, Port: p, Path: "/broken"}); r.OK {
		t.Fatalf("500 passed: %+v", r)
	}
	if r := Run(context.Background(), Target{Kind: "tcp", Host: h, Port: p}); !r.OK {
		t.Fatalf("tcp: %+v", r)
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()
	if r := Run(context.Background(), Target{Kind: "tcp", Host: "127.0.0.1", Port: closed}); r.OK || !strings.Contains(r.Detail, "nothing is listening") {
		t.Fatalf("closed port: %+v", r)
	}
}

// The entry name follows Home Assistant's order: satellite, then the first installed speech-to-text, voice...
func TestWyomingName(t *testing.T) {
	for want, info := range map[string]string{
		"faster-whisper": `{"asr":[{"name":"faster-whisper","installed":true}],"tts":[{"name":"piper","installed":true}]}`,
		"piper":          `{"asr":[{"name":"off","installed":false}],"tts":[{"name":"piper","installed":true}]}`,
		"living-room":    `{"satellite":{"name":"living-room","installed":true},"wake":[{"name":"openWakeWord","installed":true}]}`,
		"openWakeWord":   `{"wake":[{"name":"openWakeWord","installed":true}]}`,
		"":               `{}`,
	} {
		if got := wyomingName([]byte(info)); got != want {
			t.Errorf("%s: got %q, want %q", info, got, want)
		}
	}
	h, p := listen(t, func(c net.Conn) {
		bufio.NewReader(c).ReadString('\n')
		data := `{"asr":[{"name":"faster-whisper","installed":true}]}`
		fmt.Fprintf(c, "{\"type\": \"info\", \"data_length\": %d}\n%s", len(data), data)
	})
	if n, err := WyomingName(context.Background(), h, p); err != nil || n != "faster-whisper" {
		t.Fatalf("got %q %v", n, err)
	}
}
