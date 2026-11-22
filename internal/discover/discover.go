// Package discover finds speakers, TVs and Cast devices so they can become players in Home Assistant and Music
// Assistant (docs/devices.md). Home Assistant does the finding first: it already watches the network by
// zeroconf and SSDP and keeps a "Discovered" card for each new device, and HEMB reads those cards and presses
// Configure on them (internal/ha). HEMB's own listening is the second way, for when HA isn't set up yet or
// can't see a network: it sends mDNS and SSDP questions only on networks the person listed, keeps only answers
// from those networks, and names each device by what the device says about itself (its mDNS TXT record or
// UPnP description), never by an open port. Which devices it knows is data: catalog/devices/integrations.json.
package discover

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
)

// Heard is one device that answered, with what it said and the kinds of device that makes it.
type Heard struct {
	Host  string   `json:"host"`
	Name  string   `json:"name"`
	Model string   `json:"model,omitempty"`
	Maker string   `json:"maker,omitempty"`
	Said  []string `json:"said"` // how it answered: "mDNS _googlecast._tcp", "SSDP roku:ecp"
	// UPnPName is the name its UPnP description gives, when that differs from Name (a receiver can be
	// "Living room" to Cast and "Denon AVR-X2800H" to DLNA); HA's SSDP cards use this one.
	UPnPName string                      `json:"upnp_name,omitempty"`
	Kinds    []catalog.DeviceIntegration `json:"kinds"`
}

// Options tune Listen; the zero value is right for a real network.
type Options struct {
	Wait time.Duration // how long to collect answers (default 3s)
	// Locals are the addresses to ask from. Empty: this machine's addresses inside the listed networks.
	Locals []netip.Addr
	// MDNS and SSDP are where questions go (default the standard multicast groups); tests point them at fakes.
	MDNS, SSDP string
}

// ErrNoNetwork means none of this machine's addresses is on a listed network, so there's nowhere to ask.
var ErrNoNetwork = errors.New("this machine has no address on the networks you listed, so HEMB can't ask there (mDNS and SSDP only reach the network a machine is on)")

// Listen asks the listed networks which speakers, TVs and Cast devices are there. Nothing is sent on a network
// that isn't listed, and answers from outside them are dropped.
func Listen(ctx context.Context, d catalog.Devices, nets []netip.Prefix, o Options) ([]Heard, error) {
	if len(nets) == 0 {
		return nil, errors.New("no network listed: HEMB only listens on networks you name")
	}
	if o.Wait == 0 {
		o.Wait = 3 * time.Second
	}
	if o.MDNS == "" {
		o.MDNS = "224.0.0.251:5353"
	}
	if o.SSDP == "" {
		o.SSDP = "239.255.255.250:1900"
	}
	locals := o.Locals
	if len(locals) == 0 {
		locals = localsIn(nets)
	}
	if len(locals) == 0 {
		return nil, ErrNoNetwork
	}
	services, targets := d.MDNSTypes(), d.SSDPTargets()
	hosts := map[netip.Addr]*answers{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var firstErr error
	for _, local := range locals {
		wg.Add(1)
		go func(local netip.Addr) {
			defer wg.Done()
			err := ask(ctx, local, nets, services, targets, o, func(from netip.Addr, m []mdnsAnswer, s *ssdpAnswer) {
				mu.Lock()
				defer mu.Unlock()
				a := hosts[from]
				if a == nil {
					a = &answers{}
					hosts[from] = a
				}
				a.mdns = append(a.mdns, m...)
				if s != nil {
					a.ssdp = append(a.ssdp, *s)
				}
			})
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
			}
		}(local)
	}
	wg.Wait()
	if len(hosts) == 0 && firstErr != nil {
		return nil, firstErr
	}
	var out []Heard
	for addr, a := range hosts {
		if h, ok := identify(ctx, d, addr, a); ok {
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		x, _ := netip.ParseAddr(out[i].Host)
		y, _ := netip.ParseAddr(out[j].Host)
		return x.Less(y)
	})
	return out, nil
}

type answers struct {
	mdns []mdnsAnswer
	ssdp []ssdpAnswer
}

// localsIn lists this machine's IPv4 addresses that sit inside the listed networks.
func localsIn(nets []netip.Prefix) []netip.Addr {
	var out []netip.Addr
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagMulticast == 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP.To4())
			if ok && inAny(ip, nets) {
				out = append(out, ip)
			}
		}
	}
	return out
}

func inAny(a netip.Addr, nets []netip.Prefix) bool {
	a = a.Unmap()
	for _, n := range nets {
		if n.Contains(a) {
			return true
		}
	}
	return false
}

