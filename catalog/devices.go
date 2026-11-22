package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
)

// Devices says which speakers, TVs and Cast devices HEMB recognizes (devices/integrations.json) and which Home
// Assistant integration and Music Assistant player provider take each one. internal/discover matches what a
// device says about itself (its mDNS service and TXT record, its SSDP answer and UPnP description) against it.
type Devices struct {
	About        string              `json:"about,omitempty"`
	Integrations []DeviceIntegration `json:"integrations"`
}

// DeviceIntegration is one kind of device.
type DeviceIntegration struct {
	Domain string `json:"domain,omitempty"` // Home Assistant integration; empty when HA has none (plain AirPlay)
	// OneEntry: the integration makes one entry for every such device on the network (Google Cast, Sonos), so
	// once it exists, every device of that kind is in Home Assistant.
	OneEntry bool   `json:"one_entry,omitempty"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // cast, speaker, receiver, tv
	// MDNS lists service types the device announces, like "_googlecast._tcp".
	MDNS []string    `json:"mdns,omitempty"`
	SSDP []SSDPMatch `json:"ssdp,omitempty"`
	// Pairing is what the person does on the device while HA adds it (accept on the TV, read a PIN). Empty:
	// HA adds it with one confirm.
	Pairing string `json:"pairing,omitempty"`
	// MusicAssistant names the MA player provider that plays it ("Home Assistant players" plays any HA player).
	MusicAssistant string `json:"music_assistant,omitempty"`
	Note           string `json:"note,omitempty"`
}

// SSDPMatch matches an SSDP answer: ST is the search target it answered (or the device type its description
// gives); Manufacturer, when set, must equal the description's manufacturer (case ignored).
type SSDPMatch struct {
	ST           string `json:"st"`
	Manufacturer string `json:"manufacturer,omitempty"`
}

// ByDomain finds the device kind Home Assistant's integration domain stands for.
func (d Devices) ByDomain(domain string) (DeviceIntegration, bool) {
	for _, i := range d.Integrations {
		if i.Domain != "" && i.Domain == domain {
			return i, true
		}
	}
	return DeviceIntegration{}, false
}

// MDNSTypes lists every service type to ask for, once each.
func (d Devices) MDNSTypes() []string {
	var out []string
	seen := map[string]bool{}
	for _, i := range d.Integrations {
		for _, t := range i.MDNS {
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return out
}

// SSDPTargets lists every search target to send, once each.
func (d Devices) SSDPTargets() []string {
	var out []string
	seen := map[string]bool{}
	for _, i := range d.Integrations {
		for _, m := range i.SSDP {
			if !seen[m.ST] {
				seen[m.ST] = true
				out = append(out, m.ST)
			}
		}
	}
	return out
}

func loadDevices(fsys fs.FS) (Devices, error) {
	var d Devices
	b, err := fs.ReadFile(fsys, "devices/integrations.json")
	if errors.Is(err, fs.ErrNotExist) { // test catalogs leave it out
		return d, nil
	}
	if err != nil {
		return d, err
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return d, fmt.Errorf("devices/integrations.json: %w", err)
	}
	return d, nil
}

var (
	mdnsType   = regexp.MustCompile(`^_[a-z0-9_-]+\._(tcp|udp)$`)
	haDomain   = regexp.MustCompile(`^[a-z0-9_]+$`)
	deviceKind = map[string]bool{"cast": true, "speaker": true, "receiver": true, "tv": true}
)

func (cat *Catalog) validateDevices() []error {
	var errs []error
	domains := map[string]bool{}
	for _, i := range cat.Devices.Integrations {
		label := i.Domain
		if label == "" {
			label = i.Name
		}
		bad := func(f string, a ...any) {
			errs = append(errs, fmt.Errorf("devices %q: "+f, append([]any{label}, a...)...))
		}
		if i.Name == "" || !deviceKind[i.Kind] {
			bad("name and kind (cast, speaker, receiver, tv) are required")
		}
		if i.Domain != "" {
			if !haDomain.MatchString(i.Domain) {
				bad("domain must be a Home Assistant integration domain like dlna_dmr")
			}
			if domains[i.Domain] {
				bad("listed twice")
			}
			domains[i.Domain] = true
		} else if i.MusicAssistant == "" {
			bad("needs a Home Assistant domain or a Music Assistant provider")
		}
		if len(i.MDNS) == 0 && len(i.SSDP) == 0 {
			bad("needs an mdns or ssdp matcher, so the device can be asked rather than guessed")
		}
		for _, t := range i.MDNS {
			if !mdnsType.MatchString(t) {
				bad("mdns %q: write a service type like _googlecast._tcp (no .local)", t)
			}
		}
		for _, m := range i.SSDP {
			if m.ST == "" {
				bad("an ssdp matcher needs st")
			}
		}
	}
	return errs
}
