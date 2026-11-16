package ops

import (
	"context"
	"fmt"

	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// HostCheck is one thing about this machine that the programs HEMB installs here depend on.
type HostCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

// MinFreeGB is the free space below which the app data folder fails its check (databases stop writing).
const MinFreeGB = 2

var readDocker = sysinfo.ReadDocker // tests replace it

// hostChecks tests this machine, only when HEMB installs something here and the plan was built from a real
// machine (not a test's empty sysinfo).
func hostChecks(ctx context.Context, p *engine.Plan) []HostCheck {
	var local []*engine.Node
	for _, n := range p.Nodes {
		if n.Instance.Install {
			local = append(local, n)
		}
	}
	if len(local) == 0 || !p.Sys.Probed {
		return nil
	}
	var out []HostCheck
	out = append(out, dockerCheck(readDocker(ctx)))
	if free := sysinfo.FreeGB(p.Cfg.DataDir); free >= 0 {
		c := HostCheck{Name: "Free space for app data", OK: free >= MinFreeGB, Detail: fmt.Sprintf("%d GB free at %s", free, p.Cfg.DataDir)}
		if !c.OK {
			c.Fix = "free up space on that disk, or move data_dir to a bigger one: the programs' databases stop working when it fills"
		}
		out = append(out, c)
	}
	for _, n := range local {
		gpu := engine.OptionValue(n, "gpu")
		if gpu == "" || gpu == "none" {
			continue
		}
		c := HostCheck{Name: n.Component.Name + " graphics (" + gpu + ")", OK: true}
		if probs := engine.GraphicsProblems(n, p.Sys); len(probs) > 0 {
			c.OK, c.Detail = false, probs[0]
			c.Fix = "hemb options " + n.Component.ID + " gpu=none turns it off until the hardware is ready"
		} else if gpu == "intel-amd" {
			c.Detail = fmt.Sprintf("%s, group %d", p.Sys.Graphics.RenderNodes[0], p.Sys.Graphics.RenderGID)
		} else {
			c.Detail = "NVIDIA driver and Container Toolkit present"
		}
		out = append(out, c)
	}
	return out
}

func dockerCheck(d sysinfo.Docker) HostCheck {
	c := HostCheck{Name: "Docker with Compose v2"}
	switch {
	case !d.Installed:
		c.Detail, c.Fix = "Docker isn't installed", "install Docker Engine: https://docs.docker.com/engine/install/"
	case d.Compose == "":
		c.Detail, c.Fix = "the Docker Compose v2 plugin is missing (HEMB uses \"docker compose\")", "install the docker-compose-plugin package: https://docs.docker.com/compose/install/linux/"
	case !d.Reachable:
		c.Detail, c.Fix = "Docker didn't answer: "+d.Problem, "start Docker (sudo systemctl start docker), or run HEMB with sudo"
	default:
		c.OK = true
		c.Detail = fmt.Sprintf("Docker %s, Compose %s", d.Version, d.Compose)
		if d.Rootless {
			c.Detail += ", rootless"
		}
	}
	return c
}
