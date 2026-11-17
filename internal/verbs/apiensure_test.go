package verbs

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/engine"
)

// fakeArr is a small stand-in for an *arr app's download-client API: a list, a schema, a test call, and create,
// update and delete. Passwords come back masked, as the real API does.
type fakeArr struct {
	mu       sync.Mutex
	items    []map[string]any
	next     int
	calls    []string
	testFail string
	key      string
}

func (f *fakeArr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	if r.Header.Get("X-Api-Key") != f.key {
		w.WriteHeader(401)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var obj map[string]any
	_ = json.Unmarshal(body, &obj)
	mask := func(o map[string]any) map[string]any {
		b, _ := json.Marshal(o)
		var c map[string]any
		_ = json.Unmarshal(b, &c)
		for _, fl := range c["fields"].([]any) {
			if m := fl.(map[string]any); m["name"] == "password" && m["value"] != "" {
				m["value"] = "********"
			}
		}
		return c
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/v3/downloadclient":
		out := []map[string]any{}
		for _, it := range f.items {
			out = append(out, mask(it))
		}
		json.NewEncoder(w).Encode(out)
	case r.Method == "GET" && r.URL.Path == "/api/v3/downloadclient/schema":
		json.NewEncoder(w).Encode([]map[string]any{
			{"implementation": "Transmission", "name": "", "enable": true, "fields": []any{map[string]any{"name": "host", "value": "localhost"}}},
			{"implementation": "QBittorrent", "name": "", "enable": true, "priority": 1, "fields": []any{
				map[string]any{"name": "host", "value": "localhost"}, map[string]any{"name": "port", "value": 8080},
				map[string]any{"name": "username", "value": ""}, map[string]any{"name": "password", "value": ""},
				map[string]any{"name": "tvCategory", "value": "tv-sonarr"}}},
		})
	case r.Method == "POST" && r.URL.Path == "/api/v3/downloadclient/test":
		if f.testFail != "" {
			w.WriteHeader(400)
			json.NewEncoder(w).Encode([]map[string]any{{"propertyName": "Host", "errorMessage": f.testFail}})
			return
		}
		w.WriteHeader(200)
	case r.Method == "POST" && r.URL.Path == "/api/v3/downloadclient":
		f.next++
		obj["id"] = float64(f.next)
		f.items = append(f.items, obj)
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(obj)
	case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/api/v3/downloadclient/"):
		for i, it := range f.items {
			if strconv.Itoa(int(it["id"].(float64))) == strings.TrimPrefix(r.URL.Path, "/api/v3/downloadclient/") {
				// a masked password means "keep the one you have", as in the real API
				for _, fl := range obj["fields"].([]any) {
					if m := fl.(map[string]any); m["name"] == "password" && m["value"] == "********" {
						old, _ := getField(it, "password")
						m["value"] = old
					}
				}
				f.items[i] = obj
			}
		}
		w.WriteHeader(202)
	case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/api/v3/downloadclient/"):
		var keep []map[string]any
		for _, it := range f.items {
			if strconv.Itoa(int(it["id"].(float64))) != strings.TrimPrefix(r.URL.Path, "/api/v3/downloadclient/") {
				keep = append(keep, it)
			}
		}
		f.items = keep
		w.WriteHeader(200)
	default:
		w.WriteHeader(404)
	}
}

func (f *fakeArr) writes() int {
	n := 0
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "GET") && !strings.HasSuffix(c, "/test") {
			n++
		}
	}
	return n
}

var arrStep = catalog.Step{Verb: "api-ensure", Collection: "/downloadclient", Match: map[string]string{"name": "{provider.name} (HEMB)"},
	Schema: "/downloadclient/schema", Pick: map[string]string{"implementation": "QBittorrent"},
	Data: map[string]string{"host": "{provider.host}", "port": "{provider.port}", "username": "admin",
		"password": "{secret:provider.webui_password}", "tvCategory": "tv"},
	Test: "/downloadclient/test", URL: "http://{host}:{port}/", Text: "In Sonarr: Settings > Download Clients > + > qBittorrent"}

func arrVars(t *testing.T, srv *httptest.Server, withKey bool) map[string]string {
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	v := map[string]string{"host": host, "port": port, "scheme": "http", "base_path": "",
		"login.header": "X-Api-Key", "login.base": "/api/v3",
		"provider.name": "qBittorrent", "provider.host": "10.0.0.5", "provider.port": "8080",
		engine.SecretKey("secret:provider.webui_password"): "s3cret-pw"}
	if withKey {
		v[engine.SecretKey("login.key")] = "k123"
	}
	return v
}

