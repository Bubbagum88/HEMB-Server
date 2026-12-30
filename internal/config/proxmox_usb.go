package config

import (
	"regexp"
	"strings"
)

// ProxmoxUSB is a USB stick on a node (a Zigbee or Z-Wave radio) for one guest on that node (docs/proxmox.md,
// "USB sticks").
type ProxmoxUSB struct {
	Node  string `json:"node"`
	Guest string `json:"guest"`
	ID    string `json:"id"` // vendor and product: 10c4:ea60
	Name  string `json:"name,omitempty"`
	// Path is its serial port by its lasting name, /dev/serial/by-id/...: how a container gets it.
	Path string `json:"path,omitempty"`
	// Port is where it is plugged in (1-1.2), kept only when the node has another stick with the same ID.
	Port string `json:"port,omitempty"`
	// Remove: take it out of the guest again; HEMB drops the entry once that is done.
	Remove bool `json:"remove,omitempty"`
}

// Same: the same stick in the same guest.
func (u ProxmoxUSB) Same(v ProxmoxUSB) bool {
	return u.Node == v.Node && u.Guest == v.Guest && u.ID == v.ID && u.Path == v.Path && u.Port == v.Port
}

// Mapping is the name Proxmox knows the stick by, for a VM.
func (u ProxmoxUSB) Mapping() string {
	id := "hemb-" + strings.ReplaceAll(u.ID, ":", "-")
	if u.Port != "" {
		id += "-" + strings.ReplaceAll(u.Port, ".", "-")
	}
	return id
}

var (
	usbID   = regexp.MustCompile(`^[0-9a-f]{4}:[0-9a-f]{4}$`)
	usbPort = regexp.MustCompile(`^\d+-\d+(\.\d+)*$`)
	usbPath = regexp.MustCompile(`^/dev/serial/by-id/[A-Za-z0-9][A-Za-z0-9_.+-]{0,200}$`)
)

func (p *Proxmox) validateUSB() []string {
	if p == nil {
		return nil
	}
	var errs []string
	taken := map[string]string{}
	for _, u := range p.USB {
		bad := func(f string) { errs = append(errs, "proxmox usb "+u.Name+" ("+u.ID+"): "+f) }
		switch {
		case u.Node == "" || u.Guest == "":
			bad("node and guest are needed")
		case !usbID.MatchString(u.ID):
			bad("id is like 10c4:ea60")
		case u.Port != "" && !usbPort.MatchString(u.Port):
			bad("port is like 1-1.2")
		case u.Path != "" && !usbPath.MatchString(u.Path):
			bad("path is a serial port under /dev/serial/by-id")
		}
		if u.Remove {
			continue
		}
		key := u.Node + " " + u.ID + " " + u.Port + " " + u.Path
		if g, ok := taken[key]; ok {
			bad("it can be in one guest only, not in " + g + " and " + u.Guest)
		}
		taken[key] = u.Guest
	}
	return errs
}

// SetUSB is the sticks as the person wants them now. One that was handed out before and isn't among them is kept,
// marked, until HEMB has taken it out of its guest.
func (p *Proxmox) SetUSB(want, had []ProxmoxUSB) {
	p.USB = nil
	for _, u := range had {
		stays := false
		for _, w := range want {
			stays = stays || !w.Remove && w.Same(u)
		}
		if !stays {
			u.Remove = true
			p.USB = append(p.USB, u)
		}
	}
	for _, w := range want {
		if !w.Remove {
			p.USB = append(p.USB, w)
		}
	}
}
