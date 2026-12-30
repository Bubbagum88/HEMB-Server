package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
)

// Graphics of the agent's machine (docs/proxmox.md, "Graphics for the media apps"): what a Proxmox node can lend its
// containers for converting video. The node and its containers share it; nothing is taken from the node.

// GPU is one graphics processor's render node.
type GPU struct {
	Path   string `json:"path"`   // /dev/dri/renderD128
	Driver string `json:"driver"` // i915, xe, amdgpu, radeon
}

// RenderPath is a render node: the part of a graphics processor that converts video, without the screen.
var RenderPath = regexp.MustCompile(`^/dev/dri/renderD\d{3}$`)

// the kernel drivers behind the apps' "intel-amd" choice; NVIDIA's own works another way
var renderDrivers = []string{"i915", "xe", "amdgpu", "radeon"}

// ListGPUs reads the Intel and AMD render nodes from the kernel's list.
func (y System) ListGPUs() ([]GPU, error) {
	root := y.DRMDir
	if root == "" {
		root = "/sys/class/drm"
	}
	out := []GPU{}
	es, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil // no graphics
	} else if err != nil {
		return nil, err
	}
	for _, e := range es {
		p := "/dev/dri/" + e.Name()
		to, err := os.Readlink(filepath.Join(root, e.Name(), "device", "driver"))
		if d := filepath.Base(to); err == nil && RenderPath.MatchString(p) && slices.Contains(renderDrivers, d) {
			out = append(out, GPU{Path: p, Driver: d})
		}
	}
	return out, nil
}

func (s *Server) graphics(w http.ResponseWriter, _ *http.Request) {
	g, err := s.sys().ListGPUs()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, g)
}

// GPUs lists the Intel and AMD graphics on the agent's machine.
func (c *Client) GPUs(ctx context.Context) ([]GPU, error) {
	resp, err := c.do(ctx, http.MethodGet, "/v1/graphics", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var g []GPU
	return g, json.NewDecoder(resp.Body).Decode(&g)
}
