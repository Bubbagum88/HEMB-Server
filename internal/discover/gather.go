package discover

import (
	"context"
	"errors"
	"net/netip"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/ha"
)

// Report is the Devices list with what went wrong on each side, so the page and the command can say it.
type Report struct {
	Devices  []Device `json:"devices"`
	HA       string   `json:"ha,omitempty"`       // why Home Assistant couldn't be read; empty when it was
	Listened []string `json:"listened,omitempty"` // networks HEMB asked on itself
	Listen   string   `json:"listen,omitempty"`   // why HEMB's own listening didn't run or failed
}

// ErrNoToken: HEMB has no Home Assistant token, so it can't read HA's Discovered list.
var ErrNoToken = errors.New("HEMB has no Home Assistant token yet (in Home Assistant: your profile > Security > Long-lived access tokens)")

// Gather reads Home Assistant's discovered cards and entries (when c has a token) and, only when listen is
// set, asks the listed networks itself.
func Gather(ctx context.Context, d catalog.Devices, c *ha.Client, nets []netip.Prefix, listen bool, o Options) Report {
	var rep Report
	var flows []ha.Discovered
	var entries []ha.Entry
	if !c.HasToken() {
		rep.HA = ErrNoToken.Error()
	} else if ws, err := c.Dial(ctx); err != nil {
		rep.HA = err.Error()
	} else {
		flows, err = ws.DiscoveredFlows(ctx)
		ws.Close()
		if err == nil {
			entries, err = c.Entries(ctx, "")
		}
		if err != nil {
			rep.HA = err.Error()
		}
	}
	var heard []Heard
	if listen {
		for _, n := range nets {
			rep.Listened = append(rep.Listened, n.String())
		}
		var err error
		if heard, err = Listen(ctx, d, nets, o); err != nil {
			rep.Listen = err.Error()
		}
	}
	rep.Devices = List(d, flows, entries, heard)
	return rep
}
