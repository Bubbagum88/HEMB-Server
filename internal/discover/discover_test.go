package discover

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/miekg/dns"
)

func devices(t *testing.T) catalog.Devices {
	t.Helper()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Devices.Integrations) == 0 {
		t.Fatal("catalog has no devices/integrations.json")
	}
	return cat.Devices
}

// --- a tiny DNS response writer for the fake responders ---

func name(n string) []byte {
	var b []byte
	for _, l := range strings.Split(n, ".") {
		b = append(b, byte(len(l)))
		b = append(b, l...)
	}
	return append(b, 0)
}

func rr(owner []byte, typ uint16, data []byte) []byte {
	b := append([]byte{}, owner...)
	b = binary.BigEndian.AppendUint16(b, typ)
	b = binary.BigEndian.AppendUint16(b, 0x8001) // IN, cache flush
	b = binary.BigEndian.AppendUint32(b, 120)
	b = binary.BigEndian.AppendUint16(b, uint16(len(data)))
	return append(b, data...)
}

func txt(kv ...string) []byte {
	var b []byte
	for _, s := range kv {
		b = append(b, byte(len(s)))
		b = append(b, s...)
	}
	return b
}

// castResponse is what a Chromecast answers to a PTR question for _googlecast._tcp. The SRV target is written
// with a compression pointer back to ".local" in the question-free answer, as real responders do.
func castResponse(id uint16) []byte {
	b := make([]byte, 12)
	binary.BigEndian.PutUint16(b[0:], id)
	binary.BigEndian.PutUint16(b[2:], 0x8400)
	binary.BigEndian.PutUint16(b[6:], 1)  // answers
	binary.BigEndian.PutUint16(b[10:], 3) // additional
	svcOff := len(b)
	svc := name("_googlecast._tcp.local")
	inst := append([]byte{byte(len("Chromecast-abc"))}, "Chromecast-abc"...)
	inst = append(inst, 0xC0|byte(svcOff>>8), byte(svcOff)) // "Chromecast-abc" + pointer to "_googlecast._tcp.local"
	b = append(b, rr(svc, dns.TypePTR, inst)...)
	b = append(b, rr(inst, dns.TypeTXT, txt("id=abc", "md=Google Nest Mini", "fn=Kitchen speaker"))...)
	srv := []byte{0, 0, 0, 0, 0x1F, 0x49} // priority, weight, port 8009
	srv = append(srv, name("abc.local")...)
	b = append(b, rr(inst, dns.TypeSRV, srv)...)
	b = append(b, rr(name("abc.local"), dns.TypeA, []byte{127, 0, 0, 1})...)
	return b
}

func TestParseCastAnswer(t *testing.T) {
	recs, err := parseDNS(castResponse(7))
	if err != nil {
		t.Fatal(err)
	}
	got := readAnswers(recs, []string{"_googlecast._tcp"})
	if len(got) != 1 || got[0].Instance != "Chromecast-abc" || got[0].Port != 8009 || got[0].TXT["fn"] != "Kitchen speaker" {
		t.Fatalf("answers = %+v", got)
	}
	if _, err := parseDNS(castResponse(7)[:40]); err == nil {
		t.Fatal("a cut-off message must be an error")
	}
}

func TestQueryShape(t *testing.T) {
	var m dns.Msg
	if err := m.Unpack(mdnsQuery(9, "_googlecast._tcp")); err != nil {
		t.Fatal(err)
	}
	if m.Id != 9 || m.Response || m.RecursionDesired || len(m.Question) != 1 {
		t.Fatalf("want one plain question: %+v", m.MsgHdr)
	}
	if q := m.Question[0]; q.Name != "_googlecast._tcp.local." || q.Qtype != dns.TypePTR || q.Qclass != dns.ClassINET {
		t.Fatalf("question %+v", q)
	}
}

