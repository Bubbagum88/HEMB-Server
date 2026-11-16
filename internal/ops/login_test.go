package ops

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// An existing Sonarr behind a reverse proxy at /sonarr: HEMB reaches it by its url, and tests the saved key.
func TestConnectToExistingWithLogin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/sonarr/":
			_, _ = w.Write([]byte("Sonarr"))
		case r.URL.Path == "/sonarr/api/v3/system/status" && r.Header.Get("X-Api-Key") == "good":
			_, _ = w.Write([]byte(`{"appName":"Sonarr"}`))
		case r.URL.Path == "/sonarr/api/v3/system/status":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default().WithPath(filepath.Join(t.TempDir(), "hemb.json"))
	cfg.Components = []config.Instance{{ID: "sonarr", URL: srv.URL + "/sonarr"}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	run := func() NodeStatus {
		p := engine.Build(cfg, cat, sysinfo.Info{})
		return Check(context.Background(), p, verbs.New(nil, t.TempDir(), false)).Nodes[0]
	}

	n := run()
	if !n.Result.OK || n.Login != nil || !strings.Contains(n.LoginHint, "hemb login sonarr") {
		t.Fatalf("no key yet: %+v", n)
	}
	if err := cfg.SetSecret("sonarr", LoginSecret, "bad"); err != nil {
		t.Fatal(err)
	}
	if n = run(); n.Login == nil || n.Login.OK || !strings.Contains(n.Login.Detail, "refused") {
		t.Fatalf("wrong key: %+v", n.Login)
	}
	if err := cfg.SetSecret("sonarr", LoginSecret, "good"); err != nil {
		t.Fatal(err)
	}
	if n = run(); n.Login == nil || !n.Login.OK {
		t.Fatalf("right key: %+v", n.Login)
	}
}
