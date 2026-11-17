package ops

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// stubSafety replaces docker ps/inspect (ps answers psOut; inspect answers env[id]) and the machine's addresses.
func stubSafety(t *testing.T, psOut string, env map[string]string, addrs ...string) func() {
	t.Helper()
	oldDocker, oldAddrs := dockerOutput, interfaceAddrs
	dockerOutput = func(_ context.Context, args ...string) (string, error) {
		if args[0] == "ps" {
			return psOut, nil
		}
		return env[args[len(args)-1]], nil
	}
	interfaceAddrs = func() ([]net.Addr, error) {
		var out []net.Addr
		for _, a := range addrs {
			ip, n, err := net.ParseCIDR(a)
			if err != nil {
				t.Fatal(err)
			}
			n.IP = ip
			out = append(out, n)
		}
		return out, nil
	}
	return func() { dockerOutput, interfaceAddrs = oldDocker, oldAddrs }
}

func TestPrivateFilesCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes")
	}
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfg := config.Default().WithPath(filepath.Join(dir, "hemb.json"))
	cfg.StackDir = filepath.Join(dir, "stack")
	cfg.Components = []config.Instance{{ID: "radicale", Install: true}}
	p := engine.Build(cfg, cat, sysinfo.Info{})
	if _, ok := privateFilesCheck(p, p.Nodes); ok {
		t.Fatal("no secret files yet: nothing to report")
	}
	write := func(path string, mode os.FileMode) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x\n"), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "web-key"), 0o600)
	write(filepath.Join(dir, "secrets", "radicale.calendar_password"), 0o600)
	write(filepath.Join(cfg.StackDir, "radicale", ".env"), 0o600)
	c, ok := privateFilesCheck(p, p.Nodes)
	if !ok || !c.OK || !strings.Contains(c.Detail, "3 secret files") {
		t.Fatalf("all private: %+v", c)
	}
	write(filepath.Join(cfg.StackDir, "radicale", ".env"), 0o644)
	c, _ = privateFilesCheck(p, p.Nodes)
	if c.OK || !strings.Contains(c.Fix, "chmod 600 "+filepath.Join(cfg.StackDir, "radicale", ".env")) {
		t.Fatalf("a readable .env should fail with a chmod fix: %+v", c)
	}
}

func TestAutoUpdaterCheck(t *testing.T) {
	for _, tc := range []struct {
		ps   string
		env  map[string]string
		ok   bool
		want string
	}{
		{"a1\tjellyfin/jellyfin\themb-jellyfin-jellyfin-1", nil, true, "no Watchtower"},
		{"b2\tcontainrrr/watchtower:latest\twatchtower", map[string]string{"b2": `["TZ=UTC"] []`}, false, "watchtower"},
		{"b2\tghcr.io/nicholas-fedor/watchtower\twt", map[string]string{"b2": `["WATCHTOWER_MONITOR_ONLY=true"] []`}, true, "notify-only"},
		{"b2\tcontainrrr/watchtower\twt", map[string]string{"b2": `[] ["--monitor-only"]`}, true, "notify-only"},
		{"c3\tlinuxserver/watchtower-ish\tx", nil, true, "no Watchtower"},
	} {
		restore := stubSafety(t, tc.ps, tc.env)
		c, ok := autoUpdaterCheck(context.Background())
		restore()
		if !ok || c.OK != tc.ok || !strings.Contains(c.Detail, tc.want) {
			t.Errorf("%q: got %+v", tc.ps, c)
		}
		if !c.OK && c.Fix == "" {
			t.Errorf("%q: a failed check needs a fix", tc.ps)
		}
	}
}

func TestPublicAddressCheck(t *testing.T) {
	defer stubSafety(t, "", nil, "127.0.0.1/8", "192.168.1.20/24", "100.101.102.103/32", "fe80::1/64", "2001:db8::5/64")()
	if c, ok := publicAddressCheck(); ok {
		t.Fatalf("home, Tailscale and IPv6 addresses are not reported: %+v", c)
	}
	defer stubSafety(t, "", nil, "192.168.1.20/24", "203.0.113.7/24")()
	c, ok := publicAddressCheck()
	if !ok || c.OK || !strings.Contains(c.Detail, "203.0.113.7") || c.Fix == "" {
		t.Fatalf("a public IPv4 address should be reported with a fix: %+v", c)
	}
}