// Names with spaces, dots and non-ASCII letters come back as plain text, not the library's escapes.
func TestParseEscapedNames(t *testing.T) {
	b := make([]byte, 12)
	binary.BigEndian.PutUint16(b[2:], 0x8400)
	binary.BigEndian.PutUint16(b[6:], 1)
	binary.BigEndian.PutUint16(b[10:], 1)
	inst := append([]byte{byte(len("Küche Box.2"))}, "Küche Box.2"...)
	inst = append(inst, name("_spotify-connect._tcp.local")...)
	b = append(b, rr(name("_spotify-connect._tcp.local"), dns.TypePTR, inst)...)
	b = append(b, rr(inst, dns.TypeTXT, txt(`CPath=/zc "x"`, "VERSION=1.0"))...)
	recs, err := parseDNS(b)
	if err != nil {
		t.Fatal(err)
	}
	got := readAnswers(recs, []string{"_spotify-connect._tcp"})
	if len(got) != 1 || got[0].Instance != "Küche Box.2" || got[0].TXT["cpath"] != `/zc "x"` || got[0].TXT["version"] != "1.0" {
		t.Fatalf("answers = %+v", got)
	}
	if u := unescape(`a\-12\0651`); u != "a-12A1" {
		t.Errorf("unescape: %q", u)
	}
}

const tvDescription = `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0"><device>
<deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType>
<friendlyName>Living Room TV</friendlyName><manufacturer>Samsung Electronics</manufacturer><modelName>QN55</modelName>
</device></root>`

// fakeNetwork runs a fake mDNS responder (a Chromecast) and a fake SSDP responder (a DLNA TV with its UPnP
// description) on 127.0.0.1, plus a device on 127.0.0.2 that answers too.
func fakeNetwork(t *testing.T) (mdnsAddr, ssdpAddr string) {
	desc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tvDescription) }))
	t.Cleanup(desc.Close)

	m, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	stranger, err := net.ListenPacket("udp4", "127.0.0.2:0")
	if err != nil {
		t.Skip("no 127.0.0.2 on this machine")
	}
	t.Cleanup(func() { stranger.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := m.ReadFrom(buf)
			if err != nil {
				return
			}
			if strings.Contains(string(buf[:n]), "_googlecast") {
				id := binary.BigEndian.Uint16(buf)
				m.WriteTo(castResponse(id), from)
				stranger.WriteTo(castResponse(id), from) // from outside the listed network: must be dropped
			}
		}
	}()

	s, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := s.ReadFrom(buf)
			if err != nil {
				return
			}
			if strings.Contains(string(buf[:n]), "ST: urn:schemas-upnp-org:device:MediaRenderer:1\r\n") {
				s.WriteTo([]byte("HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nST: urn:schemas-upnp-org:device:MediaRenderer:1\r\n"+
					"USN: uuid:tv::urn:schemas-upnp-org:device:MediaRenderer:1\r\nLOCATION: "+desc.URL+"/dmr.xml\r\n\r\n"), from)
			}
		}
	}()
	return m.LocalAddr().String(), s.LocalAddr().String()
}

