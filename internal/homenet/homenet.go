// Package homenet says whether an address belongs to the home: this machine, the home's private networks, or a VPN
// this machine is on (Tailscale, Headscale, NetBird and others hand out 100.64.0.0/10 addresses).
package homenet

import (
	"net"
	"net/netip"
)

// VPN is the shared address range (RFC 6598) mesh VPNs give their machines.
var VPN = netip.MustParsePrefix("100.64.0.0/10")

// LocalAddrs lists this machine's addresses (replaced in tests, here and in the packages that use this one).
var LocalAddrs = func() []netip.Addr {
	var out []netip.Addr
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(n.IP); ok {
				out = append(out, ip.Unmap())
			}
		}
	}
	return out
}

// OnVPN reports whether this machine has an address on a mesh VPN.
func OnVPN() bool {
	for _, a := range LocalAddrs() {
		if VPN.Contains(a) {
			return true
		}
	}
	return false
}

// Client reports whether a request from a may be answered as one from the home: this machine, a private or
// link-local address, or a VPN address while this machine is on that VPN itself. An ISP's carrier-grade NAT uses the
// same range, but then this machine has no address there, so those stay outside.
func Client(a netip.Addr) bool {
	a = a.Unmap()
	if a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() {
		return true
	}
	return VPN.Contains(a) && OnVPN()
}

// ClientAt is Client for a request's RemoteAddr ("host:port").
func ClientAt(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	a, err := netip.ParseAddr(host)
	return err == nil && Client(a)
}
