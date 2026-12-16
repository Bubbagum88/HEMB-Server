package scan

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"syscall"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
)

// fakeNet stands in for the network during a scan: it records every address dialed and answers only the
// machines it is told about, so a test can check that a scan never touches anything outside the networks the
// person listed.
type fakeNet struct {
	mu     sync.Mutex
	dialed map[string]bool         // host
	ports  map[string]map[int]bool // host -> open ports
	refuse map[string]bool         // hosts that answer every knock with "connection refused"
	arp    []string                // what the ARP table says
}

func newFakeNet() *fakeNet {
	return &fakeNet{dialed: map[string]bool{}, ports: map[string]map[int]bool{}, refuse: map[string]bool{}}
}

func (f *fakeNet) dial(ctx context.Context, _, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var p int
	for _, c := range port {
		p = p*10 + int(c-'0')
	}
	f.mu.Lock()
	f.dialed[host] = true
	open, refused := f.ports[host][p], f.refuse[host]
	f.mu.Unlock()
	switch {
	case open:
		a, b := net.Pipe()
		b.Close()
		return a, nil
	case refused || f.ports[host] != nil:
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	}
	<-ctx.Done() // nobody there: silence until the knock gives up
	return nil, ctx.Err()
}

func (f *fakeNet) install(t *testing.T) {
	t.Helper()
	oldDial, oldARP := dial, readNeighbors
	dial = f.dial
	readNeighbors = func() []string { return f.arp }
	t.Cleanup(func() { dial, readNeighbors = oldDial, oldARP })
}

func (f *fakeNet) touched() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for h := range f.dialed {
		out = append(out, h)
	}
	return out
}

func noCatalog() *catalog.Catalog { return &catalog.Catalog{} }

func TestScanOnlyTouchesTheListedNetwork(t *testing.T) {
	f := newFakeNet()
	f.ports["192.168.1.2"] = map[int]bool{80: true} // answers a knock; the mesh port is closed
	f.refuse["192.168.1.5"] = true
	f.ports["192.168.2.2"] = map[int]bool{80: true, MeshPort: true} // the next network over: never asked
	// The ARP table knows machines on every network this one is on, and a firewalled PC on the listed one.
	f.arp = []string{"192.168.1.6", "192.168.2.2", "10.0.0.1"}
	f.install(t)

	listed := netip.MustParsePrefix("192.168.1.0/29")
	res, err := Run(context.Background(), noCatalog(), []netip.Prefix{listed}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range f.touched() {
		if !listed.Contains(netip.MustParseAddr(h)) {
			t.Errorf("the scan dialed %s, outside the listed %s", h, listed)
		}
	}
	if len(res.Swept) != 1 || res.Swept[0] != "192.168.1.0/29" {
		t.Errorf("swept %v, want only the listed network", res.Swept)
	}
	// .2 answered, .5 refused (someone is there), .6 is only in the ARP table: three machines. 192.168.2.2 and
	// 10.0.0.1 are in the ARP table too but not on the listed network.
	if res.Live != 3 {
		t.Errorf("%d machines counted live, want 3", res.Live)
	}
}

func TestScanRefusesNetworksItShouldNotSweep(t *testing.T) {
	for _, n := range []string{
		"10.0.0.0/8",     // millions of addresses
		"192.168.0.0/16", // still too big
		"8.8.8.0/24",     // someone else's network
		"19.168.1.0/24",  // a typo for 192.168.1.0/24
		"fd00::/120",     // IPv6: not swept
	} {
		t.Run(n, func(t *testing.T) {
			f := newFakeNet()
			f.install(t)
			nets := []netip.Prefix{netip.MustParsePrefix("192.168.1.0/30"), netip.MustParsePrefix(n)}
			if _, err := Run(context.Background(), noCatalog(), nets, nil, nil); err == nil {
				t.Fatalf("%s should be refused", n)
			}
			if got := f.touched(); len(got) != 0 {
				t.Errorf("refused scan still dialed %v: a bad network in the list must stop the scan before it starts", got)
			}
		})
	}
}

func TestScanAcceptsHomeAndVPNNetworks(t *testing.T) {
	for _, n := range []string{"192.168.1.0/24", "10.20.30.0/24", "172.16.4.0/22", "100.100.1.0/24"} {
		if _, err := Hosts(netip.MustParsePrefix(n)); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
}

func TestScanWithNoNetworksTouchesNothing(t *testing.T) {
	f := newFakeNet()
	f.arp = []string{"192.168.1.6"}
	f.install(t)
	res, err := Run(context.Background(), noCatalog(), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.touched()) != 0 || res.Live != 0 || len(res.Swept) != 0 {
		t.Errorf("no networks given, yet dialed %v, %d live, swept %v", f.touched(), res.Live, res.Swept)
	}
}

func TestScanStopsWhenCancelled(t *testing.T) {
	f := newFakeNet()
	f.install(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Run(ctx, noCatalog(), []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Live != 0 || len(res.Found) != 0 {
		t.Errorf("a cancelled scan reported %d live, found %v", res.Live, res.Found)
	}
	if n := len(f.touched()); n > 0 {
		t.Errorf("a scan cancelled before it began dialed %d addresses", n)
	}
}

func TestSmallNetworkIsSweptWithoutKnocking(t *testing.T) {
	// A small network (four addresses or fewer) skips the knock round and sweeps every address directly.
	f := newFakeNet()
	f.ports["192.168.1.1"] = map[int]bool{}
	f.install(t)
	var progress [][2]int
	res, err := Run(context.Background(), noCatalog(), []netip.Prefix{netip.MustParsePrefix("192.168.1.0/30")}, nil,
		func(done, total int) { progress = append(progress, [2]int{done, total}) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Live != 2 {
		t.Errorf("a /30 has two addresses to sweep, got %d", res.Live)
	}
	if len(progress) == 0 || progress[len(progress)-1][0] != progress[len(progress)-1][1] {
		t.Errorf("progress never reached the end: %v", progress)
	}
	for _, h := range f.touched() {
		if h != "192.168.1.1" && h != "192.168.1.2" {
			t.Errorf("dialed %s", h)
		}
	}
}
