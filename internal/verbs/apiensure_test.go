package verbs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/ha"
)

// fakeArr is a small stand-in for an *arr app's download-client API: a list, a schema, a test call, and create,
// update and delete. Passwords come back masked, as the real API does.
type fakeArr struct {
	mu       sync.Mutex
	items    []map[string]any
	next     int
	calls    []string
	testFail string
	failOnce bool // the test call fails with testFail only the first time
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
			if f.failOnce {
				f.testFail = ""
			}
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
	testAgain = time.Millisecond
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
	// Failing only the first time isn't broken (Sonarr's first call to a Deluge that has started again since).
	f.failOnce = true
	if o := r.Verify(ctx, c, arrStep, vars); o.Status != Done {
		t.Fatalf("test that fails once: %+v", o)
	}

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

// fakeJellyfin: the startup wizard (open until complete), sign-in by name, and API keys in {"Items": [...]}.
type fakeJellyfin struct {
	mu       sync.Mutex
	complete bool
	user     string
	pw       string
	keys     []map[string]any
	calls    []string
}

func (f *fakeJellyfin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	auth := r.Header.Get("Authorization")
	admin := strings.Contains(auth, `Token="session-token"`) || (len(f.keys) > 0 && strings.Contains(auth, `Token="`+f.keys[0]["AccessToken"].(string)+`"`))
	switch {
	case r.URL.Path == "/System/Info/Public":
		json.NewEncoder(w).Encode(map[string]any{"ServerName": "x", "StartupWizardCompleted": f.complete})
	case strings.HasPrefix(r.URL.Path, "/Startup/"):
		if f.complete {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/Startup/User":
			if r.Method == "POST" {
				f.user, f.pw = body["Name"].(string), body["Password"].(string)
			}
		case "/Startup/Complete":
			f.complete = true
		}
		w.WriteHeader(204)
	case r.URL.Path == "/Users/AuthenticateByName":
		if !strings.Contains(auth, `Client="HEMB"`) || body["Username"] != f.user || body["Pw"] != f.pw || f.pw == "" {
			w.WriteHeader(401)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"AccessToken": "session-token"})
	case r.URL.Path == "/Auth/Keys" && admin:
		if r.Method == "POST" {
			f.keys = append(f.keys, map[string]any{"AppName": r.URL.Query().Get("app"), "AccessToken": "api-key-1"})
			w.WriteHeader(204)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"Items": f.keys, "TotalRecordCount": len(f.keys)})
	default:
		w.WriteHeader(401)
	}
}

// Jellyfin's first run end to end, from the steps in its manifest: the wizard is done once, then HEMB signs in
// as the admin it made, makes an API key, keeps it, and the next run uses the key and changes nothing.
func TestJellyfinFirstRun(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	jf, _ := cat.Get("jellyfin")
	f := &fakeJellyfin{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	saved := map[string]string{}
	r := &Runner{SaveSecret: func(c, name, v string) error { saved[c+"."+name] = v; return nil }}
	newVars := func() map[string]string {
		v := map[string]string{"host": host, "port": port, "scheme": "http", "admin_user": "admin",
			engine.SecretKey("secret:consumer.admin_password"): "pw-123",
			"login.header": jf.Login.Header, "login.format": jf.Login.Format,
			"login.session.path": jf.Login.Session.Path, "login.session.body": jf.Login.Session.Body,
			"login.session.header": jf.Login.Session.Header, "login.session.token": jf.Login.Session.Token}
		if k, ok := saved["jellyfin.login"]; ok {
			v[engine.SecretKey("login.key")] = k
		}
		return v
	}
	run := func(vars map[string]string) {
		for _, s := range jf.Install {
			if s.Verb != "http" && !(s.Verb == "api-ensure" && s.Collection == "/Auth/Keys") {
				continue // compose, folders and libraries are tested elsewhere
			}
			s.URL = strings.ReplaceAll(s.URL, ":8096", ":"+port)
			if s.Unless != nil {
				u := *s.Unless
				u.URL = strings.ReplaceAll(u.URL, ":8096", ":"+port)
				s.Unless = &u
			}
			if o := r.Run(context.Background(), jf, s, vars); o.Status != Done {
				t.Fatalf("%s %s: %+v", s.Verb, s.URL+s.Collection, o)
			}
		}
	}
	run(newVars())
	if !f.complete || f.user != "admin" || f.pw != "pw-123" {
		t.Fatalf("wizard: complete %v, user %q", f.complete, f.user)
	}
	if saved["jellyfin.login"] != "api-key-1" || len(f.keys) != 1 {
		t.Fatalf("API key: saved %v, keys %v", saved, f.keys)
	}
	f.calls = nil
	run(newVars())
	for _, c := range f.calls {
		if strings.HasPrefix(c, "POST") {
			t.Fatalf("second run changed something: %v", f.calls)
		}
	}
	if len(f.keys) != 1 {
		t.Fatalf("second run made another key: %v", f.keys)
	}
}

// An http step's body gets {secret:...} values; one HEMB doesn't have makes it a manual step, and nothing is sent.
func TestHTTPSecrets(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
	}))
	defer srv.Close()
	s := catalog.Step{Verb: "http", Method: "POST", URL: srv.URL, Body: `{"pw": "{secret:consumer.pw}"}`, Text: "set it by hand"}
	r := &Runner{}
	if o := r.Run(context.Background(), catalog.Component{}, s, map[string]string{}); o.Status != Manual || got != "" {
		t.Fatalf("missing secret: %+v, sent %q", o, got)
	}
	o := r.Run(context.Background(), catalog.Component{}, s, map[string]string{engine.SecretKey("secret:consumer.pw"): "p"})
	if o.Status != Done || got != `{"pw": "p"}` || strings.Contains(o.Detail, `"p"`) {
		t.Fatalf("with secret: %+v, sent %q", o, got)
	}
}

