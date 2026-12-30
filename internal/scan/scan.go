// Package scan finds the pieces of a home that are already running: it sweeps the local network for the
// ports the catalog knows, asks whatever answers what it is (each component's "identify" block), and
// notices another HEMB whose config can be picked up (a reinstall of an existing mesh).
package scan

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/probe"
)

// MeshPort is where `hemb serve` listens by default; scan asks it for its config.
const MeshPort = 8780

// Found is one piece of software answering on the network.
type Found struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Detail string `json:"detail"`
	Sure   bool   `json:"sure"` // false: only the port matched
	Local  bool   `json:"local"`
}

// Mesh is another HEMB found on the network, with the config it runs.
type Mesh struct {
	Host    string        `json:"host"`
	Machine string        `json:"machine"`
	Version string        `json:"version"`
	Config  config.Config `json:"config"`
}

type Result struct {
	Found  []Found  `json:"found"`
	Meshes []Mesh   `json:"meshes"`
	Swept  []string `json:"swept"`
	Live   int      `json:"live"` // machines that answered
}

// Seen is a network this machine has an address on: only ever offered as a suggestion, never scanned
// unless the person picks it.
type Seen struct {
	Prefix netip.Prefix
	Iface  string
	Addr   string
}

// Visible lists the private networks this machine is on, with the adapter name.
func Visible() []Seen {
	var out []Seen
	seen := map[netip.Prefix]bool{}
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP.To4())
			if !ok || !ip.IsPrivate() {
				continue
			}
			ones, _ := ipn.Mask.Size()
			if ones < 22 {
				ones = 24 // a /16 home is rare; offer the /24 around this machine and let them widen it
			}
			p := netip.PrefixFrom(ip, ones).Masked()
			if !seen[p] {
				seen[p] = true
				out = append(out, Seen{Prefix: p, Iface: ifc.Name, Addr: ip.String()})
			}
		}
	}
	return out
}

// Networks returns the home networks this machine is on (each as a /24 around its address), and its
// own addresses. Loopback, link-local and public addresses are skipped.
func Networks() (nets []netip.Prefix, own map[string]bool) {
	own = map[string]bool{}
	seen := map[netip.Prefix]bool{}
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP.To4())
			if !ok || !ip.IsPrivate() {
				continue
			}
			own[ip.String()] = true
			p := netip.PrefixFrom(ip, 24).Masked()
			if !seen[p] {
				seen[p] = true
				nets = append(nets, p)
			}
		}
	}
	return nets, own
}

// Hosts lists the addresses in a network (at most a /22, so a typo can't start a sweep of millions). Only home
// networks are accepted: private ranges, and the 100.64.0.0/10 range Tailscale and other VPNs hand out. A public
// network (a typo like 19.168.1.0/24) would mean knocking on strangers' machines.
func Hosts(p netip.Prefix) ([]netip.Addr, error) {
	p = p.Masked()
	if !p.Addr().Is4() || p.Bits() < 22 {
		return nil, fmt.Errorf("%s: give an IPv4 network of /22 or smaller (like 192.168.1.0/24)", p)
	}
	if !p.Addr().IsPrivate() && !cgnat.Contains(p.Addr()) {
		return nil, fmt.Errorf("%s isn't a home network: give a private one (192.168.x.x, 10.x.x.x, 172.16-31.x.x) or a VPN one (100.64-127.x.x)", p)
	}
	var out []netip.Addr
	for a := p.Addr().Next(); p.Contains(a.Next()); a = a.Next() { // skips the network and broadcast addresses
		out = append(out, a)
	}
	return out, nil
}

// cgnat is the shared address range VPNs like Tailscale use for the machines on them.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// dial opens the sweep's and the knocks' connections; tests replace it to see every address a scan touches.
var dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

type target struct {
	host string
	port int
}

// Run sweeps the networks. progress (may be nil) is told how far along it is.
func Run(ctx context.Context, cat *catalog.Catalog, nets []netip.Prefix, own map[string]bool, progress func(done, total int)) (Result, error) {
	var res Result
	byPort := map[int][]catalog.Component{}
	for _, c := range cat.List {
		if p := c.IdentifyPort(); p != 0 {
			byPort[p] = append(byPort[p], c)
		}
	}
	ports := []int{MeshPort}
	for p := range byPort {
		ports = append(ports, p)
	}
	sort.Ints(ports)

	var hosts []string
	for _, n := range nets {
		hs, err := Hosts(n)
		if err != nil {
			return res, err
		}
		res.Swept = append(res.Swept, n.String())
		for _, h := range hs {
			hosts = append(hosts, h.String())
		}
	}

	// 1. Which addresses have a machine behind them (one knock round; empty addresses cost one timeout).
	if len(hosts) > 4 {
		hosts = liveHosts(ctx, hosts, progress)
	}
	res.Live = len(hosts)

	// 2. Which of the catalog's ports are open on those machines.
	open := sweep(ctx, hosts, ports, progress)

	// 3. Ask each open port what it is.
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 32)
	for _, t := range open {
		wg.Add(1)
		sem <- struct{}{}
		go func(t target) {
			defer wg.Done()
			defer func() { <-sem }()
			if t.port == MeshPort {
				if m, ok := askMesh(ctx, t.host); ok {
					mu.Lock()
					res.Meshes = append(res.Meshes, m)
					mu.Unlock()
				}
			}
			for _, f := range identify(ctx, t, byPort[t.port]) {
				f.Local = own[f.Host]
				mu.Lock()
				res.Found = append(res.Found, f)
				mu.Unlock()
			}
		}(t)
	}
	wg.Wait()
	sort.Slice(res.Found, func(i, j int) bool {
		a, b := res.Found[i], res.Found[j]
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		if a.Sure != b.Sure {
			return a.Sure
		}
		return ipLess(a.Host, b.Host)
	})
	return res, nil
}

