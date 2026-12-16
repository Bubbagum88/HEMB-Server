package homenet

import (
	"net/netip"
	"testing"
)

func TestClient(t *testing.T) {
	old := LocalAddrs
	t.Cleanup(func() { LocalAddrs = old })
	on := func(addrs ...string) {
		LocalAddrs = func() []netip.Addr {
			var out []netip.Addr
			for _, a := range addrs {
				out = append(out, netip.MustParseAddr(a))
			}
			return out
		}
	}

	on("127.0.0.1", "192.168.1.52")
	for addr, want := range map[string]bool{
		"127.0.0.1:5000":         true,
		"[::1]:5000":             true,
		"192.168.1.20:5000":      true,
		"10.0.0.4:1":             true,
		"172.20.0.2:1":           true, // a Docker bridge
		"169.254.10.1:1":         true,
		"[fe80::1]:1":            true,
		"[::ffff:192.168.1.9]:1": true,
		"100.101.102.103:1":      false, // a VPN address, but this machine isn't on a VPN: an ISP's CGNAT neighbor
		"8.8.8.8:1":              false,
		"[2001:db8::1]:1":        false,
		"not an address":         false,
	} {
		if got := ClientAt(addr); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
	}

	on("127.0.0.1", "192.168.1.52", "100.88.1.4") // Tailscale is up here
	if !OnVPN() {
		t.Error("OnVPN")
	}
	if !ClientAt("100.101.102.103:1") {
		t.Error("another machine on the same VPN is home")
	}
	if ClientAt("100.128.0.1:1") || ClientAt("8.8.8.8:1") {
		t.Error("outside 100.64.0.0/10, or public: never home")
	}
}
