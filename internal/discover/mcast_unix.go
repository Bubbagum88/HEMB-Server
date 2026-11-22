//go:build linux || darwin || freebsd || netbsd || openbsd

package discover

import (
	"net/netip"
	"syscall"
)

// multicastFrom makes a socket send its multicast queries out of the adapter that owns local, so a question
// meant for one listed network never leaves on another.
func multicastFrom(local netip.Addr) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			serr = syscall.SetsockoptInet4Addr(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF, local.As4())
		})
		if err != nil {
			return err
		}
		return serr
	}
}
