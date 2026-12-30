package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// USB sticks on the agent's machine (docs/proxmox.md, "USB sticks"): Zigbee and Z-Wave radios, and other things an
// app can use. Proxmox lets only its administrator list a node's USB devices or pass one into a container.

// USBDevice is one USB device an app may want.
type USBDevice struct {
	ID     string `json:"id"` // vendor and product: 10c4:ea60
	Name   string `json:"name"`
	Serial string `json:"serial,omitempty"`
	Port   string `json:"port"` // where it is plugged in: 1-1.2
	// Path is its serial port, by a name that stays the same wherever it is plugged in; empty: it has none.
	Path string `json:"path,omitempty"`
}

// DevicePath is a serial port by its lasting name. The names come from the devices themselves, so only plain ones
// are taken: a path goes into Proxmox's and Docker's settings, where , and : mean something.
var DevicePath = regexp.MustCompile(`^/dev/serial/by-id/[A-Za-z0-9][A-Za-z0-9_.+-]{0,200}$`)

var (
	usbPort  = regexp.MustCompile(`^\d+-\d+(\.\d+)*$`)
	usbHexID = regexp.MustCompile(`^[0-9a-f]{4}$`)
)

// not for apps: hubs, keyboards and mice, printers, drives (those are the Storage step's), card readers for sign-in.
var usbSkip = []string{"03", "07", "08", "09", "0b"}

// ListUSB reads the machine's USB devices from the kernel's list, leaving out hubs, drives, keyboards, mice and
// network adapters.
func (y System) ListUSB() ([]USBDevice, error) {
	root, serial := y.USBDir, y.SerialDir
	if root == "" {
		root, serial = "/sys/bus/usb/devices", "/dev/serial/by-id"
	}
	es, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return []USBDevice{}, nil // no USB at all
	} else if err != nil {
		return nil, err
	}
	ports := map[string]string{} // ttyUSB0 -> its lasting name
	if links, err := os.ReadDir(serial); err == nil {
		for _, l := range links {
			if to, err := os.Readlink(filepath.Join(serial, l.Name())); err == nil && DevicePath.MatchString("/dev/serial/by-id/"+l.Name()) {
				ports[filepath.Base(to)] = "/dev/serial/by-id/" + l.Name()
			}
		}
	}
	out := []USBDevice{}
	for _, e := range es {
		if !usbPort.MatchString(e.Name()) {
			continue
		}
		read := func(f ...string) string {
			b, _ := os.ReadFile(filepath.Join(append([]string{root, e.Name()}, f...)...))
			return strings.TrimSpace(string(b))
		}
		d := USBDevice{ID: read("idVendor") + ":" + read("idProduct"), Serial: read("serial"), Port: e.Name(),
			Name: strings.TrimSpace(read("manufacturer") + " " + read("product"))}
		v, p, _ := strings.Cut(d.ID, ":")
		if !usbHexID.MatchString(v) || !usbHexID.MatchString(p) || slices.Contains(usbSkip, read("bDeviceClass")) {
			continue
		}
		// what it does is said by its interfaces: 1-1.2:1.0, 1-1.2:1.1 ...
		usable, network := false, false
		parts, _ := filepath.Glob(filepath.Join(root, e.Name()+":*"))
		for _, i := range parts {
			c, _ := os.ReadFile(filepath.Join(i, "bInterfaceClass"))
			usable = usable || !slices.Contains(usbSkip, strings.TrimSpace(string(c)))
			if _, err := os.Stat(filepath.Join(i, "net")); err == nil {
				network = true
			}
			ttys, _ := filepath.Glob(filepath.Join(i, "tty*")) // ttyUSB0, or tty/ttyACM0
			more, _ := filepath.Glob(filepath.Join(i, "tty", "tty*"))
			for _, t := range append(ttys, more...) {
				if d.Path == "" {
					d.Path = ports[filepath.Base(t)]
				}
			}
		}
		if network || len(parts) > 0 && !usable { // a network adapter may be the machine's only way onto the network
			continue
		}
		if d.Name == "" {
			d.Name = "USB device " + d.ID
		}
		out = append(out, d)
	}
	return out, nil
}

