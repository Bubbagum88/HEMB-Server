package migrate

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// fakePlex answers the two lists HEMB reads, the way Plex does with Accept: application/json.
func fakePlex(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Plex-Token") != "plex-key" {
			w.WriteHeader(401)
			return
		}
		loc := func(paths ...string) []any {
			var out []any
			for i, p := range paths {
				out = append(out, map[string]any{"id": i + 1, "path": p})
			}
			return out
		}
		switch r.URL.Path {
		case "/library/sections":
			json.NewEncoder(w).Encode(map[string]any{"MediaContainer": map[string]any{"size": 5, "Directory": []any{
				map[string]any{"title": "Movies", "type": "movie", "Location": loc("/data/media/movies")},
				map[string]any{"title": "TV Shows", "type": "show", "Location": loc("/data/media/tv")},
				map[string]any{"title": "Kids", "type": "movie", "Location": loc("/data/media/kids", "/data/media/kids-tv")},
				map[string]any{"title": "Family photos", "type": "photo", "Location": loc("/data/media/pictures")},
				map[string]any{"title": "Old disk", "type": "movie", "Location": loc("/mnt/old/films")},
			}}})
		case "/accounts":
			json.NewEncoder(w).Encode(map[string]any{"MediaContainer": map[string]any{"Account": []any{
				map[string]any{"id": 0, "name": ""},
				map[string]any{"id": 1, "name": "isaac"},
				map[string]any{"id": 2, "name": "Kid One"},
			}}})
		default:
			w.WriteHeader(404)
		}
	}))
}

// fakeJellyfin keeps libraries and users, and records what HEMB sent.
type fakeJellyfin struct {
	mu       sync.Mutex
	libs     []map[string]any
	users    []map[string]any
	scanning bool
	calls    []string
	bodies   []string
}

func (f *fakeJellyfin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.Contains(r.Header.Get("Authorization"), `Token="jf-key"`) {
		w.WriteHeader(401)
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	b, _ := json.Marshal(body)
	f.calls = append(f.calls, r.Method+" "+r.URL.RequestURI())
	f.bodies = append(f.bodies, string(b))
	switch {
	case r.Method == "GET" && r.URL.Path == "/Library/VirtualFolders":
		json.NewEncoder(w).Encode(f.libs)
	case r.Method == "POST" && r.URL.Path == "/Library/VirtualFolders":
		q := r.URL.Query()
		var locs []any
		for _, p := range q["paths"] {
			locs = append(locs, p)
		}
		f.libs = append(f.libs, map[string]any{"Name": q.Get("name"), "CollectionType": q.Get("collectionType"), "Locations": locs})
		w.WriteHeader(204)
	case r.Method == "GET" && r.URL.Path == "/Users":
		json.NewEncoder(w).Encode(f.users)
	case r.Method == "POST" && r.URL.Path == "/Users/New":
		f.users = append(f.users, map[string]any{"Name": body["Name"], "Id": "u" + strconv.Itoa(len(f.users))})
		json.NewEncoder(w).Encode(f.users[len(f.users)-1])
	case r.Method == "GET" && r.URL.Path == "/ScheduledTasks":
		state := "Idle"
		if f.scanning {
			state = "Running"
		}
		json.NewEncoder(w).Encode([]any{map[string]any{"Key": "RefreshLibrary", "State": state}, map[string]any{"Key": "CleanCache", "State": "Running"}})
	default:
		w.WriteHeader(404)
	}
}

func (f *fakeJellyfin) posts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, "POST") {
			out = append(out, c)
		}
	}
	return out
}

func testNode(t *testing.T, cat *catalog.Catalog, id, srvURL string) *engine.Node {
	t.Helper()
	c, ok := cat.Get(id)
	if !ok {
		t.Fatalf("%s not in the catalog", id)
	}
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srvURL, "http://"))
	n, _ := strconv.Atoi(port)
	c.Provides = append([]catalog.Endpoint(nil), c.Provides...)
	c.Provides[0].Port = n
	return &engine.Node{Instance: config.Instance{ID: id, Host: host}, Component: c, Host: host}
}