// ask sends every question from one local address and hands each answer from a listed network to got.
func ask(ctx context.Context, local netip.Addr, nets []netip.Prefix, services, targets []string, o Options,
	got func(from netip.Addr, m []mdnsAnswer, s *ssdpAnswer)) error {
	lc := net.ListenConfig{Control: multicastFrom(local)}
	pc, err := lc.ListenPacket(ctx, "udp4", netip.AddrPortFrom(local, 0).String())
	if err != nil {
		return fmt.Errorf("can't open a socket on %s: %v", local, err)
	}
	defer pc.Close()
	mdnsTo, err := net.ResolveUDPAddr("udp4", o.MDNS)
	if err != nil {
		return err
	}
	ssdpTo, err := net.ResolveUDPAddr("udp4", o.SSDP)
	if err != nil {
		return err
	}
	id := uint16(rand.Intn(0xFFFF) + 1)
	for _, s := range services {
		if _, err := pc.WriteTo(mdnsQuery(id, s), mdnsTo); err != nil {
			return fmt.Errorf("can't send on %s: %v", local, err)
		}
	}
	for _, st := range targets {
		if _, err := pc.WriteTo(msearch(st), ssdpTo); err != nil {
			return fmt.Errorf("can't send on %s: %v", local, err)
		}
	}
	deadline := time.Now().Add(o.Wait)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	pc.SetReadDeadline(deadline)
	buf := make([]byte, 9000)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			return nil // the deadline: done listening
		}
		ua, ok := from.(*net.UDPAddr)
		if !ok {
			continue
		}
		addr, ok := netip.AddrFromSlice(ua.IP)
		if !ok || !inAny(addr, nets) {
			continue // only answers from a listed network count
		}
		addr = addr.Unmap()
		pkt := buf[:n]
		if strings.HasPrefix(string(pkt), "HTTP/") {
			if s, ok := parseSSDP(pkt); ok {
				got(addr, nil, &s)
			}
			continue
		}
		recs, _ := parseDNS(pkt) // keep what parsed even if the message ends early
		if m := readAnswers(recs, services); len(m) > 0 {
			got(addr, m, nil)
		}
	}
}

// identify names one device from what it said, and matches it to the kinds of device in the catalog.
func identify(ctx context.Context, d catalog.Devices, addr netip.Addr, a *answers) (Heard, bool) {
	h := Heard{Host: addr.String()}
	said := map[string]bool{}
	services := map[string]bool{}
	var instances []string // mDNS instance names: the name of last resort
	for _, m := range a.mdns {
		services[m.Service] = true
		said["mDNS "+m.Service] = true
		txt := m.TXT
		pick(&h.Name, txt["fn"])                           // Google Cast: the name people gave it
		pick(&h.Model, txt["md"], txt["model"], txt["am"]) // Cast, AirPlay
		if _, name, ok := strings.Cut(m.Instance, "@"); ok && m.Service == "_raop._tcp" {
			instances = append(instances, name) // AirPlay instance names are "MAC@Name"
		} else {
			instances = append(instances, m.Instance)
		}
	}
	var desc description
	described := false
	for _, s := range a.ssdp {
		said["SSDP "+s.ST] = true
		if !described && s.Location != "" {
			if dd, err := describe(ctx, s.Location, addr); err == nil {
				desc, described = dd, true
			}
		}
	}
	pick(&h.Name, desc.FriendlyName)
	pick(&h.Name, instances...)
	if desc.FriendlyName != h.Name {
		h.UPnPName = desc.FriendlyName
	}
	pick(&h.Model, desc.ModelName)
	pick(&h.Maker, desc.Manufacturer)

	for _, k := range d.Integrations {
		if matches(k, services, a.ssdp, desc) {
			h.Kinds = append(h.Kinds, k)
		}
	}
	if len(h.Kinds) == 0 {
		return h, false
	}
	for s := range said {
		h.Said = append(h.Said, s)
	}
	sort.Strings(h.Said)
	if h.Name == "" {
		h.Name = h.Host
	}
	return h, true
}

func matches(k catalog.DeviceIntegration, services map[string]bool, ssdp []ssdpAnswer, desc description) bool {
	for _, t := range k.MDNS {
		if services[t] {
			return true
		}
	}
	for _, m := range k.SSDP {
		st := false
		for _, s := range ssdp {
			st = st || strings.EqualFold(s.ST, m.ST)
		}
		st = st || strings.EqualFold(desc.DeviceType, m.ST)
		if st && (m.Manufacturer == "" || strings.EqualFold(desc.Manufacturer, m.Manufacturer)) {
			return true
		}
	}
	return false
}

func pick(dst *string, vals ...string) {
	if *dst != "" {
		return
	}
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			*dst = v
			return
		}
	}
}
