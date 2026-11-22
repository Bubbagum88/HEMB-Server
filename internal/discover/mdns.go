package discover

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"strings"
)

// The mDNS side: one PTR question per service type, sent from an ordinary port to 224.0.0.251:5353. A query
// from a port other than 5353 is a "legacy unicast" query (RFC 6762 section 6.7): every responder answers it
// straight back to the asker, so HEMB needn't join the multicast group or share port 5353 with avahi or HA.

const (
	typeA   = 1
	typePTR = 12
	typeTXT = 16
	typeSRV = 33
)

// mdnsQuery builds a DNS query for service (like "_googlecast._tcp"), asking for its PTR records.
func mdnsQuery(id uint16, service string) []byte {
	b := make([]byte, 12, 64)
	binary.BigEndian.PutUint16(b[0:], id)
	binary.BigEndian.PutUint16(b[4:], 1) // one question
	for _, label := range strings.Split(service+".local", ".") {
		b = append(b, byte(len(label)))
		b = append(b, label...)
	}
	b = append(b, 0)
	b = binary.BigEndian.AppendUint16(b, typePTR)
	b = binary.BigEndian.AppendUint16(b, 1) // class IN
	return b
}

// record is one answer, additional or authority record, with the parts HEMB reads.
type record struct {
	Name   string
	Type   uint16
	Target string            // PTR: the instance; SRV: the host name
	Port   int               // SRV
	TXT    map[string]string // TXT, keys lowercased
	Addr   netip.Addr        // A
}

var errShort = errors.New("short DNS message")

// parseDNS reads every resource record in a DNS message.
func parseDNS(b []byte) ([]record, error) {
	if len(b) < 12 {
		return nil, errShort
	}
	if b[2]&0x80 == 0 {
		return nil, errors.New("not a response")
	}
	qd := int(binary.BigEndian.Uint16(b[4:]))
	rrs := int(binary.BigEndian.Uint16(b[6:])) + int(binary.BigEndian.Uint16(b[8:])) + int(binary.BigEndian.Uint16(b[10:]))
	off := 12
	for i := 0; i < qd; i++ {
		_, n, err := readName(b, off)
		if err != nil {
			return nil, err
		}
		off = n + 4
	}
	var out []record
	for i := 0; i < rrs; i++ {
		name, n, err := readName(b, off)
		if err != nil {
			return out, err
		}
		if n+10 > len(b) {
			return out, errShort
		}
		typ := binary.BigEndian.Uint16(b[n:])
		size := int(binary.BigEndian.Uint16(b[n+8:]))
		data := n + 10
		if data+size > len(b) {
			return out, errShort
		}
		r := record{Name: name, Type: typ}
		switch typ {
		case typePTR:
			r.Target, _, err = readName(b, data)
		case typeSRV:
			if size >= 7 {
				r.Port = int(binary.BigEndian.Uint16(b[data+4:]))
				r.Target, _, err = readName(b, data+6)
			}
		case typeTXT:
			r.TXT = parseTXT(b[data : data+size])
		case typeA:
			if size == 4 {
				r.Addr = netip.AddrFrom4([4]byte(b[data : data+4]))
			}
		}
		if err != nil {
			return out, err
		}
		out = append(out, r)
		off = data + size
	}
	return out, nil
}

// readName reads a (possibly compressed) domain name at off; it returns the name and the offset after it.
func readName(b []byte, off int) (string, int, error) {
	var labels []string
	end := -1
	for jumps := 0; ; {
		if off >= len(b) {
			return "", 0, errShort
		}
		l := int(b[off])
		switch {
		case l == 0:
			if end < 0 {
				end = off + 1
			}
			return strings.Join(labels, "."), end, nil
		case l&0xC0 == 0xC0:
			if off+1 >= len(b) {
				return "", 0, errShort
			}
			if end < 0 {
				end = off + 2
			}
			if jumps++; jumps > 16 {
				return "", 0, errors.New("DNS name loops")
			}
			off = int(binary.BigEndian.Uint16(b[off:]) & 0x3FFF)
		default:
			if off+1+l > len(b) {
				return "", 0, errShort
			}
			labels = append(labels, string(b[off+1:off+1+l]))
			off += 1 + l
		}
	}
}

func parseTXT(b []byte) map[string]string {
	m := map[string]string{}
	for len(b) > 0 {
		l := int(b[0])
		if 1+l > len(b) {
			break
		}
		k, v, _ := strings.Cut(string(b[1:1+l]), "=")
		if k != "" {
			m[strings.ToLower(k)] = v
		}
		b = b[1+l:]
	}
	return m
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
		if r.Type != typePTR || !ok || seen[strings.ToLower(r.Target)] {
			continue
		}
		seen[strings.ToLower(r.Target)] = true
		a := mdnsAnswer{Service: svc, Instance: strings.TrimSuffix(r.Target, "."+r.Name)}
		for _, x := range byName[strings.ToLower(r.Target)] {
			switch x.Type {
			case typeSRV:
				a.Port = x.Port
			case typeTXT:
				a.TXT = x.TXT
			}
		}
		out = append(out, a)
	}
	return out
}
