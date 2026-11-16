package sysinfo

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestReadGraphics(t *testing.T) {
	root := t.TempDir()
	if g := readGraphics(root); g.DRI || g.NVIDIA || g.RenderGID != -1 {
		t.Fatalf("empty machine: %+v", g)
	}
	dri := filepath.Join(root, "dev", "dri")
	if err := os.MkdirAll(dri, 0o755); err != nil {
		t.Fatal(err)
	}
	if g := readGraphics(root); !g.DRI || len(g.RenderNodes) != 0 || g.RenderGID != -1 {
		t.Fatalf("/dev/dri without a render node: %+v", g)
	}
	for _, n := range []string{"card0", "renderD128"} {
		if err := os.WriteFile(filepath.Join(dri, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	g := readGraphics(root)
	if len(g.RenderNodes) != 1 || g.RenderNodes[0] != "/dev/dri/renderD128" {
		t.Fatalf("render nodes: %v", g.RenderNodes)
	}
	if runtime.GOOS == "linux" && g.RenderGID != os.Getgid() {
		t.Fatalf("render gid %d, want the file's group %d", g.RenderGID, os.Getgid())
	}
	if err := os.MkdirAll(filepath.Join(root, "proc", "driver", "nvidia"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "proc", "driver", "nvidia", "version"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !readGraphics(root).NVIDIA {
		t.Fatal("NVIDIA driver not seen")
	}
}

func TestFreeGB(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("disk sizes are read on Linux only")
	}
	dir := t.TempDir()
	if FreeGB(filepath.Join(dir, "not", "made", "yet")) < 0 {
		t.Fatal("a folder not made yet should report its parent's free space")
	}
}
