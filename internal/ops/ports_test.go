package ops

import (
	"context"
	"net"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// The other tests install into a fake Docker: what really listens on this machine must not change them.
var realPortTaken = portTaken

func init() { portTaken = func(int) bool { return false } }

func TestPortsFree(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cat.Get("jellyfin")
	node := func(ports map[string]int) *engine.Node {
		return &engine.Node{Component: c, Instance: config.Instance{ID: "jellyfin", Install: true, Ports: ports}}
	}
	old := portTaken
	t.Cleanup(func() { portTaken = old })
	portTaken = func(p int) bool { return p == 8096 }

	own, ps := "", "media-jellyfin-1\t0.0.0.0:8096->8096/tcp, [::]:8096->8096/tcp\n"
	r := verbs.New(nil, t.TempDir(), false)
	r.Exec = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if args[0] == "compose" {
			return []byte(own), nil
		}
		return []byte(ps), nil
	}
	o, ok := portsFree(context.Background(), r, node(nil))
	if ok || o.Status != verbs.Failed || !strings.Contains(o.Detail, "port 8096 is used by the container media-jellyfin-1") || !strings.Contains(o.Text, "Some things already run") {
		t.Errorf("taken port: %v %+v", ok, o)
	}
	ps = ""
	if o, ok := portsFree(context.Background(), r, node(nil)); ok || !strings.Contains(o.Detail, "another program") {
		t.Errorf("taken by a program outside Docker: %v %+v", ok, o)
	}
	if _, ok := portsFree(context.Background(), r, node(map[string]int{"media-library": 8097})); !ok {
		t.Error("it's on another port, so 8096 doesn't matter")
	}
	own = "abc123\n"
	if _, ok := portsFree(context.Background(), r, node(nil)); !ok {
		t.Error("HEMB's own app holds the port: apply must go on")
	}
}

func TestPortTaken(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	if !realPortTaken(port) {
		t.Error("a port in use looks free")
	}
	l.Close()
	if realPortTaken(port) {
		t.Error("a free port looks taken")
	}
}

func TestPublisher(t *testing.T) {
	ps := "a\t0.0.0.0:81->80/tcp\nb\t0.0.0.0:7000-7010->7000-7010/tcp\nc\t0.0.0.0:53->53/udp\nd\t"
	for port, want := range map[int]string{81: "a", 80: "", 7005: "b", 53: ""} {
		if got := publisher(ps, port); got != want {
			t.Errorf("port %d: %q, want %q", port, got, want)
		}
	}
}
