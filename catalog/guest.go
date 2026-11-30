package catalog

import (
	"fmt"
	"strings"
)

// Guest is what an app needs from the Proxmox guest it lands in (docs/proxmox.md). Most apps need nothing: they run
// in Docker inside a shared LXC container, the default. The block only says what differs.
type Guest struct {
	// Kind: lxc (the default), vm (needs a whole kernel of its own), or either.
	Kind string `json:"kind,omitempty"`
	Why  string `json:"why,omitempty"` // why it needs that, shown in the plan
	// OwnGuest: never shares a guest with other apps.
	OwnGuest bool `json:"own_guest,omitempty"`
	// Important: the home misses it at once when it stops (the MQTT broker, backups), so the planner keeps it off
	// nodes that stop on every power cut or that the person marked for testing.
	Important bool `json:"important,omitempty"`
	// Devices it may want passed through from the node: usb (a Zigbee or Z-Wave stick), gpu.
	Devices []string `json:"devices,omitempty"`
}

// GuestKinds are the values of guest.kind.
var GuestKinds = []string{"lxc", "vm", "either"}

// GuestDevices are the values of guest.devices.
var GuestDevices = []string{"usb", "gpu"}

// GuestKind is the kind with the default filled in.
func (g *Guest) GuestKind() string {
	if g == nil || g.Kind == "" {
		return "lxc"
	}
	return g.Kind
}

func validateGuest(c Component) []error {
	g := c.Guest
	if g == nil {
		return nil
	}
	var errs []error
	bad := func(format string, a ...any) {
		errs = append(errs, fmt.Errorf("%s: guest: %s", c.ID, fmt.Sprintf(format, a...)))
	}
	if g.Kind != "" && !contains(GuestKinds, g.Kind) {
		bad("kind must be one of %s, not %q", strings.Join(GuestKinds, ", "), g.Kind)
	}
	if g.Kind == "vm" && g.Why == "" {
		bad("kind vm needs why: the plan tells the person why this app can't share an LXC container")
	}
	for _, d := range g.Devices {
		if !contains(GuestDevices, d) {
			bad("devices: %q is not one of %s", d, strings.Join(GuestDevices, ", "))
		}
	}
	return errs
}
