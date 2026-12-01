package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeSystemd struct {
	calls   []string
	enabled bool
	active  bool
}

func (f *fakeSystemd) run(_ context.Context, args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	switch args[0] {
	case "is-active":
		if f.active {
			return "active", nil
		}
		return "inactive", os.ErrNotExist
	case "is-enabled":
		if f.enabled {
			return "enabled", nil
		}
		return "disabled", os.ErrNotExist
	case "enable":
		f.enabled = true
	case "start", "restart":
		f.active = true
	case "disable":
		f.enabled, f.active = false, false
	}
	return "", nil
}

func fakeService(t *testing.T, root bool, free bool) (*fakeSystemd, string) {
	t.Helper()
	dir := t.TempDir()
	f := &fakeSystemd{}
	oldDir, oldRun, oldCtl, oldRoot, oldFree := unitDir, systemdRun, systemctl, serviceRoot, portFree
	t.Cleanup(func() {
		unitDir, systemdRun, systemctl, serviceRoot, portFree = oldDir, oldRun, oldCtl, oldRoot, oldFree
	})
	unitDir, systemdRun, systemctl = filepath.Join(dir, "units"), dir, f.run
	serviceRoot = func() bool { return root }
	portFree = func(string) bool { return free }
	return f, filepath.Join(dir, "units", "hemb.service")
}

func TestServiceInstall(t *testing.T) {
	f, unit := fakeService(t, true, true)
	cfg := filepath.Join(t.TempDir(), "hemb.json")
	var out bytes.Buffer
	if err := service(cfg, []string{"install", "--listen", ":8790"}, &out); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(unit)
	if err != nil {
		t.Fatal(err)
	}
	u := string(b)
	for _, want := range []string{"After=network-online.target docker.service", "Restart=always", "Environment=HEMB_CONFIG=" + cfg, " serve --listen :8790\n", "WantedBy=multi-user.target"} {
		if !strings.Contains(u, want) {
			t.Errorf("unit lacks %q:\n%s", want, u)
		}
	}
	if !f.enabled || !f.active {
		t.Fatalf("not enabled and started: %v", f.calls)
	}
	// again: nothing to do
	out.Reset()
	f.calls = nil
	if err := service(cfg, []string{"install", "--listen", ":8790"}, &out); err != nil || !strings.Contains(out.String(), "Already set up") {
		t.Fatalf("second install: %v %q %v", err, out.String(), f.calls)
	}
	// another port: the unit changes and the running page restarts
	f.calls = nil
	if err := service(cfg, []string{"install"}, &out); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(unit); strings.Contains(string(b), "--listen") || !strings.Contains(strings.Join(f.calls, ";"), "restart hemb.service") {
		t.Errorf("changed unit: %s %v", b, f.calls)
	}
	if err := service(cfg, []string{"remove"}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unit); !os.IsNotExist(err) || f.enabled {
		t.Errorf("remove left the unit or kept it enabled")
	}
}

func TestServiceInstallRefuses(t *testing.T) {
	cfg := "/etc/hemb/hemb.json"
	var out bytes.Buffer
	fakeService(t, false, true)
	if err := service(cfg, []string{"install"}, &out); err == nil || !strings.Contains(err.Error(), "needs root") {
		t.Errorf("not root: %v", err)
	}
	_, unit := fakeService(t, true, false)
	if err := service(cfg, []string{"install"}, &out); err == nil || !strings.Contains(err.Error(), "started by hand") {
		t.Errorf("port taken by a page started by hand: %v", err)
	}
	if _, err := os.Stat(unit); !os.IsNotExist(err) {
		t.Error("a refused install wrote the unit")
	}
	fakeService(t, true, true)
	systemdRun = filepath.Join(t.TempDir(), "missing")
	if err := service(cfg, []string{"install"}, &out); err == nil || !strings.Contains(err.Error(), "systemd") {
		t.Errorf("no systemd: %v", err)
	}
	if u := serviceUnit("/usr/local/bin/hemb", cfg, ":8780"); strings.Contains(u, "Environment") || !strings.Contains(u, "ExecStart=/usr/local/bin/hemb serve\n") {
		t.Errorf("default unit:\n%s", u)
	}
}
