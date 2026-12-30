package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/discover"
	"github.com/Bubbagum88/hemb-server/internal/ha"
)

const devicesUsage = `usage:
  hemb devices                      speakers, TVs and Cast devices Home Assistant found, and which are players yet
  hemb devices --listen [network]   also ask the networks you listed (or the one named) yourself, by mDNS and SSDP
  hemb devices add <number|all>     press Configure on Home Assistant's card for a device (all: every one that
                                    needs no pairing on the device), and share the new player
                                    with the voice assistant
  hemb devices ignore <number>      tell Home Assistant to stop offering a device`

// cmdDevices: the Devices list (docs/devices.md).
func cmdDevices(path string, args []string) error {
	cfg, err := config.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no config at %s yet: run hemb setup", path)
	} else if err != nil {
		return err
	}
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	c := ha.New(cfg.HA.URL, cfg.Token())
	verb := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		verb, args = args[0], args[1:]
	}
	switch verb {
	case "":
		return devicesList(os.Stdout, cfg, cat, c, args)
	case "add", "ignore":
		if len(args) != 1 {
			return errors.New(devicesUsage)
		}
		return devicesAct(os.Stdout, verb, args[0], cat, c)
	default:
		return errors.New(devicesUsage)
	}
}

func devicesList(w io.Writer, cfg config.Config, cat *catalog.Catalog, c *ha.Client, args []string) error {
	fs := flag.NewFlagSet("devices", flag.ContinueOnError)
	listen := fs.Bool("listen", false, "ask the listed networks yourself (mDNS and SSDP)")
	asJSON := fs.Bool("json", false, "print the raw list")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var nets []netip.Prefix
	for _, a := range fs.Args() {
		p, err := netip.ParsePrefix(a)
		if err != nil {
			return fmt.Errorf("%q: give a network like 192.168.1.0/24", a)
		}
		nets = append(nets, p.Masked())
	}
	if len(fs.Args()) > 0 && !*listen {
		return errors.New("a network only means something with --listen: hemb devices --listen " + fs.Arg(0))
	}
	if *listen && len(nets) == 0 {
		nets = homeNetworks(cfg)
		if len(nets) == 0 {
			return errors.New("which network should HEMB ask on? It never picks one itself: hemb devices --listen 192.168.1.0/24, or list your networks with hemb setup")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if *listen && !*asJSON {
		fmt.Fprintf(w, "Asking %s for speakers, TVs and Cast devices (mDNS and SSDP, a few seconds). Nothing else is touched.\n\n", joinNets(nets))
	}
	rep := discover.Gather(ctx, cat.Devices, c, nets, *listen, discover.Options{})
	if *asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	printDevices(w, rep, *listen)
	return nil
}

func homeNetworks(cfg config.Config) []netip.Prefix {
	var nets []netip.Prefix
	if cfg.Home != nil {
		for _, n := range cfg.Home.Networks {
			if p, err := netip.ParsePrefix(n); err == nil {
				nets = append(nets, p.Masked())
			}
		}
	}
	return nets
}

func joinNets(nets []netip.Prefix) string {
	var s []string
	for _, n := range nets {
		s = append(s, n.String())
	}
	return strings.Join(s, ", ")
}

var stateWords = map[string]string{
	discover.StateWaiting: "Home Assistant found it: hemb devices add %d",
	discover.StateAdded:   "a player in Home Assistant",
	discover.StateUnseen:  "Home Assistant hasn't found it (is HA on that network, with host networking?)",
	discover.StateMAOnly:  "no Home Assistant integration; Music Assistant plays it",
}

func printDevices(w io.Writer, rep discover.Report, listened bool) {
	if rep.HA != "" {
		fmt.Fprintf(w, "Couldn't read Home Assistant's Discovered list: %s\n\n", rep.HA)
	}
	if rep.Listen != "" {
		fmt.Fprintf(w, "Couldn't listen on %s: %s\n\n", strings.Join(rep.Listened, ", "), rep.Listen)
	}
	if len(rep.Devices) == 0 {
		fmt.Fprintln(w, "No speakers, TVs or Cast devices waiting.")
		if !listened {
			fmt.Fprintln(w, "Home Assistant lists what it finds by itself; hemb devices --listen asks your listed networks too.")
		}
		return
	}
	n := 0
	for _, d := range rep.Devices {
		where := d.Integration
		if d.Host != "" {
			where += ", " + d.Host
		}
		if d.Model != "" {
			where += ", " + d.Model
		}
		state := stateWords[d.State]
		if d.State == discover.StateWaiting {
			n++
			state = fmt.Sprintf(state, n)
		}
		fmt.Fprintf(w, "  %-28s %s\n  %-28s %s\n", d.Name, where, "", state)
		if d.State == discover.StateWaiting && d.Pairing != "" {
			fmt.Fprintf(w, "  %-28s pairing: %s\n", "", d.Pairing)
		}
		if d.MusicAssistant != "" && d.State != discover.StateUnseen {
			fmt.Fprintf(w, "  %-28s Music Assistant plays it with its %s provider\n", "", d.MusicAssistant)
		}
	}
}

// devicesAct adds or ignores waiting cards by their number in the list (or all of them, for add).
func devicesAct(w io.Writer, verb, which string, cat *catalog.Catalog, c *ha.Client) error {
	if !c.HasToken() {
		return discover.ErrNoToken
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ws, err := c.Dial(ctx)
	if err != nil {
		return err
	}
	defer ws.Close()
	flows, err := ws.DiscoveredFlows(ctx)
	if err != nil {
		return err
	}
	waiting := discover.List(cat.Devices, flows, nil, nil)
	var picked []discover.Device
	if which == "all" && verb == "add" {
		for _, d := range waiting {
			if d.Pairing == "" {
				picked = append(picked, d)
			}
		}
		if len(picked) == 0 {
			fmt.Fprintln(w, "Nothing to add that doesn't need someone at the device. hemb devices lists them.")
			return nil
		}
	} else {
		i, err := strconv.Atoi(which)
		if err != nil || i < 1 || i > len(waiting) {
			return fmt.Errorf("%q: give the number hemb devices shows (1 to %d)", which, len(waiting))
		}
		picked = []discover.Device{waiting[i-1]}
	}
	var failed int
	for _, d := range picked {
		if verb == "ignore" {
			if err := ws.IgnoreDiscovered(ctx, d.FlowID, d.Name); err != nil {
				return err
			}
			fmt.Fprintf(w, "Home Assistant won't offer %s again (Settings > Devices & services > Ignored brings it back).\n", d.Name)
			continue
		}
		if d.Pairing != "" {
			fmt.Fprintf(w, "%s: %s\n", d.Name, d.Pairing)
		}
		msg, err := c.AddPlayer(ctx, d.FlowID, d.Domain)
		var np ha.ErrNeedsPerson
		switch {
		case errors.As(err, &np):
			failed++
			fmt.Fprintf(w, "%s: %s. Its card is still in Home Assistant: %s/config/integrations/dashboard\n", d.Name, np.Why, c.URL)
		case err != nil:
			return err
		default:
			fmt.Fprintf(w, "%s: %s\n", d.Name, msg)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d device(s) need you", failed)
	}
	return nil
}
