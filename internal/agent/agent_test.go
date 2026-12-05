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
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// start runs an agent over TLS with cert (its own unless another is given, to play a machine in the middle).
func start(t *testing.T, s *Server, cert *tls.Certificate) string {
	t.Helper()
	ts := httptest.NewUnstartedServer(s.Handler())
	c := s.Cert
	if cert != nil {
		c = *cert
	}
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{c}}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	return strings.TrimPrefix(ts.URL, "https://")
}

func newServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	cert, fp, err := LoadOrCreateCert(dir)
	if err != nil {
		t.Fatal(err)
	}
	return &Server{Dir: dir, Version: "v1", Cert: cert, Fingerprint: fp,
		ReadFacts: func(context.Context) Facts {
			return Facts{Version: "v1", Sys: sysinfo.Info{Arch: "arm64", Cores: 4, RAMMB: 8000}}
		},
	}
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return c
}

func TestCertIsKept(t *testing.T) {
	dir := t.TempDir()
	_, fp1, err := LoadOrCreateCert(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, fp2, err := LoadOrCreateCert(dir)
	if err != nil || fp1 != fp2 || !strings.HasPrefix(fp1, "sha256:") {
		t.Fatalf("fingerprints %s %s (%v)", fp1, fp2, err)
	}
	if st, err := os.Stat(filepath.Join(dir, "agent-key.pem")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("key file: %v %v", st.Mode(), err)
	}
}

func TestPairOnceThenUseTheKey(t *testing.T) {
	s := newServer(t)
	addr := start(t, s, nil)
	code, err := NewCode(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	fp, token, facts, err := Pair(ctx(t), addr, strings.ToLower(code), "media-server")
	if err != nil {
		t.Fatal(err)
	}
	if fp != s.Fingerprint || len(token) < 32 || facts.Sys.Arch != "arm64" {
		t.Fatalf("fp %s token %q facts %+v", fp, token, facts)
	}
	if _, _, _, err := Pair(ctx(t), addr, code, "again"); err == nil {
		t.Error("a code works once")
	}
	if got := s.Paired(); len(got) != 1 || !strings.HasPrefix(got[0], "media-server") {
		t.Errorf("paired = %v", got)
	}
	b, _ := os.ReadFile(filepath.Join(s.Dir, "controllers.json"))
	if strings.Contains(string(b), token) {
		t.Error("the agent must keep only a hash of the key")
	}

	c := &Client{Addr: addr, Fingerprint: fp, Token: token}
	f, err := c.Facts(ctx(t))
	if err != nil || f.Sys.Cores != 4 {
		t.Fatalf("facts %+v %v", f, err)
	}
	if runtime.GOOS == "linux" {
		tmp := t.TempDir()
		d, err := c.DiskOf(ctx(t), tmp)
		if err != nil || d == nil || d.Size == 0 || d.Path != tmp {
			t.Errorf("disk of %s: %+v %v", tmp, d, err)
		}
		if d, err := c.DiskOf(ctx(t), filepath.Join(tmp, "not-there")); err != nil || d != nil {
			t.Errorf("a missing folder should give no disk: %+v %v", d, err)
		}
	}
	bad := &Client{Addr: addr, Fingerprint: fp, Token: strings.Repeat("0", 64)}
	if _, err := bad.Facts(ctx(t)); err == nil || !strings.Contains(err.Error(), "not paired") {
		t.Errorf("wrong key: %v", err)
	}
	other := &Client{Addr: addr, Fingerprint: "sha256:00", Token: token}
	if _, err := other.Facts(ctx(t)); err == nil || !strings.Contains(err.Error(), "certificate changed") {
		t.Errorf("another certificate: %v", err)
	}
}

func TestWrongCodeAndExpiry(t *testing.T) {
	s := newServer(t)
	addr := start(t, s, nil)
	if _, err := NewCode(s.Dir); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxTries; i++ {
		if _, _, _, err := Pair(ctx(t), addr, "AAAA-BBBB-CCCC", "x"); err == nil || !strings.Contains(err.Error(), "doesn't match") {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	if currentCode(s.Dir, time.Now()) != "" {
		t.Error("the code should be gone after too many wrong tries")
	}
	code, _ := NewCode(s.Dir)
	s.now = func() time.Time { return time.Now().Add(CodeTTL + time.Minute) }
	if _, _, _, err := Pair(ctx(t), addr, code, "x"); err == nil {
		t.Error("an expired code must not pair")
	}
	if _, _, _, err := Pair(ctx(t), addr, "short", "x"); err == nil || !strings.Contains(err.Error(), "12 letters") {
		t.Errorf("short code: %v", err)
	}
}

// A machine in the middle shows its own certificate. It can pass the controller's request on, but the proof in it
// is bound to the certificate the controller saw, so the real agent refuses it.
func TestMachineInTheMiddleCantPair(t *testing.T) {
	s := newServer(t)
	other, _, err := LoadOrCreateCert(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	addr := start(t, s, &other) // answers with another certificate than the one the agent proves with
	code, _ := NewCode(s.Dir)
	if _, _, _, err := Pair(ctx(t), addr, code, "x"); err == nil {
		t.Fatal("paired through a machine in the middle")
	}
	if len(s.Paired()) != 0 {
		t.Error("no controller should be added")
	}
}

func TestInstall(t *testing.T) {
	s := newServer(t)
	var got config.Config
	s.Install = func(_ context.Context, cfg config.Config, id string, dry bool, progress func(Step)) (map[string]string, error) {
		got = cfg
		progress(Step{Component: id, Label: "folders", Outcome: verbs.Outcome{Status: verbs.Done, Detail: "made"}})
		progress(Step{Component: id, Label: "install step 1 (install)", Outcome: verbs.Outcome{Status: verbs.Done}})
		if id == "broken" {
			return nil, errors.New("it broke")
		}
		v, _ := cfg.Secret(id, "db_password")
		return map[string]string{"db_password": v, "api_key": "made-by-the-app"}, nil
	}
	addr := start(t, s, nil)
	code, _ := NewCode(s.Dir)
	fp, token, _, err := Pair(ctx(t), addr, code, "x")
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{Addr: addr, Fingerprint: fp, Token: token}
	home := config.Default()
	// glances installs on another paired machine (another cluster guest): this agent can't see that pairing,
	// so it must not refuse the request over it
	home.Components = []config.Instance{{ID: "immich", Install: true}, {ID: "jellyfin", Host: "192.168.1.10"},
		{ID: "glances", Install: true, Host: "192.168.1.20"}}
	var steps []Step
	saved, err := c.Install(ctx(t), InstallRequest{Version: "v1", Config: home, ID: "immich", Secrets: map[string]string{"db_password": "s3cret"}},
		func(st Step) { steps = append(steps, st) })
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 2 || saved["db_password"] != "s3cret" || saved["api_key"] != "made-by-the-app" {
		t.Fatalf("steps %+v saved %v", steps, saved)
	}
	if got.Path() != s.ConfigPath() {
		t.Errorf("the agent's view of the home belongs in its own folder, got %q", got.Path())
	}
	kept, err := config.Load(s.ConfigPath())
	if err != nil || len(kept.Components) != 3 || !kept.Components[0].InstallsHere() {
		t.Fatalf("agent config %+v %v", kept.Components, err)
	}
	if g := kept.Components[2]; g.ID != "glances" || g.Install || g.Host != "192.168.1.20" {
		t.Errorf("an app another machine installs stays a link only: %+v", g)
	}

	// a later install keeps the apps installed before
	home.Components = []config.Instance{{ID: "immich", Host: "192.168.1.30"}, {ID: "jellyfin", Install: true}}
	if _, err := c.Install(ctx(t), InstallRequest{Version: "v1", Config: home, ID: "jellyfin"}, nil); err != nil {
		t.Fatal(err)
	}
	kept, _ = config.Load(s.ConfigPath())
	for _, in := range kept.Components {
		if !in.InstallsHere() {
			t.Errorf("%s should still install here: %+v", in.ID, in)
		}
	}

	// the SMB login for that machine's share is kept there, under the share's own name; nothing else is taken
	home.Shares = []config.Share{{Source: "//store/media", At: "/mnt/media"}}
	if _, err := c.Install(ctx(t), InstallRequest{Version: "v1", Config: home, ID: "jellyfin",
		ShareLogins: map[string]map[string]string{"share-mnt-media": {"username": "u", "password": "p", "evil": "x"}, "share-other": {"username": "z"}}}, nil); err != nil {
		t.Fatal(err)
	}
	kept, _ = config.Load(s.ConfigPath())
	if u, _ := kept.Secret("share-mnt-media", "username"); u != "u" {
		t.Errorf("share login not kept: %q", u)
	}
	if _, ok := kept.Secret("share-mnt-media", "evil"); ok {
		t.Error("only username and password are taken")
	}
	if _, ok := kept.Secret("share-other", "username"); ok {
		t.Error("a login for a share that machine doesn't have is ignored")
	}
	home.Shares = nil

	if _, err := c.Install(ctx(t), InstallRequest{Version: "v2", Config: home, ID: "jellyfin"}, nil); err == nil || !strings.Contains(err.Error(), "same version") {
		t.Errorf("version mismatch: %v", err)
	}
	home.Components = []config.Instance{{ID: "broken", Install: true}}
	if _, err := c.Install(ctx(t), InstallRequest{Version: "v1", Config: home, ID: "broken"}, nil); err == nil || err.Error() != "it broke" {
		t.Errorf("install error: %v", err)
	}
	home.Components = []config.Instance{{ID: "x", Host: "elsewhere"}}
	if _, err := c.Install(ctx(t), InstallRequest{Version: "v1", Config: home, ID: "x"}, nil); err == nil {
		t.Error("an app not marked to install there must be refused")
	}
}

func TestOnlyTheHomeNetwork(t *testing.T) {
	s := newServer(t)
	for addr, want := range map[string]int{"8.8.8.8:1234": http.StatusForbidden, "192.168.1.5:1234": http.StatusUnauthorized} {
		req := httptest.NewRequest(http.MethodGet, "/v1/facts", nil)
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s: %d, want %d", addr, rec.Code, want)
		}
	}
}

func TestFactsFill(t *testing.T) {
	f := Facts{Sys: sysinfo.Info{Arch: "amd64", Cores: 8, RAMMB: 32000, Graphics: sysinfo.Graphics{RenderNodes: []string{"/dev/dri/renderD128"}}}}
	m := config.Machine{Name: "NAS", Platform: "truenas", PowerOn: "button"}
	f.Fill(&m)
	if m.Platform != "truenas" || m.Arch != "amd64" || m.Cores != 8 || m.GPU != "intel-amd" || m.Name != "NAS" || m.PowerOn != "button" {
		t.Errorf("%+v", m)
	}
	f.Sys.Graphics = sysinfo.Graphics{NVIDIA: true}
	if f.GPU() != "none" {
		t.Error("NVIDIA without the Container Toolkit can't be used by Docker")
	}
}
