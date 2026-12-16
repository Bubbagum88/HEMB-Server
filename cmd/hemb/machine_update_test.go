package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// fakeAgentMachine is a paired machine whose agent runs in this test: its "program" is a file holding its
// version, and a restart makes it answer with whatever that file now says.
type fakeAgentMachine struct {
	mu   sync.Mutex
	ver  string
	arch string
	exe  string
	addr string
	fp   string
	tok  string
}

func (m *fakeAgentMachine) version() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ver
}

func newFakeAgentMachine(t *testing.T, ver, arch string) *fakeAgentMachine {
	t.Helper()
	m := &fakeAgentMachine{ver: ver, arch: arch}
	dir := t.TempDir()
	cert, fp, err := agent.LoadOrCreateCert(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.exe = filepath.Join(t.TempDir(), "hemb")
	if err := os.WriteFile(m.exe, []byte("hemb "+ver), 0o755); err != nil {
		t.Fatal(err)
	}
	s := &agent.Server{Dir: dir, Version: ver, Cert: cert, Fingerprint: fp, Executable: m.exe,
		ReadFacts: func(context.Context) agent.Facts {
			return agent.Facts{Version: m.version(), Sys: sysinfo.Info{Arch: m.arch}}
		},
		RunVersion: func(_ context.Context, exe string) (string, error) {
			b, err := os.ReadFile(exe)
			return string(b), err
		},
	}
	s.Restart = func() { // the agent starts again as the build now in place
		b, _ := os.ReadFile(m.exe)
		m.mu.Lock()
		m.ver = strings.TrimPrefix(string(b), "hemb ")
		m.mu.Unlock()
	}
	ts := httptest.NewUnstartedServer(s.Handler())
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	m.addr = strings.TrimPrefix(ts.URL, "https://")
	code, err := agent.NewCode(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	m.fp, m.tok, _, err = agent.Pair(ctx, m.addr, code, "test")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMachineUpdate(t *testing.T) {
	oldVersion, oldFor, oldSelf, oldPoll := version, agentFor, selfExecutable, restartPoll
	t.Cleanup(func() { version, agentFor, selfExecutable, restartPoll = oldVersion, oldFor, oldSelf, oldPoll })
	version, restartPoll = "v2", time.Millisecond
	self := filepath.Join(t.TempDir(), "hemb")
	if err := os.WriteFile(self, []byte("hemb v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	selfExecutable = func() (string, error) { return self, nil }

	machines := map[string]*fakeAgentMachine{
		"192.168.1.60": newFakeAgentMachine(t, "v1", runtime.GOARCH), // behind: gets the new build
		"192.168.1.61": newFakeAgentMachine(t, "v2", runtime.GOARCH), // already up to date
		"192.168.1.62": newFakeAgentMachine(t, "v1", "riscv64"),      // another kind of processor
	}
	agentFor = func(_ config.Config, host string) (*agent.Client, error) {
		m := machines[host]
		return &agent.Client{Addr: m.addr, Fingerprint: m.fp, Token: m.tok}, nil
	}
	path := filepath.Join(t.TempDir(), "hemb.json")
	cfg := config.Default()
	cfg.Machines = map[string]config.Machine{"nas.lan": {Name: "NAS"}} // not paired: left out
	for h := range machines {
		cfg.Machines[h] = config.Machine{Agent: &config.AgentLink{Port: 8781, Fingerprint: machines[h].fp}}
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err := machineUpdate(path, nil, &out)
	if err == nil || !strings.Contains(err.Error(), "1 of 3") {
		t.Errorf("one machine can't take this build, so 1 of 3 failed; got %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"192.168.1.60: updated from v1 to v2",
		"192.168.1.61: already runs HEMB v2",
		"192.168.1.62: it is riscv64",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "nas.lan") || strings.Contains(got, "NAS") {
		t.Errorf("an unpaired machine was tried:\n%s", got)
	}
	if b, _ := os.ReadFile(machines["192.168.1.60"].exe); string(b) != "hemb v2" {
		t.Errorf(".60 runs %q", b)
	}
	if b, _ := os.ReadFile(machines["192.168.1.62"].exe); string(b) != "hemb v1" {
		t.Errorf("the riscv64 machine was changed: %q", b)
	}

	// naming one machine updates only that one
	out.Reset()
	machines["192.168.1.60"].mu.Lock()
	machines["192.168.1.60"].ver = "v1"
	machines["192.168.1.60"].mu.Unlock()
	if err := machineUpdate(path, []string{"192.168.1.61", "--force"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), ".60") {
		t.Errorf("only the named machine: %s", out.String())
	}
	if err := machineUpdate(path, []string{"--bogus"}, &out); err == nil {
		t.Error("an unknown flag should be refused")
	}
}

func TestMachineUpdateWithNothingPaired(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hemb.json")
	if err := config.Default().Save(path); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := machineUpdate(path, nil, &out); err != nil || !strings.Contains(out.String(), "No paired machines") {
		t.Errorf("err %v, out %q", err, out.String())
	}
}