func TestAPIEnsure(t *testing.T) {
	f := &fakeArr{key: "k123"}
	srv := httptest.NewServer(f)
	defer srv.Close()
	r := &Runner{}
	c := catalog.Component{ID: "sonarr", Name: "Sonarr"}
	vars := arrVars(t, srv, true)
	ctx := context.Background()

	if o := r.Verify(ctx, c, arrStep, vars); o.Status != Failed || !strings.Contains(o.Detail, "has no name qBittorrent (HEMB)") {
		t.Fatalf("check before: %+v", o)
	}
	if o := r.Run(ctx, c, arrStep, vars); o.Status != Done || !strings.Contains(o.Detail, "added") {
		t.Fatalf("create: %+v", o)
	}
	it := f.items[0]
	if it["implementation"] != "QBittorrent" || it["priority"] != float64(1) {
		t.Errorf("not built from the schema: %v", it)
	}
	for k, want := range map[string]any{"host": "10.0.0.5", "port": float64(8080), "password": "s3cret-pw", "tvCategory": "tv"} {
		if got, _ := getField(it, k); got != want {
			t.Errorf("field %s = %#v, want %#v (a port stays a number)", k, got, want)
		}
	}

	// Run again: already right, nothing written, the program's own test still runs.
	before := f.writes()
	if o := r.Run(ctx, c, arrStep, vars); o.Status != Done || !strings.Contains(o.Detail, "already has") {
		t.Fatalf("second run: %+v", o)
	}
	if f.writes() != before {
		t.Errorf("second run wrote something: %v", f.calls)
	}
	if o := r.Verify(ctx, c, arrStep, vars); o.Status != Done {
		t.Fatalf("check after: %+v", o)
	}

	// The provider moved: the check says what differs, the run updates it in place and keeps the password.
	vars["provider.port"] = "8081"
	if o := r.Verify(ctx, c, arrStep, vars); o.Status != Failed || !strings.Contains(o.Detail, `port is "8080", not "8081"`) {
		t.Fatalf("check after move: %+v", o)
	}
	if o := r.Run(ctx, c, arrStep, vars); o.Status != Done || !strings.Contains(o.Detail, "updated") {
		t.Fatalf("update: %+v", o)
	}
	if len(f.items) != 1 {
		t.Fatalf("update made a second object: %v", f.items)
	}
	if got, _ := getField(f.items[0], "port"); got != float64(8081) {
		t.Errorf("port after update: %v", got)
	}

	// The program's own test fails: its message comes back, and no password is shown anywhere.
	f.testFail = "Unable to connect to qBittorrent"
	o := r.Verify(ctx, c, arrStep, vars)
	if o.Status != Failed || !strings.Contains(o.Detail, "Unable to connect to qBittorrent") {
		t.Fatalf("failing test: %+v", o)
	}
	if strings.Contains(o.Detail, "s3cret") {
		t.Fatalf("password in the outcome: %s", o.Detail)
	}
	f.testFail = ""

	// Undo: absent removes it, and running it again is fine.
	undo := arrStep
	undo.Absent = true
	if o := r.Run(ctx, c, undo, vars); o.Status != Done || !strings.Contains(o.Detail, "removed") || len(f.items) != 0 {
		t.Fatalf("undo: %+v, items %v", o, f.items)
	}
	if o := r.Run(ctx, c, undo, vars); o.Status != Done || !strings.Contains(o.Detail, "nothing to remove") {
		t.Fatalf("undo again: %+v", o)
	}
}

// Without an API key the step is the manual instructions it carries, and check says it can't look.
func TestAPIEnsureNoKey(t *testing.T) {
	f := &fakeArr{key: "k123"}
	srv := httptest.NewServer(f)
	defer srv.Close()
	r := &Runner{}
	c := catalog.Component{ID: "sonarr", Name: "Sonarr"}
	vars := arrVars(t, srv, false)
	o := r.Run(context.Background(), c, arrStep, vars)
	if o.Status != Manual || o.Text != arrStep.Text || !strings.HasPrefix(o.URL, srv.URL) {
		t.Fatalf("no key: %+v", o)
	}
	if o := r.Verify(context.Background(), c, arrStep, vars); o.Status != Manual || !strings.HasPrefix(o.Detail, "can't check") {
		t.Fatalf("check with no key: %+v", o)
	}
	if len(f.calls) != 0 {
		t.Fatalf("called the API without a key: %v", f.calls)
	}
	r.DryRun = true
	if o := r.Run(context.Background(), c, arrStep, arrVars(t, srv, true)); o.Status != Planned || !strings.Contains(o.Detail, "make sure Sonarr has name qBittorrent (HEMB)") {
		t.Fatalf("dry run: %+v", o)
	}
}

// Plain objects (no schema) are built from the body plus match and data, and created where the step says.
func TestAPIEnsurePlainBody(t *testing.T) {
	var created string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET":
			w.Write([]byte(`[{"Name": "Shows", "Locations": ["/data/media/tv"]}]`))
		case r.Method == "POST":
			created = r.URL.RequestURI()
			w.WriteHeader(204)
		}
	}))
	defer srv.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	vars := map[string]string{"host": host, "port": port, "login.header": "Authorization", "login.format": `MediaBrowser Token="{key}"`,
		engine.SecretKey("login.key"): "jf"}
	s := catalog.Step{Verb: "api-ensure", Collection: "/Library/VirtualFolders", Match: map[string]string{"Name": "Movies"},
		Create: "/Library/VirtualFolders?name=Movies&collectionType=movies&paths=%2Fdata%2Fmedia%2Fmovies", Body: `{"LibraryOptions": {}}`}
	o := (&Runner{}).Run(context.Background(), catalog.Component{Name: "Jellyfin"}, s, vars)
	if o.Status != Done || !strings.Contains(created, "collectionType=movies") {
		t.Fatalf("plain create: %+v, %s", o, created)
	}
}

// A {secret:...} HEMB doesn't have (Readarr's key before hemb login) turns the step into its manual instructions
// instead of creating an object that can't work.
func TestAPIEnsureMissingSecret(t *testing.T) {
	f := &fakeArr{key: "k123"}
	srv := httptest.NewServer(f)
	defer srv.Close()
	s := arrStep
	s.Data = map[string]string{"apiKey": "{secret:consumer.login}"}
	o := (&Runner{}).Run(context.Background(), catalog.Component{ID: "readarr", Name: "Readarr"}, s, arrVars(t, srv, true))
	if o.Status != Manual || !strings.Contains(o.Detail, "Readarr's API key (hemb login readarr)") || o.Text != s.Text {
		t.Fatalf("missing secret: %+v", o)
	}
	if f.writes() != 0 {
		t.Fatalf("wrote with a missing secret: %v", f.calls)
	}
}
