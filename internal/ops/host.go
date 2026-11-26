package ops

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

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
		if n.Instance.InstallsHere() {
			local = append(local, n)
		}
	}
	if len(local) == 0 || !p.Sys.Probed {
		return nil
	}
	var out []HostCheck
	d := readDocker(ctx)
	out = append(out, dockerCheck(d))
	if free := sysinfo.FreeGB(p.Cfg.DataDir); free >= 0 {
		c := HostCheck{Name: "Free space for app data", OK: free >= MinFreeGB, Detail: fmt.Sprintf("%d GB free at %s", free, p.Cfg.DataDir)}
		if !c.OK {
			c.Fix = "free up space on that disk, or move data_dir to a bigger one: the programs' databases stop working when it fills"
		}
		out = append(out, c)
	}
	if c, ok := hardlinkCheck(p, local); ok {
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
	return append(out, safetyChecks(ctx, p, local, d)...)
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

// hardlinkCheck tests that a finished download can be hardlinked (or instantly moved) into the library: the
// two folders must be on one filesystem, and that filesystem must allow hardlinks (some network shares and
// pooled filesystems don't). It runs only when a download client or an *arr app is installed here.
func hardlinkCheck(p *engine.Plan, local []*engine.Node) (HostCheck, bool) {
	movesFiles := false
	for _, n := range local {
		movesFiles = movesFiles || n.Component.Category == "downloads" || n.Component.Category == "automation"
	}
	dl, media := p.Cfg.DownloadsDir, p.Cfg.MediaDir
	if !movesFiles || dl == "" || media == "" {
		return HostCheck{}, false
	}
	c := HostCheck{Name: "Downloads hardlink into the library"}
	for _, d := range []string{dl, media} {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			c.Detail, c.Fix = d+" doesn't exist yet", "sudo hemb apply makes it"
			return c, true
		}
	}
	_, _, devDL, ok1 := sysinfo.Disk(dl)
	_, _, devMedia, ok2 := sysinfo.Disk(media)
	if ok1 && ok2 && devDL != devMedia {
		c.Detail = fmt.Sprintf("%s and %s are on different disks, so every finished download is copied (slow, and needs twice the space)", dl, media)
		c.Fix = "put downloads_dir and media_dir side by side on the same disk (for example /srv/data/downloads and /srv/data/media)"
		return c, true
	}
	if err := tryHardlink(dl, media); err != nil {
		if errors.Is(err, fs.ErrPermission) {
			c.Detail, c.Fix = "couldn't test: no permission to write a test file in "+dl, "run sudo hemb check"
		} else {
			c.Detail = "the disk doesn't allow hardlinks between them: " + err.Error()
			c.Fix = "use a local filesystem (ext4, xfs, btrfs, zfs) for both, or one pool branch for both (mergerfs: category.create=epff)"
		}
		return c, true
	}
	c.OK, c.Detail = true, fmt.Sprintf("%s → %s on the same disk", dl, media)
	return c, true
}

// tryHardlink makes a small file in from, links it into to, and removes both.
func tryHardlink(from, to string) error {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := ".hemb-hardlink-check-" + hex.EncodeToString(b)
	src, dst := filepath.Join(from, name), filepath.Join(to, name)
	if err := os.WriteFile(src, []byte("hemb\n"), 0o600); err != nil {
		return err
	}
	defer os.Remove(src)
	if err := os.Link(src, dst); err != nil {
		var le *os.LinkError
		if errors.As(err, &le) {
			return le.Err
		}
		return err
	}
	return os.Remove(dst)
}