// LXCDeviceRequest asks the agent (on a Proxmox node) to pass a serial port or a render node into a container, or take
// it out.
type LXCDeviceRequest struct {
	ID     int    `json:"id"`
	Path   string `json:"path"`
	Remove bool   `json:"remove,omitempty"`
}

// VideoGID owns a render node inside a container: the video group, which has this number on every Debian.
const VideoGID = 44

var pctDev = regexp.MustCompile(`(?m)^dev(\d+): (?:path=)?([^,\s]+)`)

// LXCDevice passes a device into a container with pct, or takes it out, and restarts the container if it runs.
func (y System) LXCDevice(ctx context.Context, req LXCDeviceRequest) (string, error) {
	if req.ID < 100 || !DevicePath.MatchString(req.Path) && !RenderPath.MatchString(req.Path) {
		return "", errors.New("bad request: a container ID and a serial port under /dev/serial/by-id, or a render node in /dev/dri")
	}
	opts := ",mode=0660"
	if RenderPath.MatchString(req.Path) {
		opts = ",gid=" + strconv.Itoa(VideoGID) + opts
	}
	id := strconv.Itoa(req.ID)
	run := func(args ...string) (string, error) {
		out, err := y.Exec(ctx, "pct", args...)
		if err != nil {
			err = fmt.Errorf("pct %s: %v: %s", args[0], err, strings.TrimSpace(string(out)))
		}
		return string(out), err
	}
	conf, err := run("config", id)
	if err != nil {
		return "", err
	}
	used, slot := map[string]bool{}, ""
	for _, m := range pctDev.FindAllStringSubmatch(conf, -1) {
		used[m[1]] = true
		if m[2] == req.Path {
			slot = m[1]
		}
	}
	switch {
	case req.Remove && slot == "":
		return "CT " + id + " doesn't have it", nil
	case req.Remove:
		if _, err := run("set", id, "--delete", "dev"+slot); err != nil {
			return "", err
		}
	case slot != "":
		return "CT " + id + " already has " + req.Path, nil
	default:
		if out, err := y.Exec(ctx, "stat", "-L", "-c", "%F", req.Path); err != nil || !strings.Contains(string(out), "character special") {
			return "", fmt.Errorf("%s isn't there on this node (unplugged?)", req.Path)
		}
		n := 0
		for used[strconv.Itoa(n)] {
			n++
		}
		if _, err := run("set", id, "-dev"+strconv.Itoa(n), req.Path+opts); err != nil {
			return "", err
		}
	}
	done := map[bool]string{true: "took " + req.Path + " out of CT " + id, false: "CT " + id + " has " + req.Path}[req.Remove]
	if st, _ := run("status", id); strings.Contains(st, "running") {
		if _, err := run("reboot", id); err != nil {
			return "", err
		}
		done += " (restarted so it sees that)"
	}
	return done, nil
}

func (s *Server) usb(w http.ResponseWriter, _ *http.Request) {
	d, err := s.sys().ListUSB()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, d)
}

func (s *Server) lxcDevice(w http.ResponseWriter, r *http.Request) {
	postJSON(w, r, func(req LXCDeviceRequest) (string, error) { return s.sys().LXCDevice(r.Context(), req) })
}

// USB lists the USB devices on the agent's machine.
func (c *Client) USB(ctx context.Context) ([]USBDevice, error) {
	resp, err := c.do(ctx, http.MethodGet, "/v1/usb", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var d []USBDevice
	return d, json.NewDecoder(resp.Body).Decode(&d)
}

// LXCDevice has the agent (on a Proxmox node) pass a serial port into a container.
func (c *Client) LXCDevice(ctx context.Context, req LXCDeviceRequest) (string, error) {
	return c.post(ctx, "/v1/lxc/device", req)
}
