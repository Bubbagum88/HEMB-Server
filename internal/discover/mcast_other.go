//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !windows

package discover

import (
	"net/netip"
	"syscall"
)

// multicastFrom: on other systems the socket is only bound to the listed network's address, and answers from
// outside the listed networks are dropped either way.
func multicastFrom(netip.Addr) func(network, address string, c syscall.RawConn) error { return nil }
