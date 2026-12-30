package discover

import (
	"strings"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/ha"
)

// Where a device stands with Home Assistant.
const (
	StateWaiting = "waiting"         // HA found it and its card waits for Configure: HEMB can finish it
	StateAdded   = "added"           // HA already has it as a player
	StateUnseen  = "unseen"          // it answered HEMB, but HA hasn't found it (another network, or HA not on the host network)
	StateMAOnly  = "music-assistant" // HA has no integration for it; Music Assistant plays it directly
)

// Device is one row of the Devices list.
type Device struct {
	Name           string `json:"name"`
	Host           string `json:"host,omitempty"`
	Model          string `json:"model,omitempty"`
	Kind           string `json:"kind"`             // cast, speaker, receiver, tv
	Domain         string `json:"domain,omitempty"` // Home Assistant integration
	Integration    string `json:"integration"`      // its name, like "Google Cast"
	State          string `json:"state"`
	FlowID         string `json:"flow_id,omitempty"` // HA's card, when State is waiting
	Pairing        string `json:"pairing,omitempty"` // what the person does on the device while it's added
	MusicAssistant string `json:"music_assistant,omitempty"`
	AddsAll        bool   `json:"adds_all,omitempty"` // its card adds every device of this kind at once (Google Cast, Sonos)
	Found          string `json:"found"`              // who found it: "Home Assistant", "HEMB" or both
}

// List puts Home Assistant's discovered cards, its existing entries and what HEMB heard into one list of players.
// HA's cards for other kinds of device (a Hue bridge, a printer) are left out: this list is for players.
func List(d catalog.Devices, flows []ha.Discovered, entries []ha.Entry, heard []Heard) []Device {
	var out []Device
	hasEntry := map[string][]string{} // domain -> entry titles
	for _, e := range entries {
		hasEntry[e.Domain] = append(hasEntry[e.Domain], strings.ToLower(e.Title))
	}
	for _, f := range flows {
		k, ok := d.ByDomain(f.Domain)
		if !ok {
			continue
		}
		name := f.Name
		if name == "" {
			name = k.Name
		}
		out = append(out, Device{
			Name: name, Kind: k.Kind, Domain: k.Domain, Integration: k.Name, State: StateWaiting,
			FlowID: f.FlowID, AddsAll: k.OneEntry, Pairing: k.Pairing, MusicAssistant: k.MusicAssistant, Found: "Home Assistant",
		})
	}
	for _, h := range heard {
		for _, k := range h.Kinds {
			i := findCard(out, k, h.Name)
			if i < 0 && h.UPnPName != "" && len(k.SSDP) > 0 {
				i = findCard(out, k, h.UPnPName)
			}
			if i >= 0 && k.OneEntry {
				// One card adds every device of this kind (Google Cast, Sonos): it names them all.
				d := &out[i]
				if d.Found == "Home Assistant" {
					d.Name, d.Host, d.Model, d.Found = k.Name+": "+h.Name, h.Host, h.Model, "Home Assistant and HEMB"
				} else {
					d.Name, d.Host, d.Model = d.Name+", "+h.Name, "", ""
				}
				continue
			} else if i >= 0 {
				out[i].Host, out[i].Model, out[i].Found = h.Host, h.Model, "Home Assistant and HEMB"
				continue
			}
			name := h.Name
			if h.UPnPName != "" && len(k.SSDP) > 0 && len(k.MDNS) == 0 {
				name = h.UPnPName // a kind found only by SSDP goes by its UPnP name
			}
			dev := Device{
				Name: name, Host: h.Host, Model: h.Model, Kind: k.Kind, Domain: k.Domain, Integration: k.Name,
				Pairing: k.Pairing, MusicAssistant: k.MusicAssistant, Found: "HEMB",
			}
			switch {
			case k.Domain == "":
				dev.State = StateMAOnly
			case inHA(k, hasEntry[k.Domain], name):
				dev.State = StateAdded
			default:
				dev.State = StateUnseen
			}
			out = append(out, dev)
		}
	}
	return out
}

// findCard finds HA's card for the same device: same integration and the same name (HA's card names the device
// the way the device names itself), the integration's one card when it adds every such device at once, or the
// only card of that integration when the device gave no name.
func findCard(list []Device, k catalog.DeviceIntegration, name string) int {
	only, count := -1, 0
	for i, d := range list {
		if d.State != StateWaiting || d.Domain != k.Domain || k.Domain == "" {
			continue
		}
		if k.OneEntry || strings.EqualFold(d.Name, name) {
			return i
		}
		only, count = i, count+1
	}
	if count == 1 && name == "" {
		return only
	}
	return -1
}

func inHA(k catalog.DeviceIntegration, titles []string, name string) bool {
	if k.OneEntry {
		return len(titles) > 0
	}
	for _, t := range titles {
		if t == strings.ToLower(name) {
			return true
		}
	}
	return false
}
