package sysinfo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Graphics is what the host offers for hardware video conversion, read from the host itself so compose files
// use the real values (the render group's number differs between distributions, VMs and LXCs).
type Graphics struct {
	DRI           bool     `json:"dri"`            // /dev/dri exists (Intel Quick Sync, AMD, other VA-API)
	RenderNodes   []string `json:"render_nodes"`   // /dev/dri/renderD128, ...
	RenderGID     int      `json:"render_gid"`     // group owning the first render node (-1: none)
	NVIDIA        bool     `json:"nvidia"`         // the NVIDIA driver is loaded
	NVIDIAToolkit bool     `json:"nvidia_toolkit"` // the NVIDIA Container Toolkit is installed (needed for Docker)
}

// readGraphics looks under root ("" or "/" for this machine; tests pass a fake tree).
func readGraphics(root string) Graphics {
	g := Graphics{RenderGID: -1}
	dri := filepath.Join(root, "/dev/dri")
	if st, err := os.Stat(dri); err == nil && st.IsDir() {
		g.DRI = true
		entries, _ := os.ReadDir(dri)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "renderD") {
				g.RenderNodes = append(g.RenderNodes, "/dev/dri/"+e.Name())
			}
		}
		if len(g.RenderNodes) > 0 {
			g.RenderGID = fileGID(filepath.Join(root, g.RenderNodes[0]))
		}
	}
	for _, p := range []string{"/proc/driver/nvidia/version", "/dev/nvidia0"} {
		if _, err := os.Stat(filepath.Join(root, p)); err == nil {
			g.NVIDIA = true
		}
	}
	return g
}

func nvidiaToolkit() bool {
	for _, b := range []string{"nvidia-container-toolkit", "nvidia-container-runtime", "nvidia-ctk"} {
		if _, err := exec.LookPath(b); err == nil {
			return true
		}
	}
	return false
}

// Docker is what the Docker install on this machine looks like. Read it with ReadDocker (it runs the docker
// command, so it isn't part of Read).
type Docker struct {
	Installed bool   `json:"installed"`         // the docker command exists
	Reachable bool   `json:"reachable"`         // the daemon answered (as this user)
	Version   string `json:"version"`           // server version
	Compose   string `json:"compose"`           // Compose v2 plugin version ("" = missing)
	Rootless  bool   `json:"rootless"`          // the daemon runs rootless
	Problem   string `json:"problem,omitempty"` // why it isn't reachable, in the daemon's words
}

// ReadDocker asks the docker command what it has: the server version, rootless or not, and the Compose v2
// plugin (HEMB uses "docker compose", not the old docker-compose).
func ReadDocker(ctx context.Context) Docker {
	var d Docker
	if _, err := lookDocker(); err != nil {
		return d
	}
	d.Installed = true
	run := func(args ...string) (string, error) {
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		out, err := dockerCmd(c, args...)
		return strings.TrimSpace(string(out)), err
	}
	if out, err := run("compose", "version", "--short"); err == nil {
		d.Compose = strings.TrimPrefix(out, "v")
	}
	out, err := run("info", "--format", "{{.ServerVersion}}|{{json .SecurityOptions}}")
	if err != nil {
		d.Problem = lastLine(out)
		return d
	}
	d.Reachable = true
	ver, sec, _ := strings.Cut(out, "|")
	d.Version = ver
	d.Rootless = strings.Contains(sec, "name=rootless")
	return d
}

// The docker command, replaced in tests.
var (
	lookDocker = func() (string, error) { return exec.LookPath("docker") }
	dockerCmd  = func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	}
)

// ExistingParent is the folder itself, or the nearest parent that exists (setup may not have made it yet).
func ExistingParent(p string) string {
	for p != "" {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p
		}
		i := strings.LastIndex(strings.TrimRight(p, "/"), "/")
		if i <= 0 {
			if _, err := os.Stat("/"); err == nil {
				return "/"
			}
			return ""
		}
		p = p[:i]
	}
	return ""
}

// FreeGB is the free space, in whole GB, where path is (or will be, for a folder not made yet). -1: unknown.
func FreeGB(path string) int {
	p := ExistingParent(path)
	if p == "" {
		return -1
	}
	_, free, _, ok := Disk(p)
	if !ok {
		return -1
	}
	return int(free >> 30)
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
