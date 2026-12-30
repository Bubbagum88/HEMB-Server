package proxmox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

// USB sticks for guests (docs/proxmox.md, "USB sticks"). A VM gets one through a Proxmox resource mapping, which
// HEMB's token may make. A container gets the stick's serial port, which only root may pass in: HEMB's agent on the
// node does it. The app in the container is then given the port through its usb_stick and usb_path options.

// The options of an app that can use a stick (catalog/components/*/component.json).
const (
	usbOption     = "usb_stick"
	usbPathOption = "usb_path"
)

// TakesUSB: the app can be given a stick.
func TakesUSB(c catalog.Component) bool {
	n := 0
	for _, o := range c.Options {
		if o.Name == usbOption || o.Name == usbPathOption {
			n++
		}
	}
	return n == 2
}

// USB hands the sticks to their guests, and takes out the ones marked for that. It checks first, so running it
// again changes only what differs. cfg changes (the app's options, entries that are done); the caller saves it.
func (mk Maker) USB(ctx context.Context, cfg *config.Config, cat *catalog.Catalog) (manual []string, err error) {
	if cfg.Proxmox == nil || len(cfg.Proxmox.USB) == 0 {
		return nil, nil
	}
	f, err := Read(ctx, mk.Client)
	if err != nil {
		return nil, err
	}
	// taking out comes first: a stick may be moving to another guest
	list := append([]config.ProxmoxUSB(nil), cfg.Proxmox.USB...)
	sort.SliceStable(list, func(i, j int) bool { return list[i].Remove && !list[j].Remove })
	var keep []config.ProxmoxUSB
	inside := map[string]string{} // container -> the stick it has: its app takes one
	defer func() {
		if err == nil {
			cfg.Proxmox.USB = keep
		}
	}()
	for _, u := range list {
		var g *Guest
		for i := range f.Guests {
			if f.Guests[i].Name == u.Guest && hasTag(f.Guests[i], "hemb") {
				g = &f.Guests[i]
			}
		}
		if g == nil { // not made yet, or gone
			if !u.Remove {
				keep = append(keep, u)
			}
			continue
		}
		var step string
		var changed bool
		inApp := true
		if g.Node != u.Node && !u.Remove {
			step = fmt.Sprintf("%s: it is on %s and the stick %s is plugged into %s; move the stick to %s, or the guest to %s", u.Guest, g.Node, u.Name, u.Node, g.Node, u.Node)
		} else if first := inside[u.Guest]; g.Kind != "qemu" && !u.Remove && first != "" {
			step = fmt.Sprintf("%s: a container's app takes one stick, and it has %s; take one of them out (hemb proxmox usb take)", u.Guest, first)
		} else if g.Kind == "qemu" {
			step, changed, err = mk.vmStick(ctx, *g, u)
		} else {
			step, changed, err = mk.lxcStick(ctx, *cfg, *g, u)
		}
		if err != nil {
			return manual, fmt.Errorf("%s: %w", u.Guest, err)
		}
		if step != "" {
			manual, keep = append(manual, step), append(keep, u)
			continue
		}
		if g.Kind != "qemu" {
			inApp = appStick(cfg, cat, u)
		}
		if u.Remove {
			continue
		}
		keep = append(keep, u)
		inside[u.Guest] = u.Name
		if changed {
			mk.log(u.Guest, "has the stick "+u.Name)
			if !inApp { // the person's own program in there uses it
				continue
			}
			mk.needsYou(u.Guest, "Set the stick "+u.Name+" up in Home Assistant: Settings > Devices & services. It shows under Discovered; if it doesn't, add Zigbee Home Automation (or Z-Wave) and pick its serial port"+portText(u))
		}
	}
	return manual, nil
}

func portText(u config.ProxmoxUSB) string {
	if u.Path == "" {
		return ""
	}
	return ", " + u.Path
}

