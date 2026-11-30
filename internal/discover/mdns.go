package discover

import (
	"errors"
	"net/netip"
	"strconv"
	"strings"

	"github.com/miekg/dns"
)

// The mDNS side: one PTR question per service type, sent from an ordinary port to 224.0.0.251:5353. A query
// from a port other than 5353 is a "legacy unicast" query (RFC 6762 section 6.7): every responder answers it
// straight back to the asker, so HEMB needn't join the multicast group or share port 5353 with avahi or HA.
// The DNS messages themselves are packed and read by github.com/miekg/dns.

// mdnsQuery builds a DNS query for service (like "_googlecast._tcp"), asking for its PTR records.
func mdnsQuery(id uint16, service string) []byte {
	m := dns.Msg{MsgHdr: dns.MsgHdr{Id: id}}
	m.Question = []dns.Question{{Name: dns.Fqdn(service + ".local"), Qtype: dns.TypePTR, Qclass: dns.ClassINET}}
	b, err := m.Pack()
	if err != nil { // only a service name too long for DNS; the catalog's are short
		return nil
	}
	return b
}

// record is one answer, additional or authority record, with the parts HEMB reads. Names are plain text,
// without the trailing dot and without the library's escapes ("Living Room", not "Living\ Room").
type record struct {
	Name   string
	Type   uint16
	Target string            // PTR: the instance; SRV: the host name
	Port   int               // SRV
	TXT    map[string]string // TXT, keys lowercased
	Addr   netip.Addr        // A
}

// parseDNS reads every resource record in a DNS response.
func parseDNS(b []byte) ([]record, error) {
	var m dns.Msg
	if err := m.Unpack(b); err != nil {
		return nil, err
	}
	if !m.Response {
		return nil, errors.New("not a response")
	}
	var out []record
	for _, sec := range [][]dns.RR{m.Answer, m.Ns, m.Extra} {
		for _, rr := range sec {
			h := rr.Header()
			r := record{Name: plain(h.Name), Type: h.Rrtype}
			switch x := rr.(type) {
			case *dns.PTR:
				r.Target = plain(x.Ptr)
			case *dns.SRV:
				r.Port, r.Target = int(x.Port), plain(x.Target)
			case *dns.TXT:
				r.TXT = map[string]string{}
				for _, kv := range x.Txt {
					k, v, _ := strings.Cut(unescape(kv), "=")
					if k != "" {
						r.TXT[strings.ToLower(k)] = v
					}
				}
			case *dns.A:
				if a, ok := netip.AddrFromSlice(x.A.To4()); ok {
					r.Addr = a
				}
			}
			out = append(out, r)
		}
	}
	return out, nil
}

// plain turns a name as the library writes it ("Living\ Room._googlecast._tcp.local.") into plain text.
func plain(name string) string {
	return unescape(strings.TrimSuffix(name, "."))
}

// unescape undoes the library's presentation escapes: \X for a special character, \DDD for any other byte
// (non-ASCII names, like "Küche", arrive as \DDD sequences of their UTF-8 bytes).
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 >= len(s) {
			b.WriteByte(c)
			continue
		}
		if i+3 < len(s) && isDigits(s[i+1:i+4]) {
			if n, _ := strconv.Atoi(s[i+1 : i+4]); n < 256 {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i+1])
		i++
	}
	return b.String()
}

// mdnsAnswer is what one responder said about one service instance.
type mdnsAnswer struct {
	Service  string // _googlecast._tcp
	Instance string // the instance label, often the device's name
	Port     int
	TXT      map[string]string
}

// readAnswers turns one response's records into the service instances it describes.
func readAnswers(recs []record, services []string) []mdnsAnswer {
	want := map[string]string{} // "_googlecast._tcp.local" -> "_googlecast._tcp"
	for _, s := range services {
		want[strings.ToLower(s+".local")] = s
	}
	byName := map[string][]record{}
	for _, r := range recs {
		k := strings.ToLower(r.Name)
		byName[k] = append(byName[k], r)
	}
	var out []mdnsAnswer
	seen := map[string]bool{}
	for _, r := range recs {
		svc, ok := want[strings.ToLower(r.Name)]
		if r.Type != dns.TypePTR || !ok || seen[strings.ToLower(r.Target)] {
			continue
		}
		seen[strings.ToLower(r.Target)] = true
		a := mdnsAnswer{Service: svc, Instance: strings.TrimSuffix(r.Target, "."+r.Name)}
		for _, x := range byName[strings.ToLower(r.Target)] {
			switch x.Type {
			case dns.TypeSRV:
				a.Port = x.Port
			case dns.TypeTXT:
				a.TXT = x.TXT
			}
		}
		out = append(out, a)
	}
	return out
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