// Without a Home Assistant token the integration becomes instructions, which say where a password is kept and
// never show it.
func TestHAIntegrationHidesSecrets(t *testing.T) {
	s := catalog.Step{Verb: "ha-integration", Domain: "jellyfin", Data: map[string]string{"url": "http://{provider.host}:8096", "password": "{secret:provider.admin_password}"}}
	vars := map[string]string{"provider.host": "10.0.0.5", "provider.id": "jellyfin", "ha_url": "http://ha:8123",
		engine.SecretKey("secret:provider.admin_password"): "pw-123"}
	o := (&Runner{HA: ha.New("http://ha:8123", "")}).Run(context.Background(), catalog.Component{}, s, vars)
	if o.Status != Manual || strings.Contains(o.Text, "pw-123") || !strings.Contains(o.Text, "secrets/jellyfin.admin_password") {
		t.Fatalf("instructions: %+v", o)
	}
}

// fakeMealie answers like Mealie: a form sign-in with its first-start account, tokens listed in /api/users/self
// without their value, and a new token's value only in the create answer.
type fakeMealie struct {
	tokens  []string
	signins int
	calls   []string
}

func (f *fakeMealie) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	auth := r.Header.Get("Authorization")
	switch {
	case r.Method == "POST" && r.URL.Path == "/api/auth/token":
		if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.FormValue("username") != "changeme@example.com" || r.FormValue("password") != "MyPassword" {
			w.WriteHeader(401)
			return
		}
		f.signins++
		fmt.Fprint(w, `{"access_token": "session-1", "token_type": "bearer"}`)
	case auth != "Bearer session-1" && auth != "Bearer long-1":
		w.WriteHeader(401)
	case r.Method == "GET" && r.URL.Path == "/api/users/self":
		var list []string
		for i, n := range f.tokens {
			list = append(list, fmt.Sprintf(`{"name": %q, "id": %d}`, n, i+1))
		}
		fmt.Fprintf(w, `{"email": "changeme@example.com", "tokens": [%s]}`, strings.Join(list, ","))
	case r.Method == "POST" && r.URL.Path == "/api/users/api-tokens":
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.tokens = append(f.tokens, in["name"].(string))
		w.WriteHeader(201)
		fmt.Fprint(w, `{"name": "HEMB", "id": 1, "token": "long-1"}`)
	default:
		w.WriteHeader(404)
	}
}

