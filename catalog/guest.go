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
	// VMImage: the app also comes as a whole system of its own on a ready-made disk (Home Assistant OS). It is used
	// when its guest is a VM; HEMB makes the VM from it and connects to it, and installs nothing inside.
	VMImage *VMImage `json:"vm_image,omitempty"`
}

// VMImage is a ready-made disk its makers publish with their releases on GitHub, packed in an .ova.
type VMImage struct {
	Name     string `json:"name"`     // Home Assistant OS
	Platform string `json:"platform"` // the machine's platform in hemb.json: haos
	Releases string `json:"releases"` // GitHub's API address of the latest release (version, files, their SHA-256)
	Asset    string `json:"asset"`    // the .ova in the release: haos_ova-{version}.ova
	Disk     string `json:"disk"`     // the disk inside the .ova: home-assistant.vmdk
	DiskGB   int    `json:"disk_gb"`  // the size of that disk: the VM's can be bigger, not smaller
	RAMMB    int    `json:"ram_mb"`   // the least its makers ask for
	Cores    int    `json:"cores"`
	X86V2    bool   `json:"x86_v2,omitempty"` // it doesn't start on an older processor (or VM CPU type)
	Port     int    `json:"port"`             // where its web page answers
	Why      string `json:"why"`              // what it gives over the container, shown in the plan
	Next     string `json:"next"`             // what the person does once it runs; {url} is its web page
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
	if v := g.VMImage; v != nil {
		if g.Kind != "vm" && g.Kind != "either" {
			bad("vm_image needs kind vm or either")
		}
		if !strings.HasPrefix(v.Releases, "https://api.github.com/repos/") || !strings.Contains(v.Asset, "{version}") || !strings.HasSuffix(v.Asset, ".ova") {
			bad("vm_image: releases is a GitHub API address, and asset an .ova with {version} in its name")
		}
		if v.Name == "" || v.Platform == "" || v.Disk == "" || v.Why == "" || v.Next == "" || v.DiskGB <= 0 || v.RAMMB <= 0 || v.Cores <= 0 || v.Port <= 0 {
			bad("vm_image needs name, platform, disk, disk_gb, ram_mb, cores, port, why and next")
		}
	}
	for _, d := range g.Devices {
		if !contains(GuestDevices, d) {
			bad("devices: %q is not one of %s", d, strings.Join(GuestDevices, ", "))
		}
	}
	return errs
}