func sweep(ctx context.Context, hosts []string, ports []int, progress func(done, total int)) []target {
	var all []target
	for _, h := range hosts {
		for _, p := range ports {
			all = append(all, target{h, p})
		}
	}
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		open []target
		done int
	)
	sem := make(chan struct{}, 256)
	for _, t := range all {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(t target) {
			defer wg.Done()
			defer func() { <-sem }()
			dctx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
			c, err := dial(dctx, "tcp", net.JoinHostPort(t.host, strconv.Itoa(t.port)))
			cancel()
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				c.Close()
				open = append(open, t)
			}
			done++
			if progress != nil && (done%200 == 0 || done == len(all)) {
				progress(done, len(all))
			}
		}(t)
	}
	wg.Wait()
	return open
}

// IdentifyAt asks one address the person named what it is: the components the catalog expects on that port
// first, and when none of them answer, every component that says how to recognize it. Nothing else on the
// network is touched.
func IdentifyAt(ctx context.Context, cat *catalog.Catalog, host string, port int) []Found {
	var onPort, all []catalog.Component
	for _, c := range cat.List {
		if c.Identify == nil {
			continue
		}
		all = append(all, c)
		if c.IdentifyPort() == port {
			onPort = append(onPort, c)
		}
	}
	t := target{host: host, port: port}
	if f := identify(ctx, t, onPort); len(f) > 0 {
		return f
	}
	var sure []Found
	for _, f := range identify(ctx, t, all) {
		if f.Sure { // an open port alone says nothing on a port the program doesn't usually use
			sure = append(sure, f)
		}
	}
	return sure
}

// identify asks the open port, once per way of asking, and keeps the components whose words match.
func identify(ctx context.Context, t target, cands []catalog.Component) []Found {
	answers := map[string]probe.Result{} // per probe kind / path, so one port is asked each way only once
	ask := func(c catalog.Component) probe.Result {
		id := c.Identify
		key := id.Probe + " " + id.Method + " " + id.Path + " " + id.Body
		if r, ok := answers[key]; ok {
			return r
		}
		cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		port := strconv.Itoa(t.port)
		var r probe.Result
		switch id.Probe {
		case "http":
			status, title, text, err := probe.Page(cctx, t.host, port, id.Path, id.Method, id.Body)
			switch {
			case err != nil:
				r = probe.Result{Detail: err.Error()}
			case status == 404:
				r = probe.Result{Detail: "page not found"}
			default:
				first := "web page answers"
				if title != "" {
					first = "web page " + strconv.Quote(title)
				}
				if m := versionRE.FindStringSubmatch(text); m != nil {
					first += ", version " + m[1]
				}
				r = probe.Result{OK: true, Detail: first + "\n" + text}
			}
		case "line":
			line, err := probe.Line(cctx, t.host, port, id.Body)
			if err != nil {
				r = probe.Result{Detail: err.Error()}
			} else {
				r = probe.Result{OK: true, Detail: line}
			}
		case "tcp":
			r = probe.Result{OK: true, Detail: "port " + port + " open"}
		default:
			r = probe.Run(cctx, probe.Target{Kind: id.Probe, Host: t.host, Port: port})
			if id.Probe == "mqtt" && strings.HasPrefix(r.Detail, "MQTT broker") {
				r.OK = true // a broker that refuses an anonymous login is still a broker
			}
		}
		answers[key] = r
		return r
	}
	var out []Found
	for _, c := range cands {
		r := ask(c)
		if !r.OK {
			continue
		}
		low := strings.ToLower(r.Detail)
		match := len(c.Identify.Contains) == 0
		for _, w := range c.Identify.Contains {
			match = match || strings.Contains(low, strings.ToLower(w))
		}
		for _, w := range c.Identify.Excludes {
			if strings.Contains(low, strings.ToLower(w)) {
				match = false
			}
		}
		if !match {
			continue
		}
		out = append(out, Found{
			ID: c.ID, Name: c.Name, Host: t.host, Port: t.port,
			Detail: firstLine(r.Detail), Sure: c.Identify.Probe != "tcp",
		})
	}
	return out
}

func askMesh(ctx context.Context, host string) (Mesh, bool) {
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	status, _, text, err := probe.Page(cctx, host, strconv.Itoa(MeshPort), "/api/mesh", "", "")
	if err != nil || status != 200 {
		return Mesh{}, false
	}
	_, body, _ := strings.Cut(text, "\n") // Page puts the Server header first
	var m struct {
		Version string          `json:"hemb"`
		Machine string          `json:"machine"`
		Config  json.RawMessage `json:"config"`
	}
	if json.Unmarshal([]byte(body), &m) != nil || len(m.Config) == 0 {
		return Mesh{}, false
	}
	cfg := config.Default()
	if json.Unmarshal(m.Config, &cfg) != nil {
		return Mesh{}, false
	}
	return Mesh{Host: host, Machine: m.Machine, Version: m.Version, Config: cfg}, true
}

var versionRE = regexp.MustCompile(`"(?:[Vv]ersion|serverVersion|ProductVersion)"\s*:\s*"([^"]{1,40})"`)

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 120 {
		s = s[:120] + "…"
	}
	return s
}

func ipLess(a, b string) bool {
	x, e1 := netip.ParseAddr(a)
	y, e2 := netip.ParseAddr(b)
	if e1 != nil || e2 != nil {
		return a < b
	}
	return x.Less(y)
}