func setup(t *testing.T) (*engine.Plan, *catalog.Catalog, *fakeJellyfin) {
	t.Helper()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	plex := fakePlex(t)
	t.Cleanup(plex.Close)
	jf := &fakeJellyfin{
		libs: []map[string]any{
			{"Name": "Movies", "CollectionType": "movies", "Locations": []any{"/data/media/movies"}},
			{"Name": "Shows", "CollectionType": "tvshows", "Locations": []any{"/data/media/tv"}},
		},
		users: []map[string]any{{"Name": "admin"}},
	}
	jsrv := httptest.NewServer(jf)
	t.Cleanup(jsrv.Close)
	dir := t.TempDir()
	cfg := config.Default().WithPath(filepath.Join(dir, "hemb.json"))
	cfg.StackDir = filepath.Join(dir, "stacks")
	for id, key := range map[string]string{"plex": "plex-key", "jellyfin": "jf-key"} {
		if err := cfg.SetSecret(id, engine.LoginSecret, key); err != nil {
			t.Fatal(err)
		}
	}
	p := &engine.Plan{Cfg: cfg, Nodes: []*engine.Node{testNode(t, cat, "plex", plex.URL), testNode(t, cat, "jellyfin", jsrv.URL)}}
	return p, cat, jf
}

func TestPlanPlexToJellyfin(t *testing.T) {
	p, cat, jf := setup(t)
	r := verbs.New(nil, p.Cfg.StackDir, false)
	o := Options{Users: map[string]string{"isaac": "admin"}}
	m, err := Plan(context.Background(), p, cat, r, "plex", "jellyfin", o)
	if err != nil {
		t.Fatal(err)
	}
	if len(jf.posts()) != 0 {
		t.Fatalf("a plan must only read, got %v", jf.posts())
	}
	byName := map[string]Library{}
	for _, l := range m.Libraries {
		byName[l.Name] = l
	}
	if l := byName["Movies"]; l.Into != "Movies" {
		t.Errorf("Movies should already be there: %+v", l)
	}
	if l := byName["TV Shows"]; l.Into != "Shows" {
		t.Errorf("TV Shows has the same folder as Jellyfin's Shows, so it maps there instead of a second library: %+v", l)
	}
	if l := byName["Kids"]; l.Into != "" || l.Skip != "" || l.Type != "movies" || len(l.Paths) != 2 {
		t.Errorf("Kids should be added with both folders: %+v", l)
	}
	if l := byName["Family photos"]; l.Type != "photos" || l.Skip != "" {
		t.Errorf("a photo library is moved as photos: %+v", l)
	}
	users := map[string]User{}
	for _, u := range m.Users {
		users[u.Name] = u
	}
	if len(m.Users) != 2 {
		t.Errorf("Plex's account 0 is the server itself and is skipped: %+v", m.Users)
	}
	if users["isaac"].Into != "admin" || users["Kid One"].Into != "" {
		t.Errorf("users: %+v", m.Users)
	}
	if m.Tool == nil || m.Tool.ID != "jellyplex-watched" {
		t.Errorf("watch history goes through JellyPlex-Watched: %+v", m.Tool)
	}
}