// appStick tells the guest's app that can use a stick which port it has, or that it has none any more. It says
// whether there is such an app.
func appStick(cfg *config.Config, cat *catalog.Catalog, u config.ProxmoxUSB) (found bool) {
	for i, in := range cfg.Components {
		c, ok := cat.Get(in.ID)
		if !ok || !in.Install || cfg.Machines[in.Host].ProxmoxGuest != u.Guest || !TakesUSB(c) || u.Remove && in.Vars[usbPathOption] != u.Path {
			continue
		}
		found = true
		vars := map[string]string{}
		for k, v := range in.Vars {
			vars[k] = v
		}
		if u.Remove {
			delete(vars, usbOption)
			delete(vars, usbPathOption)
		} else {
			vars[usbOption], vars[usbPathOption] = "yes", u.Path
		}
		cfg.Components[i].Vars = vars
	}
	return found
}

func (mk Maker) lxcStick(ctx context.Context, cfg config.Config, g Guest, u config.ProxmoxUSB) (step string, changed bool, err error) {
	if u.Path == "" {
		return fmt.Sprintf("%s: the stick %s has no serial port, so HEMB can't pass it into a container; a virtual machine can have it", u.Guest, u.Name), false, nil
	}
	var conf map[string]any
	if err := mk.Client.Get(ctx, guestPath(g.Kind, g.Node, g.ID)+"/config", &conf); err != nil {
		return "", false, err
	}
	slot, free := "", 0
	for k, v := range conf {
		s, _ := v.(string)
		p, _, _ := strings.Cut(strings.TrimPrefix(s, "path="), ",")
		if devKey.MatchString(k) && p == u.Path {
			slot = k
		}
	}
	for conf[fmt.Sprintf("dev%d", free)] != nil {
		free++
	}
	if (slot != "") != u.Remove {
		return "", false, nil // as it should be
	}
	cmd := fmt.Sprintf("pct set %d -dev%d %s,mode=0660 && pct reboot %d", g.ID, free, u.Path, g.ID)
	if u.Remove {
		cmd = fmt.Sprintf("pct set %d --delete %s && pct reboot %d", g.ID, slot, g.ID)
	}
	ag, err := mk.nodeAgent(cfg, g.Node)
	if err != nil {
		return fmt.Sprintf("%s: %v. Or run this in the Shell of %s: %s", u.Guest, err, g.Node, cmd), false, nil
	}
	msg, err := ag.LXCDevice(ctx, agent.LXCDeviceRequest{ID: g.ID, Path: u.Path, Remove: u.Remove})
	if err != nil {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		return fmt.Sprintf("%s: HEMB's agent on %s couldn't change the stick %s (%v). Plug it in and run HEMB again, or run this in the Shell of %s: %s", u.Guest, g.Node, u.Name, err, g.Node, cmd), false, nil
	}
	mk.log(u.Guest, msg)
	return "", true, nil
}

var (
	devKey = regexp.MustCompile(`^dev\d+$`)
	usbKey = regexp.MustCompile(`^usb\d+$`)
)

// maxVMUSB is how many USB devices every supported VM may have (newer machine types take more).
const maxVMUSB = 5

