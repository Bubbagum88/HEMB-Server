package ops

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

func init() { events.KeepIn("") }

// A fake speech bridge (Wyoming) and a fake Home Assistant that either has the wyoming integration or not.
func setup(t *testing.T, haHasWyoming bool) (config.Config, *ha.Client, int) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				bufio.NewReader(c).ReadString('\n')
				data, _ := json.Marshal(map[string]any{"asr": []map[string]any{{"name": "parakeet", "installed": true}}})
				fmt.Fprintf(c, "{\"type\":\"info\",\"data_length\":%d}\n%s", len(data), data)
			}(c)
		}
	}()
	wyPort := ln.Addr().(*net.TCPAddr).Port
	added := 0
	haSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/":
			w.WriteHeader(401) // probe without token: still "answers"
		case r.URL.Path == "/api/config/config_entries/entry":
			var list []ha.Entry
			if haHasWyoming {
				list = append(list, ha.Entry{Domain: "wyoming", Title: "parakeet", State: "loaded"})
			}
			json.NewEncoder(w).Encode(list)
		case r.Method == "POST" && r.URL.Path == "/api/config/config_entries/flow":
			json.NewEncoder(w).Encode(map[string]any{"type": "form", "flow_id": "x", "data_schema": []map[string]any{{"name": "host", "required": true}, {"name": "port", "required": true}}})
		case r.Method == "POST":
			added++
			json.NewEncoder(w).Encode(map[string]any{"type": "create_entry", "title": "parakeet"})
		}
	}))
	t.Cleanup(haSrv.Close)
	haHost, haPort, _ := net.SplitHostPort(strings.TrimPrefix(haSrv.URL, "http://"))
	cfg := config.Default()
	cfg.ServerIP = "127.0.0.1"
	cfg.HA.URL = haSrv.URL
	off := false
	cfg.Practices = &config.Practices{HABackup: &off} // this fake has no websocket API (hatest has, with backups)
	cfg.Components = []config.Instance{
		{ID: "home-assistant", Host: haHost, Vars: map[string]string{"port": haPort}},
		{ID: "echo-stt", Host: "127.0.0.1", Ports: map[string]int{"stt": wyPort, "tts": wyPort}},
	}
	return cfg, ha.New(haSrv.URL, "tok"), wyPort
}

func plan(t *testing.T, cfg config.Config, wyPort int) *engine.Plan {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	_ = wyPort // set through the config's ports override
	return engine.Build(cfg, cat, sysinfo.Info{})
}

func TestCheckWorkingChain(t *testing.T) {
	cfg, haC, wy := setup(t, true)
	rep := Check(context.Background(), plan(t, cfg, wy), verbs.New(haC, t.TempDir(), false))
	stt := find(rep, "stt")
	if !stt.OK || len(stt.Links) != 2 {
		t.Fatalf("stt route: %+v", stt)
	}
	if !strings.Contains(stt.Links[0].Result.Detail, "parakeet") {
		t.Fatalf("detail: %+v", stt.Links[0])
	}
}

func TestCheckFindsBrokenLink(t *testing.T) {
	cfg, haC, wy := setup(t, false) // bridge up, but HA not connected to it
	rep := Check(context.Background(), plan(t, cfg, wy), verbs.New(haC, t.TempDir(), false))
	stt := find(rep, "stt")
	if stt.OK || !strings.Contains(stt.BrokenAt, "Home Assistant is connected") {
		t.Fatalf("expected the HA side to be the broken link: %+v", stt)
	}
	if !strings.Contains(stt.FixURL, "/config/dashboard") {
		t.Fatalf("fix link should open Home Assistant's settings: %q", stt.FixURL)
	}
}