func TestMealieFirstRun(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	m, _ := cat.Get("mealie")
	f := &fakeMealie{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	saved := map[string]string{}
	r := &Runner{SaveSecret: func(c, name, v string) error { saved[c+"."+name] = v; return nil }}
	var step catalog.Step
	for _, s := range m.Install {
		if s.Verb == "api-ensure" {
			step = s
		}
	}
	newVars := func() map[string]string {
		v := map[string]string{"host": host, "port": port, "scheme": "http",
			"login.header": m.Login.Header, "login.format": m.Login.Format, "login.base": m.Login.Base,
			"login.session.path": m.Login.Session.Path, "login.session.body": m.Login.Session.Body, "login.session.token": m.Login.Session.Token}
		if k, ok := saved["mealie.login"]; ok {
			v[engine.SecretKey("login.key")] = k
		}
		return v
	}
	if o := r.Run(context.Background(), m, step, newVars()); o.Status != Done {
		t.Fatalf("first run: %+v (calls %v)", o, f.calls)
	}
	if saved["mealie.login"] != "long-1" || len(f.tokens) != 1 || f.signins != 1 {
		t.Fatalf("token: saved %v, tokens %v, sign-ins %d", saved, f.tokens, f.signins)
	}
	// Again: HEMB uses its token, doesn't sign in, and makes nothing.
	f.calls = nil
	if o := r.Run(context.Background(), m, step, newVars()); o.Status != Done || f.signins != 1 || len(f.tokens) != 1 {
		t.Fatalf("second run: %+v, calls %v", o, f.calls)
	}
	// The token is in Mealie but HEMB lost its value: Mealie won't show it again, so the person makes a new one.
	delete(saved, "mealie.login")
	if o := r.Run(context.Background(), m, step, newVars()); o.Status != Manual || !strings.Contains(o.Text, "hemb login mealie") {
		t.Fatalf("lost token: %+v", o)
	}
	if strings.Contains(fmt.Sprint(f.calls), "long-1") {
		t.Fatal("token in a URL")
	}
}

// A form sign-in body is filled value by value and encoded, so a password can hold & and =.
func TestSessionBodyForm(t *testing.T) {
	fill := func(v string) string { return strings.ReplaceAll(v, "{pw}", "a&b=c") }
	body, ct := sessionBody("username=me&password={pw}", fill)
	if ct != "application/x-www-form-urlencoded" || body != "password=a%26b%3Dc&username=me" {
		t.Fatalf("form: %q %q", body, ct)
	}
	body, ct = sessionBody(`{"Pw": "{pw}"}`, fill)
	if ct != "application/json" || body != `{"Pw": "a&b=c"}` {
		t.Fatalf("json: %q %q", body, ct)
	}
}

// fakeImmich answers like Immich: sign-up only until there's an admin, session tokens in x-immich-session-token,
// API keys in x-api-key, and a new key's secret only in the create answer.
type fakeImmich struct {
	admin, pw string
	keys      []string
	calls     []string
}

func (f *fakeImmich) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	var in map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&in)
	}
	signedIn := r.Header.Get("x-immich-session-token") == "session-1" || r.Header.Get("x-api-key") == "key-1"
	switch {
	case r.URL.Path == "/api/server/config":
		fmt.Fprintf(w, `{"isInitialized": %v}`, f.admin != "")
	case r.Method == "POST" && r.URL.Path == "/api/auth/admin-sign-up":
		if f.admin != "" {
			w.WriteHeader(400)
			return
		}
		f.admin, f.pw = in["email"].(string), in["password"].(string)
		w.WriteHeader(201)
	case r.Method == "POST" && r.URL.Path == "/api/auth/login":
		if f.admin == "" || in["email"] != f.admin || in["password"] != f.pw {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, `{"accessToken": "session-1"}`)
	case !signedIn:
		w.WriteHeader(401)
	case r.Method == "GET" && r.URL.Path == "/api/api-keys":
		var list []string
		for i, n := range f.keys {
			list = append(list, fmt.Sprintf(`{"id": "k%d", "name": %q, "permissions": ["all"]}`, i, n))
		}
		fmt.Fprintf(w, "[%s]", strings.Join(list, ","))
	case r.Method == "POST" && r.URL.Path == "/api/api-keys":
		if p, _ := in["permissions"].([]any); len(p) != 1 || p[0] != "all" {
			w.WriteHeader(400)
			return
		}
		f.keys = append(f.keys, in["name"].(string))
		w.WriteHeader(201)
		fmt.Fprint(w, `{"id": "k0", "name": "HEMB", "secret": "key-1", "apiKey": {"id": "k0", "name": "HEMB"}}`)
	default:
		w.WriteHeader(404)
	}
}