func TestRunPlexToJellyfin(t *testing.T) {
	p, cat, jf := setup(t)
	r := verbs.New(nil, p.Cfg.StackDir, false)
	o := Options{Users: map[string]string{"isaac": "admin"}, Paths: []PathMap{{From: "/mnt/old", To: "/data/media/old"}}}
	var dockerArgs, dockerEnv []string
	orig := Docker
	defer func() { Docker = orig }()
	Docker = func(ctx context.Context, args, env []string) ([]byte, error) {
		dockerArgs, dockerEnv = args, env
		return []byte("Starting\nSyncing\nDone"), nil
	}

	m, err := Plan(context.Background(), p, cat, r, "plex", "jellyfin", o)
	if err != nil {
		t.Fatal(err)
	}
	// dry run first: nothing is sent
	r.DryRun = true
	for _, res := range m.Run(context.Background(), p, r, p.Cfg.SetSecret, o, nil) {
		if res.Outcome.Status != verbs.Planned && res.Outcome.Status != verbs.Done {
			t.Errorf("dry run: %s: %+v", res.Label, res.Outcome)
		}
	}
	if len(jf.posts()) != 0 || dockerArgs != nil {
		t.Fatalf("a dry run changes nothing: %v %v", jf.posts(), dockerArgs)
	}
	if _, ok := p.Cfg.Secret("jellyfin", UserSecret("Kid One")); ok {
		t.Fatal("a dry run makes no password")
	}

	r.DryRun = false
	results := m.Run(context.Background(), p, r, p.Cfg.SetSecret, o, nil)
	posts := jf.posts()
	want := []string{
		"POST /Library/VirtualFolders?name=Kids&collectionType=movies&paths=%2Fdata%2Fmedia%2Fkids&paths=%2Fdata%2Fmedia%2Fkids-tv&refreshLibrary=true",
		"POST /Library/VirtualFolders?name=Family+photos&collectionType=homevideos&paths=%2Fdata%2Fmedia%2Fpictures&refreshLibrary=true",
		"POST /Library/VirtualFolders?name=Old+disk&collectionType=movies&paths=%2Fdata%2Fmedia%2Fold%2Ffilms&refreshLibrary=true",
		"POST /Users/New",
	}
	if strings.Join(posts, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(posts, "\n"), strings.Join(want, "\n"))
	}
	pw, ok := p.Cfg.Secret("jellyfin", "user-kid-one")
	if !ok || len(pw) < 20 {
		t.Fatalf("Kid One's password should be kept beside the config, got %q", pw)
	}
	found := false
	for _, b := range jf.bodies {
		found = found || strings.Contains(b, pw) && strings.Contains(b, `"Name":"Kid One"`)
	}
	if !found {
		t.Errorf("the new user is made with that password: %v", jf.bodies)
	}
	last := results[len(results)-1]
	if last.Kind != "watched" || last.Outcome.Status != verbs.Manual || !last.Outcome.Waits {
		t.Errorf("new libraries are still being scanned, so watch history waits: %+v", last)
	}
	if dockerArgs != nil {
		t.Fatal("the tool must not run while the new libraries are scanned")
	}

	// the same move again: everything is there, so only the watch history runs
	m, err = Plan(context.Background(), p, cat, r, "plex", "jellyfin", o)
	if err != nil {
		t.Fatal(err)
	}
	jf.scanning = true
	results = m.Run(context.Background(), p, r, p.Cfg.SetSecret, o, nil)
	if last := results[len(results)-1]; last.Outcome.Status != verbs.Manual || !strings.Contains(last.Outcome.Text, "scan") {
		t.Errorf("Jellyfin still scanning: wait: %+v", last)
	}
	jf.scanning = false
	results = m.Run(context.Background(), p, r, p.Cfg.SetSecret, o, nil)
	for _, res := range results {
		if res.Outcome.Status != verbs.Done {
			t.Errorf("second run: %s: %+v", res.Label, res.Outcome)
		}
	}
	if n := len(jf.posts()); n != len(want) {
		t.Errorf("the second run must add nothing, got %v", jf.posts()[len(want):])
	}
	if pw2, _ := p.Cfg.Secret("jellyfin", "user-kid-one"); pw2 != pw {
		t.Error("a password is made once")
	}

	// the tool: keys only in the environment, config with the mappings and no key
	args := strings.Join(dockerArgs, " ")
	if strings.Contains(args, "plex-key") || strings.Contains(args, "jf-key") {
		t.Fatalf("keys on the command line: %s", args)
	}
	if !strings.Contains(args, "luigi311/jellyplex-watched:9.0") || !strings.Contains(args, ":/app/config:ro") || !strings.Contains(args, "-e JPW_SERVER_TOKENS") {
		t.Errorf("docker args: %s", args)
	}
	if len(dockerEnv) != 1 || dockerEnv[0] != `JPW_SERVER_TOKENS={"source":"plex-key","target":"jf-key"}` {
		t.Errorf("env: %v", dockerEnv)
	}
	conf, err := os.ReadFile(filepath.Join(p.Cfg.StackDir, "migrate", "plex-to-jellyfin", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	c := string(conf)
	if strings.Contains(c, "plex-key") || strings.Contains(c, "jf-key") {
		t.Fatal("a key in the tool's config file")
	}
	for _, s := range []string{"\nplex:\n  - name: source\n    baseurl: http://127.0.0.1:", "\njellyfin:\n  - name: target",
		"dryrun: false", `library: "TV Shows"`, `canonical: "Shows"`, `username: "isaac"`, `canonical: "admin"`} {
		if !strings.Contains(c, s) {
			t.Errorf("config.yaml lacks %q:\n%s", s, c)
		}
	}
	if strings.Contains(c, `library: "Movies"`) {
		t.Errorf("same-named libraries need no mapping:\n%s", c)
	}
}

func TestOnlyAndErrors(t *testing.T) {
	p, cat, _ := setup(t)
	r := verbs.New(nil, p.Cfg.StackDir, false)
	m, err := Plan(context.Background(), p, cat, r, "plex", "jellyfin", Options{Only: map[string]bool{"users": true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Libraries) != 0 || m.Tool != nil || len(m.Users) != 2 {
		t.Errorf("--only users: %+v", m)
	}
	if _, err := Plan(context.Background(), p, cat, r, "plex", "plex", Options{}); err == nil {
		t.Error("a move to itself is refused")
	}
	if _, err := Plan(context.Background(), p, cat, r, "plex", "emby", Options{}); err == nil || !strings.Contains(err.Error(), "hemb add emby") {
		t.Errorf("a program not in the home: %v", err)
	}
	if _, err := Plan(context.Background(), p, cat, r, "jellyfin", "plex", Options{}); err != nil {
		t.Errorf("Jellyfin to Plex plans (Plex can't take libraries yet, which the notes say): %v", err)
	}
}

func TestHelpers(t *testing.T) {
	maps := []PathMap{{From: "D:\\Media", To: "/data/media"}, {From: "/mnt/old/", To: "/data/media/"}}
	for in, want := range map[string]string{
		"D:\\Media\\Movies": "/data/media/Movies",
		"/mnt/old/films":    "/data/media/films",
		"/mnt/oldish":       "/mnt/oldish",
		"/data/media/tv":    "/data/media/tv",
	} {
		if got := mapPath(in, maps); got != want {
			t.Errorf("mapPath(%q) = %q, want %q", in, got, want)
		}
	}
	if !overlaps([]string{"/data/media/tv/kids"}, []string{"/data/media/tv"}) || overlaps([]string{"/data/media/tv2"}, []string{"/data/media/tv"}) {
		t.Error("overlaps")
	}
	obj := map[string]any{"Location": []any{map[string]any{"path": "/a"}, map[string]any{"path": "/b"}}, "Locations": []any{"/c"}, "id": 0.0}
	if got := strings.Join(values(obj, "Location.path"), ","); got != "/a,/b" {
		t.Errorf("values Location.path = %q", got)
	}
	if got := strings.Join(values(obj, "Locations"), ","); got != "/c" {
		t.Errorf("values Locations = %q", got)
	}
	if got := values(obj, "id"); len(got) != 1 || got[0] != "0" {
		t.Errorf("values id = %v", got)
	}
	if UserSecret("Kid One") != "user-kid-one" || UserSecret("ü") == "user-" {
		t.Error("UserSecret")
	}
	if _, err := ParsePathMap("/a"); err == nil {
		t.Error("ParsePathMap needs old=new")
	}
	if got := redact("token abc in log", map[string]string{"x": "abc"}); strings.Contains(got, "abc") {
		t.Error("redact")
	}
}
