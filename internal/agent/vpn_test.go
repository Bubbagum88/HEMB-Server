package agent

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/homenet"
)

func TestAgentAnswersOverVPN(t *testing.T) {
	old := homenet.LocalAddrs
	t.Cleanup(func() { homenet.LocalAddrs = old })
	s := newServer(t)
	h := s.Handler()
	ask := func(from string) int {
		r := httptest.NewRequest("GET", "/v1/facts", nil)
		r.RemoteAddr = from
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	homenet.LocalAddrs = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("192.168.1.30")} }
	if c := ask("100.101.102.103:4000"); c != http.StatusForbidden {
		t.Errorf("not on a VPN here: a 100.64/10 address is someone else's (ISP CGNAT), got %d", c)
	}
	homenet.LocalAddrs = func() []netip.Addr {
		return []netip.Addr{netip.MustParseAddr("192.168.1.30"), netip.MustParseAddr("100.70.0.9")}
	}
	if c := ask("100.101.102.103:4000"); c != http.StatusUnauthorized {
		t.Errorf("on the same tailnet the agent answers (and asks for its key), got %d", c)
	}
}
