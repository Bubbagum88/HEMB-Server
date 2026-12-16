package agent

import (
	"crypto/tls"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"testing"
)

// serveAt runs an agent TLS endpoint with s's certificate at addr.
func serveAt(t *testing.T, s *Server, addr string) bool {
	t.Helper()
	ln, err := tls.Listen("tcp", addr, &tls.Config{Certificates: []tls.Certificate{s.Cert}})
	if err != nil {
		return false
	}
	srv := &http.Server{Handler: s.Handler()}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })
	return true
}

func TestFindByCertificate(t *testing.T) {
	mine, other := newServer(t), newServer(t)
	// two machines on one port, at two loopback addresses: only one has the certificate HEMB paired with
	probe, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Skip("no 127.0.0.2 here:", err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	probe.Close()
	if !serveAt(t, other, "127.0.0.2:"+strconv.Itoa(port)) || !serveAt(t, mine, "127.0.0.3:"+strconv.Itoa(port)) {
		t.Skip("can't listen on 127.0.0.2/3 here")
	}
	addrs := []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("127.0.0.2"),
		netip.MustParseAddr("127.0.0.3"), netip.MustParseAddr("127.0.0.4")}
	if got := Find(ctx(t), addrs, port, mine.Fingerprint); got != "127.0.0.3" {
		t.Errorf("found %q, want 127.0.0.3", got)
	}
	if got := Find(ctx(t), addrs, port, "sha256:00"); got != "" {
		t.Errorf("a certificate nobody has was found at %q", got)
	}
	if got := Find(ctx(t), nil, port, mine.Fingerprint); got != "" {
		t.Errorf("no addresses, found %q", got)
	}
}
