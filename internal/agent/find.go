package agent

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

// Find looks for the agent whose certificate has fingerprint fp on the given addresses (the networks the person
// listed, never others), at port. The certificate is the machine's identity: it stays when DHCP gives the machine a
// new address, and nothing else can show it. It returns the address that answered, or "" when none did.
func Find(ctx context.Context, addrs []netip.Addr, port int, fp string) string {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	found := make(chan string, 1)
	sem := make(chan struct{}, 64)
	var wg sync.WaitGroup
	for _, a := range addrs {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(a netip.Addr) {
			defer wg.Done()
			defer func() { <-sem }()
			c, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
			defer cancel()
			if got, err := peerFingerprint(c, net.JoinHostPort(a.String(), strconv.Itoa(port))); err == nil && got == fp {
				select {
				case found <- a.String():
				default:
				}
				stop() // found: the other knocks can end
			}
		}(a)
	}
	go func() { wg.Wait(); close(found) }()
	return <-found
}
