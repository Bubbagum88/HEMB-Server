package agent

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// updateRig is a paired agent whose program is a small file: the fake `version` run prints what the file says.
type updateRig struct {
	s        *Server
	c        *Client
	exe      string
	restarts atomic.Int32
}

func newUpdateRig(t *testing.T) *updateRig {
	t.Helper()
	r := &updateRig{s: newServer(t)}
	bin := t.TempDir()
	r.exe = filepath.Join(bin, "hemb")
	if err := os.WriteFile(r.exe, []byte("hemb v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.s.Executable = r.exe
	r.s.Restart = func() { r.restarts.Add(1) }
	r.s.RunVersion = func(_ context.Context, exe string) (string, error) {
		b, err := os.ReadFile(exe)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(string(b), "crash") {
			return "", errors.New("signal: illegal instruction")
		}
		return string(b) + "\n", nil
	}
	addr := start(t, r.s, nil)
	code, err := NewCode(r.s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	fp, token, _, err := Pair(ctx(t), addr, code, "controller")
	if err != nil {
		t.Fatal(err)
	}
	r.c = &Client{Addr: addr, Fingerprint: fp, Token: token}
	return r
}

// build writes a new HEMB build for the rig to send.
func build(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "hemb-new")
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func (r *updateRig) running(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(r.exe)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// unchanged checks a refused update left the program as it was, with no half-written build beside it.
func (r *updateRig) unchanged(t *testing.T) {
	t.Helper()
	if got := r.running(t); got != "hemb v1" {
		t.Errorf("the program was changed to %q", got)
	}
	ents, _ := os.ReadDir(filepath.Dir(r.exe))
	for _, e := range ents {
		if e.Name() != "hemb" {
			t.Errorf("left behind: %s", e.Name())
		}
	}
	if n := r.restarts.Load(); n != 0 {
		t.Errorf("restarted %d times after a refused update", n)
	}
}

// waitRestarts waits for the agent to have restarted n times: it does so just after its answer is sent.
func (r *updateRig) waitRestarts(t *testing.T, n int32) {
	t.Helper()
	for range 200 {
		if r.restarts.Load() == n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Errorf("restarted %d times, want %d", r.restarts.Load(), n)
}

func TestUpdateSwapsTheBuildAndRestarts(t *testing.T) {
	r := newUpdateRig(t)
	a, err := r.c.Update(ctx(t), build(t, "hemb v2"), "v2", runtime.GOARCH, false)
	if err != nil {
		t.Fatal(err)
	}
	if a.From != "v1" || a.To != "v2" || a.Already {
		t.Errorf("answer %+v", a)
	}
	if got := r.running(t); got != "hemb v2" {
		t.Errorf("program is %q, want the new build", got)
	}
	if b, err := os.ReadFile(r.exe + ".old"); err != nil || string(b) != "hemb v1" {
		t.Errorf("the old build should be kept as hemb.old: %q %v", b, err)
	}
	if fi, err := os.Stat(r.exe); err != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Errorf("the new build must be runnable: %v %v", fi.Mode(), err)
	}
	r.waitRestarts(t, 1)

	// a second update replaces hemb.old with the build that was running
	if _, err := r.c.Update(ctx(t), build(t, "hemb v3"), "v3", "", false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(r.exe + ".old"); string(b) != "hemb v2" {
		t.Errorf("hemb.old should be the build before, got %q", b)
	}
}

func TestUpdateToTheSameVersionChangesNothing(t *testing.T) {
	r := newUpdateRig(t)
	a, err := r.c.Update(ctx(t), build(t, "hemb v1"), "v1", runtime.GOARCH, false)
	if err != nil || !a.Already {
		t.Fatalf("answer %+v, err %v", a, err)
	}
	r.unchanged(t)
	if _, err := r.c.Update(ctx(t), build(t, "hemb v1"), "v1", runtime.GOARCH, true); err != nil {
		t.Fatalf("--force: %v", err)
	}
	r.waitRestarts(t, 1)
}

func TestUpdateRefusesABadBuild(t *testing.T) {
	for _, tc := range []struct {
		name, content, version, arch, want string
	}{
		{"doesn't run here", "crash: built for a newer processor", "v2", runtime.GOARCH, "doesn't run on this machine"},
		{"says another version", "hemb v9", "v2", runtime.GOARCH, `says it is "v9"`},
		{"other processor", "hemb v2", "v2", "riscv64", "this machine is " + runtime.GOARCH},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newUpdateRig(t)
			_, err := r.c.Update(ctx(t), build(t, tc.content), tc.version, tc.arch, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err %v, want %q", err, tc.want)
			}
			r.unchanged(t)
		})
	}
}

func TestUpdateRefusesADamagedUpload(t *testing.T) {
	r := newUpdateRig(t)
	body := strings.NewReader("hemb v2 but cut o")
	req, _ := http.NewRequestWithContext(ctx(t), http.MethodPost, "https://"+r.c.Addr+"/v1/update", body)
	req.Header.Set("Authorization", "Bearer "+r.c.Token)
	req.Header.Set(hdrVersion, "v2")
	req.Header.Set(hdrSHA256, strings.Repeat("ab", 32))
	resp, err := pinned(r.c.Fingerprint, 0).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("status %d, want 422", resp.StatusCode)
	}
	r.unchanged(t)
}

func TestUpdateNeedsPairing(t *testing.T) {
	r := newUpdateRig(t)
	bad := &Client{Addr: r.c.Addr, Fingerprint: r.c.Fingerprint, Token: strings.Repeat("0", 64)}
	if _, err := bad.Update(ctx(t), build(t, "hemb v2"), "v2", "", false); err == nil || !strings.Contains(err.Error(), "not paired") {
		t.Errorf("unpaired update: %v", err)
	}
	r.unchanged(t)
}

func TestUpdateWaitsForAnInstall(t *testing.T) {
	r := newUpdateRig(t)
	r.s.install.Lock() // an install is running
	_, err := r.c.Update(ctx(t), build(t, "hemb v2"), "v2", "", false)
	r.s.install.Unlock()
	if err == nil || !strings.Contains(err.Error(), "installing") {
		t.Errorf("update during an install: %v", err)
	}
	r.unchanged(t)
}

func TestUpdateOfAnOldAgent(t *testing.T) {
	s := newServer(t)
	ts := httptest.NewUnstartedServer(http.NotFoundHandler()) // an agent from before /v1/update
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{s.Cert}}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	c := &Client{Addr: strings.TrimPrefix(ts.URL, "https://"), Fingerprint: s.Fingerprint, Token: "x"}
	if _, err := c.Update(ctx(t), build(t, "hemb v2"), "v2", "", false); !errors.Is(err, ErrOldAgent) {
		t.Errorf("err %v, want ErrOldAgent", err)
	}
}
