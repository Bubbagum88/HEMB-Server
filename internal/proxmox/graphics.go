package proxmox

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

// Graphics for the apps in containers (docs/proxmox.md, "Graphics for the media apps"). An app's gpu option is the
// only setting: where an app set to intel-amd runs in a container HEMB made, the container gets the node's render
// node. Only root may pass a device in, so HEMB's agent on the node does it.

const gpuOption, gpuIntelAMD = "gpu", "intel-amd"

// TakesGraphics: the app can use Intel or AMD graphics.
func TakesGraphics(c catalog.Component) bool {
	o, ok := c.Option(gpuOption)
	return ok && slices.Contains(o.Choices, gpuIntelAMD)
}

// WantsGraphics is the apps in a guest that are set to use graphics of that kind (intel-amd, nvidia).
func WantsGraphics(cfg config.Config, cat *catalog.Catalog, guest, kind string) []string {
	var out []string
	for _, in := range cfg.Components {
		c, ok := cat.Get(in.ID)
		if ok && in.Install && in.Host != "" && cfg.Machines[in.Host].ProxmoxGuest == guest && TakesGraphics(c) && in.Vars[gpuOption] == kind {
			out = append(out, c.Name)
		}
	}
	return out
}

// Graphics gives each container whose apps are set to use Intel or AMD graphics its node's render node. It checks
// first, so a container that has one (by HEMB or by hand) is left alone.
func (mk Maker) Graphics(ctx context.Context, cfg *config.Config, cat *catalog.Catalog) (manual []string, err error) {
	if cfg.Proxmox == nil {
		return nil, nil
	}
	want := map[string][]string{} // guest -> its apps
	for _, m := range cfg.Machines {
		if m.ProxmoxGuest == "" {
			continue
		}
		if apps := WantsGraphics(*cfg, cat, m.ProxmoxGuest, gpuIntelAMD); len(apps) > 0 {
			want[m.ProxmoxGuest] = apps
		}
	}
	if len(want) == 0 {
		return nil, nil
	}
	f, err := Read(ctx, mk.Client)
	if err != nil {
		return nil, err
	}
	for _, g := range f.Guests {
		apps := want[g.Name]
		if len(apps) == 0 || !hasTag(g, "hemb") {
			continue
		}
		step, err := mk.lendGraphics(ctx, *cfg, g, strings.Join(apps, ", "))
		if err != nil {
			return manual, fmt.Errorf("%s: %w", g.Name, err)
		}
		if step != "" {
			manual = append(manual, g.Name+": "+step)
			continue
		}
		for h, m := range cfg.Machines {
			if m.ProxmoxGuest == g.Name {
				m.GPU = gpuIntelAMD
				cfg.Machines[h] = m
			}
		}
	}
	return manual, nil
}

func (mk Maker) lendGraphics(ctx context.Context, cfg config.Config, g Guest, apps string) (step string, err error) {
	if g.Kind != "lxc" {
		return fmt.Sprintf("%s can't share the graphics of %s from a virtual machine; pass the whole graphics card to it in Proxmox (Hardware > Add > PCI Device), or set gpu=none", apps, g.Node), nil
	}
	var conf map[string]any
	if err := mk.Client.Get(ctx, guestPath(g.Kind, g.Node, g.ID)+"/config", &conf); err != nil {
		return "", err
	}
	free := 0
	for conf[fmt.Sprintf("dev%d", free)] != nil {
		free++
	}
	delete(conf, "description") // the person's notes may mention it
	if b, _ := json.Marshal(conf); strings.Contains(string(b), "/dev/dri") {
		return "", nil
	}
	ag, err := mk.nodeAgent(cfg, g.Node)
	if err != nil {
		return fmt.Sprintf("%v. Or, if ls /dev/dri in the Shell of %s shows renderD128, run this there: pct set %d -dev%d /dev/dri/renderD128,gid=%d,mode=0660 && pct reboot %d",
			err, g.Node, g.ID, free, agent.VideoGID, g.ID), nil
	}
	gpus, err := ag.GPUs(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return fmt.Sprintf("HEMB's agent on %s couldn't look for graphics: %v", g.Node, err), nil
	}
	if len(gpus) == 0 {
		return fmt.Sprintf("%s is set to use Intel or AMD graphics, and %s has none that work; set gpu=none (hemb options <app> gpu=none)", apps, g.Node), nil
	}
	// the first one: the apps use one, and each device more is one more that must be there for the container to start
	msg, err := ag.LXCDevice(ctx, agent.LXCDeviceRequest{ID: g.ID, Path: gpus[0].Path})
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return fmt.Sprintf("HEMB's agent on %s couldn't lend it the graphics: %v", g.Node, err), nil
	}
	mk.log(g.Name, msg)
	return "", nil
}
