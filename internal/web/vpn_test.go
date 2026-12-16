package web

import (
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/homenet"
)

// The tests see this machine as off any VPN, whatever the computer running them is on (a developer's Tailscale
// would otherwise make 100.64.0.0/10 addresses home); TestHomeClientOverVPN turns it on.
func init() {
	homenet.LocalAddrs = func() []netip.Addr {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("192.168.1.52")}
	}
}

func TestHomeClientOverVPN(t *testing.T) {
	old := homenet.LocalAddrs
	t.Cleanup(func() { homenet.LocalAddrs = old })
	homenet.LocalAddrs = func() []netip.Addr {
		return []netip.Addr{netip.MustParseAddr("192.168.1.52"), netip.MustParseAddr("100.88.1.4")} // Tailscale up
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "100.101.102.103:51234"
	if !homeClient(r) {
		t.Error("a phone on the same tailnet reaches the page")
	}
	r.RemoteAddr = "8.8.8.8:1"
	if homeClient(r) {
		t.Error("public addresses stay out")
	}
}