func (mk Maker) vmStick(ctx context.Context, g Guest, u config.ProxmoxUSB) (step string, changed bool, err error) {
	c, path, id := mk.Client, guestPath(g.Kind, g.Node, g.ID)+"/config", u.Mapping()
	var conf map[string]any
	if err := c.Get(ctx, path, &conf); err != nil {
		return "", false, err
	}
	slot, free, own := "", "", false
	for k, v := range conf {
		s, _ := v.(string)
		for _, o := range strings.Split(s, ",") {
			// host=: passed in by hand, with the command below
			if usbKey.MatchString(k) && (o == "mapping="+id || strings.EqualFold(strings.TrimPrefix(o, "host="), u.ID)) {
				slot, own = k, o == "mapping="+id
			}
		}
	}
	for i := maxVMUSB - 1; i >= 0; i-- {
		if k := fmt.Sprintf("usb%d", i); conf[k] == nil {
			free = k
		}
	}
	if u.Remove {
		if slot != "" {
			if err := c.do(ctx, http.MethodPut, path, url.Values{"delete": {slot}}, nil); forbidden(err) {
				return fmt.Sprintf("%s: only Proxmox's administrator can take the stick %s out. Run this in the Shell of %s: qm set %d --delete %s", u.Guest, u.Name, g.Node, g.ID, slot), false, nil
			} else if err != nil {
				return "", false, err
			}
			mk.log(u.Guest, "took the stick "+u.Name+" out")
		}
		if have, err := c.usbMapping(ctx, id); have == nil {
			if forbidden(err) {
				err = nil // it was passed in by hand
			}
			return "", true, err
		}
		return "", true, c.do(ctx, http.MethodDelete, "/cluster/mapping/usb/"+id, nil, nil)
	}
	if slot != "" && !own {
		return "", false, nil
	}
	if slot == "" && free == "" {
		return fmt.Sprintf("%s: it has %d USB devices already; take one out in Proxmox (its Hardware page)", u.Guest, maxVMUSB), false, nil
	}
	byHand := func(err error) (string, bool, error) {
		if forbidden(err) && slot == "" {
			return fmt.Sprintf("%s: HEMB's token may not hand out USB devices here (%v). Run this in the Shell of %s: qm set %d -%s host=%s", u.Guest, err, g.Node, g.ID, free, u.ID), false, nil
		}
		return "", false, err
	}
	want := "node=" + u.Node + ",id=" + u.ID
	if u.Port != "" {
		want += ",path=" + u.Port
	}
	have, err := c.usbMapping(ctx, id)
	if err != nil {
		return byHand(err)
	}
	switch {
	case have == nil:
		err = c.Post(ctx, "/cluster/mapping/usb", url.Values{"id": {id}, "description": {"Made by HEMB: " + u.Name}, "map": {want}}, nil)
	case len(have) != 1 || !sameMap(have[0], want):
		err = c.do(ctx, http.MethodPut, "/cluster/mapping/usb/"+id, url.Values{"map": {want}}, nil)
	}
	if err != nil {
		return byHand(err)
	}
	if slot != "" {
		return "", false, nil
	}
	if err := c.do(ctx, http.MethodPut, path, url.Values{free: {"mapping=" + id}}, nil); err != nil {
		return byHand(err)
	}
	return "", true, nil
}

// forbidden: the token has no right to it, or Proxmox VE is too old to know it (mappings came with 8.0).
func forbidden(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && (ae.Status == http.StatusForbidden || ae.Status == http.StatusNotImplemented)
}

// sameMap compares node=pve1,id=10c4:ea60 written in any order.
func sameMap(a, b string) bool {
	x, y := strings.Split(strings.ToLower(a), ","), strings.Split(strings.ToLower(b), ",")
	sort.Strings(x)
	sort.Strings(y)
	return strings.Join(x, ",") == strings.Join(y, ",")
}

// usbMapping is where a mapping points, or nil when there is none by that name.
func (c *Client) usbMapping(ctx context.Context, id string) ([]string, error) {
	var all []struct {
		ID  string   `json:"id"`
		Map []string `json:"map"`
	}
	if err := c.Get(ctx, "/cluster/mapping/usb", &all); err != nil {
		return nil, err
	}
	for _, m := range all {
		if m.ID == id {
			return append([]string{}, m.Map...), nil
		}
	}
	return nil, nil
}

// StickFor is a found device as the config keeps it, for one guest. Its port is kept only when another device on
// the node has the same ID; otherwise it may be plugged in anywhere on the node.
func StickFor(node, guest string, d agent.USBDevice, all []agent.USBDevice) config.ProxmoxUSB {
	u := config.ProxmoxUSB{Node: node, Guest: guest, ID: d.ID, Name: d.Name, Path: d.Path}
	for _, o := range all {
		if o.ID == d.ID && o.Port != d.Port {
			u.Port = d.Port
		}
	}
	return u
}

// Sticks lists the USB devices on a node an app could use, through HEMB's agent there.
func (mk Maker) Sticks(ctx context.Context, cfg config.Config, node string) ([]agent.USBDevice, error) {
	ag, err := mk.nodeAgent(cfg, node)
	if err != nil {
		return nil, err
	}
	return ag.USB(ctx)
}
