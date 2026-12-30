package ops

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// A consumer with an API (a list of named links) and a provider that answers on a port: enough to see apply
// reconcile (check first, change only what differs), check read the link, and the ledger find left-overs.
type fakeApp struct {
	mu    sync.Mutex
	items []map[string]any
	posts int
}

func (f *fakeApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("X-Api-Key") != "key" {
		w.WriteHeader(401)
		return
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/links":
		json.NewEncoder(w).Encode(f.items)
	case r.Method == "POST" && r.URL.Path == "/api/links":
		var o map[string]any
		json.NewDecoder(r.Body).Decode(&o)
		f.posts++
		o["id"] = float64(f.posts)
		f.items = append(f.items, o)
		w.WriteHeader(201)
	case r.Method == "DELETE":
		f.items = nil
	default:
		w.WriteHeader(200) // the consumer's root page, for the check probe
	}
}

func reconcilePlan(t *testing.T, appURL string, providerPort int) (*engine.Plan, *fakeApp) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default().WithPath(filepath.Join(dir, "hemb.json"))
	if err := cfg.SetSecret("app", "login", "key"); err != nil {
		t.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(appURL, "http://"))
	step := catalog.Step{Verb: "api-ensure", Collection: "/links", Match: map[string]string{"name": "{provider.name}"},
		Data: map[string]string{"port": "{provider.port}"}}
	need := catalog.Need{Kind: "thing", Protocol: "tcp-thing", Link: []catalog.Step{step}}
	app := &engine.Node{Instance: config.Instance{ID: "app", Host: host},
		Component: catalog.Component{ID: "app", Name: "App", Login: &catalog.Login{Header: "X-Api-Key", Path: "/", Base: "/api"},
			Provides: []catalog.Endpoint{{Kind: "ui", Protocol: "http", Port: atoi(port)}}, Needs: []catalog.Need{need}}, Host: host}
	prov := &engine.Node{Instance: config.Instance{ID: "prov", Host: "127.0.0.1"},
		Component: catalog.Component{ID: "prov", Name: "Prov", Provides: []catalog.Endpoint{{Kind: "thing", Protocol: "tcp-thing", Port: providerPort}}}, Host: "127.0.0.1"}
	p := &engine.Plan{Cfg: cfg, Nodes: []*engine.Node{app, prov}}
	p.Routes = []engine.Route{{Consumer: app, Need: need, Provider: prov, Endpoint: prov.Component.Provides[0]}}
	return p, nil
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

func TestReconcile(t *testing.T) {
	f := &fakeApp{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	p, _ := reconcilePlan(t, srv.URL, ln.Addr().(*net.TCPAddr).Port)
	r := verbs.New(nil, t.TempDir(), false)
	ctx := context.Background()

	// Check before: the provider answers, the link isn't there.
	rep := Check(ctx, p, r)
	if rep.Routes[0].OK || !strings.Contains(rep.Routes[0].BrokenAt, "App is connected to it") {
		t.Fatalf("check before apply: %+v", rep.Routes[0])
	}
	// Apply makes it once; applying again changes nothing.
	for i := 0; i < 2; i++ {
		res := Apply(ctx, p, r, nil)
		if len(res) != 1 || res[0].Outcome.Status != verbs.Done {
			t.Fatalf("apply %d: %+v", i+1, res)
		}
	}
	if f.posts != 1 {
		t.Fatalf("apply twice made %d objects, want 1", f.posts)
	}
	rep = Check(ctx, p, r)
	if !rep.Routes[0].OK || len(rep.Leftover) != 0 {
		t.Fatalf("check after apply: %+v, left over %v", rep.Routes[0], rep.Leftover)
	}
	if got := ReadLinks(p.Cfg); len(got) != 1 || got[0].Provider != "prov" {
		t.Fatalf("ledger: %+v", got)
	}

	// The provider leaves the home: the link is left over, reported by check, and only --prune takes it down.
	cat := &catalog.Catalog{}
	p.Nodes, p.Routes = p.Nodes[:1], nil
	rep = Check(ctx, p, r)
	if len(rep.Leftover) != 1 || !strings.Contains(rep.Leftover[0].Why, "prov is no longer in this home") {
		t.Fatalf("left over: %+v", rep.Leftover)
	}
	Apply(ctx, p, r, nil)
	if len(f.items) != 1 {
		t.Fatalf("apply without --prune took the link down")
	}
	res := Prune(ctx, p, r, cat, nil)
	if len(res) != 1 || res[0].Outcome.Status != verbs.Done || len(f.items) != 0 {
		t.Fatalf("prune: %+v, items %v", res, f.items)
	}
	if got := ReadLinks(p.Cfg); len(got) != 0 {
		t.Fatalf("ledger after prune: %+v", got)
	}
}

// A link made inside the provider (a *arr app on Prowlarr's list) is still there when the consumer leaves the home:
// removing Sonarr takes it off Prowlarr's list, instead of leaving Prowlarr an app that never answers.
func TestPruneInsideTheProvider(t *testing.T) {
	var mu sync.Mutex
	deleted := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v1/applications":
			json.NewEncoder(w).Encode([]map[string]any{{"id": 1, "name": "Radarr"}, {"id": 2, "name": "Sonarr"}})
		case r.Method == "DELETE":
			deleted += r.URL.Path
		}
	}))
	defer srv.Close()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default().WithPath(filepath.Join(t.TempDir(), "hemb.json"))
	cfg.Components = []config.Instance{{ID: "prowlarr", URL: srv.URL}} // Sonarr is out already
	if err := cfg.SetSecret("prowlarr", "login", "key"); err != nil {
		t.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err := writeLinks(cfg, []LinkRecord{{Consumer: "sonarr", Kind: "indexers", Protocol: "arr", Provider: "prowlarr",
		ProviderName: "Prowlarr", ProviderHost: host, ProviderPort: atoi(port)}}); err != nil {
		t.Fatal(err)
	}
	p := engine.Build(cfg, cat, sysinfo.Info{Arch: "amd64", RAMMB: 16000})
	res := Prune(context.Background(), p, verbs.New(nil, t.TempDir(), false), cat, nil)
	mu.Lock()
	defer mu.Unlock()
	if len(res) != 1 || res[0].Outcome.Status != verbs.Done || deleted != "/api/v1/applications/2" {
		t.Fatalf("%+v, deleted %q", res, deleted)
	}
	if got := ReadLinks(cfg); len(got) != 0 {
		t.Fatalf("ledger after prune: %+v", got)
	}
}