func TestApplyLinksThroughHomeAssistant(t *testing.T) {
	cfg, haC, wy := setup(t, false)
	res := Apply(context.Background(), plan(t, cfg, wy), verbs.New(haC, t.TempDir(), false), nil)
	var linked, manual int
	for _, r := range res {
		switch r.Outcome.Status {
		case verbs.Done:
			linked++
		case verbs.Manual:
			manual++
		}
	}
	if linked != 2 { // stt and tts both go to the bridge
		t.Fatalf("linked %d: %+v", linked, res)
	}
}

func TestApplyWithoutTokenBecomesNeedsYou(t *testing.T) {
	cfg, _, wy := setup(t, false)
	res := Apply(context.Background(), plan(t, cfg, wy), verbs.New(ha.New(cfg.HA.URL, ""), t.TempDir(), false), nil)
	for _, r := range res {
		if r.Outcome.Status != verbs.Manual || !strings.Contains(r.Outcome.URL, "domain=wyoming") || !strings.Contains(r.Outcome.Text, "wyoming") {
			t.Fatalf("expected a needs-you step with HA's add-integration link: %+v", r)
		}
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	cfg, haC, wy := setup(t, false)
	cfg.Components = append(cfg.Components, config.Instance{ID: "wyoming-piper", Install: true})
	r := verbs.New(haC, t.TempDir(), true)
	ran := false
	r.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) { ran = true; return nil, nil }
	for _, s := range Apply(context.Background(), plan(t, cfg, wy), r, nil) {
		if s.Outcome.Status != verbs.Planned {
			t.Fatalf("dry run did something: %+v", s)
		}
	}
	if ran {
		t.Fatal("dry run executed a command")
	}
}

func find(rep Report, kind string) RouteStatus {
	for _, r := range rep.Routes {
		if r.Kind == kind {
			return r
		}
	}
	return RouteStatus{}
}

func TestGeneratedSecretsAreMadeOnceAndKept(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cat.Get("immich")
	cfg := config.Default().WithPath(t.TempDir() + "/hemb.json")
	generated := 0
	for _, o := range c.Options {
		if o.Type == "secret" && o.Generate {
			generated++
		}
	}
	if msgs := ensureSecrets(cfg, c); generated < 2 || len(msgs) != generated {
		t.Fatalf("want %d new secrets (database and admin passwords), got %v", generated, msgs)
	}
	first, ok := cfg.Secret("immich", "db_password")
	if !ok || len(first) != 32 {
		t.Fatalf("secret %q", first)
	}
	if msgs := ensureSecrets(cfg, c); len(msgs) != 0 {
		t.Errorf("second run changed something: %v", msgs)
	}
	if again, _ := cfg.Secret("immich", "db_password"); again != first {
		t.Error("a database password must never change once made")
	}
}

func TestRequiredSecretHoldsTheInstall(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cat.Get("photoprism")
	cfg := config.Default().WithPath(t.TempDir() + "/hemb.json")
	if m := missingSecrets(cfg, c, nil); len(m) != 1 || m[0] != "admin_password" {
		t.Fatalf("want admin_password missing, got %v", m)
	}
	_ = cfg.SetSecret("photoprism", "admin_password", "long enough")
	if m := missingSecrets(cfg, c, nil); len(m) != 0 {
		t.Fatalf("still missing %v", m)
	}
}

// A required secret behind a when is only required for the answers that ask it (Diun's ntfy topic only when
// notices go to ntfy).
func TestRequiredSecretFollowsWhen(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cat.Get("diun")
	cfg := config.Default().WithPath(t.TempDir() + "/hemb.json")
	if m := missingSecrets(cfg, c, map[string]string{"notify": "home-assistant"}); len(m) != 1 || m[0] != "ha_webhook_id" {
		t.Fatalf("home-assistant: want ha_webhook_id missing, got %v", m)
	}
	if m := missingSecrets(cfg, c, map[string]string{"notify": "ntfy"}); len(m) != 1 || m[0] != "ntfy_topic" {
		t.Fatalf("ntfy: want ntfy_topic missing, got %v", m)
	}
}