func TestListen(t *testing.T) {
	mdnsAddr, ssdpAddr := fakeNetwork(t)
	nets := []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	heard, err := Listen(context.Background(), devices(t), nets, Options{
		Wait: 700 * time.Millisecond, Locals: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, MDNS: mdnsAddr, SSDP: ssdpAddr,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(heard) != 1 {
		t.Fatalf("want one device (both fakes share 127.0.0.1; 127.0.0.2 isn't listed), got %+v", heard)
	}
	h := heard[0]
	if h.Name != "Kitchen speaker" || h.UPnPName != "Living Room TV" || h.Model != "Google Nest Mini" || h.Maker != "Samsung Electronics" {
		t.Errorf("identity = %+v", h)
	}
	domains := map[string]bool{}
	for _, k := range h.Kinds {
		domains[k.Domain] = true
	}
	if !domains["cast"] || !domains["dlna_dmr"] || domains["denonavr"] {
		t.Errorf("kinds = %v", domains)
	}
}

func TestListenNeedsAListedNetwork(t *testing.T) {
	if _, err := Listen(context.Background(), devices(t), nil, Options{}); err == nil {
		t.Fatal("no networks listed must refuse")
	}
	// 198.51.100.0/24 is a documentation network (TEST-NET-2), so no real machine is on it.
	_, err := Listen(context.Background(), devices(t), []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")}, Options{Wait: 10 * time.Millisecond})
	if err != ErrNoNetwork {
		t.Fatalf("want ErrNoNetwork, got %v", err)
	}
}

func TestDescribeOnlyAsksTheDevice(t *testing.T) {
	_, err := describe(context.Background(), "http://10.9.9.9:1400/x.xml", netip.MustParseAddr("192.168.1.5"))
	if err == nil || !strings.Contains(err.Error(), "points away") {
		t.Fatalf("a LOCATION on another machine must not be fetched: %v", err)
	}
}

func TestList(t *testing.T) {
	d := devices(t)
	flows := []ha.Discovered{
		{FlowID: "f1", Domain: "dlna_dmr", Name: "Living Room TV", Source: "ssdp"},
		{FlowID: "f2", Domain: "hue", Name: "Hue bridge", Source: "zeroconf"}, // not a player: left out
	}
	entries := []ha.Entry{{Domain: "cast", Title: "Google Cast"}, {Domain: "samsungtv", Title: "Bedroom TV"}}
	kind := func(domain string) catalog.DeviceIntegration {
		for _, k := range d.Integrations {
			if k.Domain == domain {
				return k
			}
		}
		t.Fatalf("no %q in catalog", domain)
		return catalog.DeviceIntegration{}
	}
	airplay := d.Integrations[len(d.Integrations)-1]
	heard := []Heard{
		{Host: "192.168.1.20", Name: "Living Room TV", Kinds: []catalog.DeviceIntegration{kind("dlna_dmr")}},
		{Host: "192.168.1.21", Name: "Kitchen speaker", Kinds: []catalog.DeviceIntegration{kind("cast")}},
		{Host: "192.168.1.22", Name: "Bedroom TV", Kinds: []catalog.DeviceIntegration{kind("samsungtv")}},
		{Host: "192.168.1.23", Name: "Den TV", Kinds: []catalog.DeviceIntegration{kind("webostv")}},
		{Host: "192.168.1.24", Name: "Patio", Kinds: []catalog.DeviceIntegration{airplay}},
	}
	got := List(d, flows, entries, heard)
	want := []struct{ name, state, found string }{
		{"Living Room TV", StateWaiting, "Home Assistant and HEMB"},
		{"Kitchen speaker", StateAdded, "HEMB"}, // Google Cast is one entry for every Cast device
		{"Bedroom TV", StateAdded, "HEMB"},
		{"Den TV", StateUnseen, "HEMB"},
		{"Patio", StateMAOnly, "HEMB"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i, w := range want {
		if got[i].Name != w.name || got[i].State != w.state || got[i].Found != w.found {
			t.Errorf("%d: got %+v, want %+v", i, got[i], w)
		}
	}
	if got[0].Host != "192.168.1.20" || got[0].FlowID != "f1" {
		t.Errorf("the HA card should pick up the address HEMB heard: %+v", got[0])
	}
	if got[3].Pairing == "" {
		t.Error("an LG TV says what to do on the TV")
	}
}

// Google Cast makes one card (named "Google Cast", as real HA 2026.11 does) that adds every Cast device at once:
// the devices HEMB heard are named on it instead of showing up as unseen.
func TestListOneCardForEveryCastDevice(t *testing.T) {
	d := devices(t)
	cast, _ := d.ByDomain("cast")
	flows := []ha.Discovered{{FlowID: "c1", Domain: "cast", Name: "Google Cast", Source: "zeroconf"}}
	heard := []Heard{
		{Host: "192.168.1.30", Name: "Kitchen speaker", Kinds: []catalog.DeviceIntegration{cast}},
		{Host: "192.168.1.31", Name: "Den TV", Kinds: []catalog.DeviceIntegration{cast}},
	}
	got := List(d, flows, nil, heard)
	if len(got) != 1 || got[0].Name != "Google Cast: Kitchen speaker, Den TV" || got[0].State != StateWaiting || got[0].FlowID != "c1" {
		t.Fatalf("got %+v", got)
	}
}