func TestImmichFirstRun(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	im, _ := cat.Get("immich")
	f := &fakeImmich{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	saved := map[string]string{}
	r := &Runner{SaveSecret: func(c, name, v string) error { saved[c+"."+name] = v; return nil }}
	newVars := func() map[string]string {
		l := im.Login
		v := map[string]string{"host": host, "port": port, "scheme": "http", "admin_email": "admin@example.com",
			engine.SecretKey("secret:consumer.admin_password"): "pw-123",
			"login.header": l.Header, "login.base": l.Base, "login.session.path": l.Session.Path, "login.session.body": l.Session.Body,
			"login.session.token": l.Session.Token, "login.session.token_header": l.Session.TokenHeader}
		if k, ok := saved["immich.login"]; ok {
			v[engine.SecretKey("login.key")] = k
		}
		return v
	}
	run := func() {
		for _, s := range im.Install {
			if s.Verb != "http" && s.Verb != "api-ensure" {
				continue
			}
			if o := r.Run(context.Background(), im, s, newVars()); o.Status != Done {
				t.Fatalf("%s %s: %+v (calls %v)", s.Verb, s.URL+s.Collection, o, f.calls)
			}
		}
	}
	run()
	if f.admin != "admin@example.com" || f.pw != "pw-123" || saved["immich.login"] != "key-1" || len(f.keys) != 1 {
		t.Fatalf("first run: admin %q, saved %v, keys %v", f.admin, saved, f.keys)
	}
	f.calls = nil
	run()
	for _, c := range f.calls {
		if strings.HasPrefix(c, "POST") {
			t.Fatalf("second run changed something or signed in: %v", f.calls)
		}
	}
}

// An MQTT check signs in with the broker's own login: its options when checking itself, the provider's when
// checking a link to it.
func TestMQTTTargetLogin(t *testing.T) {
	r := &Runner{}
	vars := map[string]string{"host": "h", "port": "1883", "mqtt_user": "hemb", engine.SecretKey("secret:consumer.mqtt_password"): "pw",
		"provider.host": "b", "provider.port": "1883", "provider.opt.mqtt_user": "hemb2", engine.SecretKey("secret:provider.mqtt_password"): "pw2"}
	if tg := r.Target(catalog.Step{Probe: "mqtt"}, vars); tg.User != "hemb" || tg.Password != "pw" {
		t.Errorf("own login: %+v", tg)
	}
	if tg := r.Target(engine.ProbeFor(catalog.Endpoint{Protocol: "mqtt", Port: 1883}), vars); tg.User != "hemb2" || tg.Password != "pw2" {
		t.Errorf("provider login: %+v", tg)
	}
}

// fakeMusicAssistant answers Music Assistant's first-admin call (409 once an admin exists) and its sign-in.
type fakeMusicAssistant struct {
	admin, pw string
	logins    int
}

func (f *fakeMusicAssistant) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	json.NewDecoder(r.Body).Decode(&body)
	switch r.URL.Path {
	case "/setup":
		if f.admin != "" {
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "Setup already completed"})
			return
		}
		f.admin, f.pw = body["username"].(string), body["password"].(string)
		json.NewEncoder(w).Encode(map[string]any{"success": true, "token": "setup-token"})
	case "/auth/login":
		creds, _ := body["credentials"].(map[string]any)
		if body["provider_id"] != "builtin" || creds["username"] != f.admin || creds["password"] != f.pw {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.logins++
		json.NewEncoder(w).Encode(map[string]any{"success": true, "token": "session-token"})
	default:
		http.NotFound(w, r)
	}
}

