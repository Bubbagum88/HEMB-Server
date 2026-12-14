package web

import (
	"context"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// The Review step's Start Docker button: shown only where systemd can start an installed, stopped Docker, and
// it answers with how Docker is once started.
func TestStartDocker(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	running := false
	started := 0
	oldRead, oldStart, oldSys, oldSettle := readDocker, startDocker, hasSystemd, dockerSettle
	defer func() {
		readDocker, startDocker, hasSystemd, dockerSettle = oldRead, oldStart, oldSys, oldSettle
		canInstall = func() (bool, string) { return false, "tests never install" }
	}()
	readDocker = func(context.Context) sysinfo.Docker {
		if running {
			return sysinfo.Docker{Installed: true, Compose: "2.30", Reachable: true, Version: "27"}
		}
		return sysinfo.Docker{Installed: true, Compose: "2.30", Problem: "Cannot connect to the Docker daemon. Is the docker daemon running?"}
	}
	startDocker = func(context.Context) error { started++; running = true; return nil }
	hasSystemd = func() bool { return true }
	dockerSettle = time.Second

	// the page can't install: no button, and POST refuses
	if m := decode(t, do(h, "GET", "/api/setup/docker", "127.0.0.1:1", nil, "")); m["ok"] != false || m["startable"] != false {
		t.Fatalf("not root: %v", m)
	}
	if w := do(h, "POST", "/api/setup/docker", "127.0.0.1:1", jsonHdr, `{}`); w.Code != 409 || started != 0 {
		t.Fatalf("not root start: %d, started %d", w.Code, started)
	}
	canInstall = func() (bool, string) { return true, "" }
	if m := decode(t, do(h, "GET", "/api/setup", "127.0.0.1:1", nil, "")); m["docker"].(map[string]any)["startable"] != true {
		t.Fatalf("setup info docker: %v", m["docker"])
	}
	m := decode(t, do(h, "POST", "/api/setup/docker", "127.0.0.1:1", jsonHdr, `{}`))
	if m["ok"] != true || started != 1 {
		t.Fatalf("start: %v, started %d", m, started)
	}
	// already running: nothing to do
	decode(t, do(h, "POST", "/api/setup/docker", "127.0.0.1:1", jsonHdr, `{}`))
	if started != 1 {
		t.Errorf("started a running Docker again")
	}
	// not installed: never startable
	readDocker = func(context.Context) sysinfo.Docker { return sysinfo.Docker{} }
	if m := decode(t, do(h, "GET", "/api/setup/docker", "127.0.0.1:1", nil, "")); m["startable"] != false || m["fix"] == "" {
		t.Errorf("not installed: %v", m)
	}
}
