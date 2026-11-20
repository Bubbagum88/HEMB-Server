//go:build windows

package discover

import (
	"net/netip"
	"syscall"
	"unsafe"
)

// multicastFrom makes a socket send its multicast queries out of the adapter that owns local, so a question
// meant for one listed network never leaves on another.
func multicastFrom(local netip.Addr) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		a := local.As4()
		var serr error
		err := c.Control(func(fd uintptr) {
			serr = syscall.Setsockopt(syscall.Handle(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF, (*byte)(unsafe.Pointer(&a[0])), 4)
		})
		if err != nil {
			return err
		}
		return serr
	}
}