// Music Assistant's first run makes HEMB's admin once (a second run is told 409: already done), and every step
// of one run signs in with that admin only once.
func TestMusicAssistantFirstRun(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	ma, _ := cat.Get("music-assistant")
	f := &fakeMusicAssistant{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	l := ma.Login
	vars := func() map[string]string {
		return map[string]string{"host": host, "port": port, "scheme": "http", "admin_user": "admin",
			engine.SecretKey("secret:consumer.admin_password"): "pw-12345678",
			"login.header": l.Header, "login.format": l.Format, "login.session.path": l.Session.Path,
			"login.session.body": l.Session.Body, "login.session.token": l.Session.Token}
	}
	r := &Runner{}
	for run := 0; run < 2; run++ {
		for _, s := range ma.Install {
			if s.Verb != "http" {
				continue
			}
			if o := r.Run(context.Background(), ma, s, vars()); o.Status != Done {
				t.Fatalf("run %d: %+v", run, o)
			}
		}
	}
	if f.admin != "admin" || f.pw != "pw-12345678" {
		t.Fatalf("admin %q / %q", f.admin, f.pw)
	}
	for i := 0; i < 3; i++ {
		tg, ok := r.apiTarget(context.Background(), ma, catalog.Step{}, vars(), false)
		if !ok || tg.header != "Authorization" || tg.value != "Bearer session-token" {
			t.Fatalf("sign-in: %+v %v", tg, ok)
		}
	}
	if f.logins != 1 {
		t.Fatalf("signed in %d times in one run, want 1", f.logins)
	}
}

// fakeMAProviders is Music Assistant's command API (POST /api) for providers: a list, a setup flow with one form,
// and remove.
type fakeMAProviders struct {
	fakeMusicAssistant
	providers []map[string]any
	commands  []string
	submitted map[string]any
}

func (f *fakeMAProviders) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api" {
		f.fakeMusicAssistant.ServeHTTP(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer session-token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var msg struct {
		Command string         `json:"command"`
		Args    map[string]any `json:"args"`
	}
	json.NewDecoder(r.Body).Decode(&msg)
	f.commands = append(f.commands, msg.Command)
	enc := json.NewEncoder(w)
	switch msg.Command {
	case "config/providers":
		out := []map[string]any{}
		for _, p := range f.providers {
			if p["domain"] == msg.Args["provider_domain"] {
				out = append(out, p)
			}
		}
		enc.Encode(out)
	case "config/providers/setup":
		enc.Encode(map[string]any{"flow_id": "f1", "step_id": "user", "type": "form", "entries": []map[string]any{
			{"key": "url", "type": "string"}, {"key": "username", "type": "string"},
			{"key": "password", "type": "secure_string"}, {"key": "verify_ssl", "type": "boolean"}}})
	case "config/flows/submit":
		vals, _ := msg.Args["values"].(map[string]any)
		f.submitted = vals
		if vals["password"] != "jf-pw" {
			enc.Encode(map[string]any{"flow_id": "f1", "step_id": "user", "type": "form", "errors": map[string]string{"base": "invalid_auth"}})
			return
		}
		f.providers = append(f.providers, map[string]any{"domain": "jellyfin", "instance_id": "jellyfin--abc", "type": "music"})
		enc.Encode(map[string]any{"flow_id": "f1", "step_id": "finish", "type": "finish", "result": map[string]string{"instance_id": "jellyfin--abc"}})
	case "config/providers/remove":
		if msg.Args["instance_id"] != "jellyfin--abc" {
			w.WriteHeader(http.StatusBadRequest)
			enc.Encode(map[string]any{"error_code": 1, "details": "no such provider"})
			return
		}
		f.providers = nil
		w.Write([]byte("null"))
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// Music Assistant adds Jellyfin through its own setup flow, over its HTTP command API: once, then it's found;
// check only reads; undo removes it by its instance id.
func TestMusicAssistantJellyfinFlow(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	ma, _ := cat.Get("music-assistant")
	var link catalog.Step
	for _, n := range ma.Needs {
		if n.Protocol == "jellyfin" {
			link = n.Link[0]
		}
	}
	f := &fakeMAProviders{fakeMusicAssistant: fakeMusicAssistant{admin: "admin", pw: "pw-12345678"}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	l := ma.Login
	vars := func(jfpw string) map[string]string {
		return map[string]string{"host": host, "port": port, "scheme": "http", "admin_user": "admin",
			engine.SecretKey("secret:consumer.admin_password"): "pw-12345678",
			"login.header": l.Header, "login.format": l.Format, "login.rpc": l.RPC, "login.session.path": l.Session.Path,
			"login.session.body": l.Session.Body, "login.session.token": l.Session.Token,
			"provider.host": "jf.lan", "provider.port": "8096", "provider.opt.admin_user": "root",
			engine.SecretKey("secret:provider.admin_password"): jfpw}
	}
	r := &Runner{}
	if o := r.Run(context.Background(), ma, link, vars("wrong")); o.Status != Failed || !strings.Contains(o.Detail, "invalid_auth") {
		t.Fatalf("wrong password: %+v", o)
	}
	if o := r.Run(context.Background(), ma, link, vars("jf-pw")); o.Status != Done {
		t.Fatalf("add: %+v (commands %v)", o, f.commands)
	}
	want := map[string]any{"url": "http://jf.lan:8096", "username": "root", "password": "jf-pw"}
	for k, v := range want {
		if f.submitted[k] != v {
			t.Errorf("form %s = %v, want %v", k, f.submitted[k], v)
		}
	}
	if _, sent := f.submitted["auth_method"]; sent {
		t.Error("a value the form doesn't ask for was sent")
	}
	f.commands = nil
	if o := r.Run(context.Background(), ma, link, vars("jf-pw")); o.Status != Done || len(f.commands) != 1 {
		t.Fatalf("second run: %+v, commands %v", o, f.commands)
	}
	if o := r.Verify(context.Background(), ma, link, vars("jf-pw")); o.Status != Done {
		t.Fatalf("check: %+v", o)
	}
	undo := link
	undo.Absent = true
	if o := r.Run(context.Background(), ma, undo, vars("jf-pw")); o.Status != Done || len(f.providers) != 0 {
		t.Fatalf("undo: %+v, providers %v", o, f.providers)
	}
}

func TestRPCCommand(t *testing.T) {
	got := rpcCommand("/config/providers?provider_domain=jellyfin&include_values=true", map[string]any{"x": 1})
	b, _ := json.Marshal(got)
	if string(b) != `{"args":{"include_values":true,"provider_domain":"jellyfin","x":1},"command":"config/providers","message_id":"hemb"}` {
		t.Fatal(string(b))
	}
}

// Sonarr's sign-in is one object of settings, not a list: a Sonarr that lost its data gets it back, and one that
// has it is left alone.
func TestAPIEnsureOneObject(t *testing.T) {
	conf := map[string]any{"id": 1, "authenticationMethod": "none", "username": "", "password": "", "port": 8989}
	puts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v3/config/host":
			_ = json.NewEncoder(w).Encode(conf)
		case "PUT /api/v3/config/host/1":
			puts++
			_ = json.NewDecoder(r.Body).Decode(&conf)
			if conf["password"] != "s3cret" || conf["passwordConfirmation"] != "s3cret" || conf["port"] != 8989.0 {
				t.Errorf("sent %v", conf)
			}
			conf["password"], conf["username"] = "a hash", "isaac" // what Sonarr answers from then on
			w.WriteHeader(202)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cat.Get("sonarr")
	vars := map[string]string{"host": host, "port": port, "login.header": "X-Api-Key", "login.base": "/api/v3", "web_user": "Isaac",
		"scheme": "http", engine.SecretKey("login.key"): "k", engine.SecretKey("secret:consumer.web_password"): "s3cret"}
	var step catalog.Step
	for _, s := range c.Configure {
		if s.Items == catalog.OneObject {
			step = s
		}
	}
	if step.Applies(vars) {
		t.Error("no password set, but the sign-in step runs")
	}
	vars[catalog.SecretIsSet("web_password")] = "yes"
	if !step.Applies(vars) {
		t.Error("a password is set, but the sign-in step doesn't run")
	}
	r := &Runner{}
	// before it's back, the login check says why, without trying the login
	if o := r.VerifyAccount(context.Background(), c, vars); o.Status != Failed || !strings.Contains(o.Detail, "sign-in is off") {
		t.Errorf("login check with the sign-in off: %+v", o)
	}
	for i := 0; i < 2; i++ {
		if o := r.Run(context.Background(), c, step, vars); o.Status != Done || strings.Contains(o.Detail, "s3cret") {
			t.Fatalf("run %d: %+v", i+1, o)
		}
		if puts != 1 {
			t.Errorf("after run %d: %d changes, want 1", i+1, puts)
		}
	}
}
