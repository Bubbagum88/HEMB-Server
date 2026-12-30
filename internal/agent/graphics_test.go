package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestListGPUs(t *testing.T) {
	y := System{DRMDir: t.TempDir()}
	for card, driver := range map[string]string{"card0": "i915", "renderD128": "i915", "renderD129": "nvidia", "renderD130": "amdgpu", "card0-HDMI-A-1": "i915"} {
		if err := os.MkdirAll(filepath.Join(y.DRMDir, card, "device"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../../../bus/pci/drivers/"+driver, filepath.Join(y.DRMDir, card, "device", "driver")); err != nil {
			t.Skip("no symlinks here:", err)
		}
	}
	got, err := y.ListGPUs()
	if err != nil || len(got) != 2 || got[0] != (GPU{"/dev/dri/renderD128", "i915"}) || got[1] != (GPU{"/dev/dri/renderD130", "amdgpu"}) {
		t.Errorf("%+v %v", got, err)
	}
	y.DRMDir += "/none"
	if got, err := y.ListGPUs(); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no graphics: %v %v", got, err)
	}
}
