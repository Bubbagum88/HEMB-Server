package ops

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/stacks"
)

// TestRealDockerStates starts a throwaway Compose project (hemb-dockertest, busybox only) whose containers crash
// in a loop, run out of memory, fail their health check, finish a one-off job and get stopped, then reads them back
// the way hemb check does and takes the project down again. Opt-in, since it needs a Docker daemon and an image:
// HEMB_TEST_DOCKER=1 go test ./internal/ops -run RealDocker
func TestRealDockerStates(t *testing.T) {
	if os.Getenv("HEMB_TEST_DOCKER") == "" {
		t.Skip("set HEMB_TEST_DOCKER=1 to test against the Docker daemon on this machine")
	}
	const project = "hemb-dockertest"
	dir := t.TempDir()
	compose := `services:
  crashy:
    image: busybox
    restart: unless-stopped
    command: ["sh", "-c", "sleep 2; exit 1"]
  hog:
    image: busybox
    restart: "no"
    mem_limit: 8m
    memswap_limit: 8m
    command: ["sh", "-c", "head -c 64m /dev/zero | tail > /dev/null"]
  sick:
    image: busybox
    restart: unless-stopped
    init: true
    command: ["sleep", "3600"]
    healthcheck:
      test: ["CMD", "sh", "-c", "echo web page not answering; exit 1"]
      interval: 2s
      retries: 2
  login:
    image: busybox
    restart: "no"
    command: ["true"]
  fine:
    image: busybox
    restart: unless-stopped
    init: true
    command: ["sleep", "3600"]
  stopped:
    image: busybox
    restart: unless-stopped
    init: true
    command: ["sleep", "3600"]
`
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
	docker := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	docker("compose", "-p", project, "-f", filepath.Join(dir, "compose.yaml"), "up", "-d")
	defer exec.Command("docker", "compose", "-p", project, "-f", filepath.Join(dir, "compose.yaml"), "down", "-t", "1").Run()
	docker("stop", project+"-stopped-1")
	time.Sleep(25 * time.Second) // a few crash-restart rounds, and two failed health checks

	all, err := stacks.List(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var p stacks.Project
	for _, x := range all {
		if x.Name == project {
			p = x
		}
	}
	if len(p.Services) != 6 {
		t.Fatalf("expected 6 containers in %s, got %+v", project, p)
	}
	want := map[string]struct {
		ok   bool
		text string
	}{
		"crashy":  {false, "crash"},
		"hog":     {false, "its own memory limit (8 MB)"},
		"sick":    {false, "health check fails: web page not answering"},
		"login":   {true, "one-off job"},
		"fine":    {true, "running"},
		"stopped": {false, "should be running"},
	}
	for _, s := range p.Services {
		c := judgeContainer(project, s)
		t.Logf("%-8s %-10s restarts=%d → ok=%v %s | fix: %s", s.Name, s.State, s.Docker.Restarts, c.OK, c.Detail, c.Fix)
		w := want[s.Name]
		if c.OK != w.ok || !strings.Contains(c.Detail, w.text) {
			t.Errorf("%s: got ok=%v %q, want ok=%v containing %q", s.Name, c.OK, c.Detail, w.ok, w.text)
		}
	}
	h := judgeApp(p)
	t.Logf("app: ok=%v %s | fix: %s", h.OK, h.Detail, h.Fix)
	if h.OK {
		t.Error("the app as a whole should need attention")
	}
}
