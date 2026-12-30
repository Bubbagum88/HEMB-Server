package verbs

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/engine"
)

// fakeABS answers like Audiobookshelf 2.38 (checked against the real image): /init works once and fails after,
// sign-in nests the token and user id under user, an API key needs the user's id and shows its value only in the
// create answer.
type fakeABS struct {
	mu      sync.Mutex
	user    string
	pw      string
	keys    []map[string]any
	libs    []map[string]any
	calls   []string
	keyBody map[string]any
}

func (f *fakeABS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	auth := r.Header.Get("Authorization")
	ok := auth == "Bearer session-token" || (auth == "Bearer api-key-1" && len(f.keys) > 0)
	switch {
	case r.URL.Path == "/status":
		json.NewEncoder(w).Encode(map[string]any{"app": "audiobookshelf", "isInit": f.user != ""})
	case r.URL.Path == "/init":
		if f.user != "" {
			w.WriteHeader(500)
			return
		}
		root, _ := body["newRoot"].(map[string]any)
		f.user, _ = root["username"].(string)
		f.pw, _ = root["password"].(string)
	case r.URL.Path == "/login":
		if f.user == "" || body["username"] != f.user || body["password"] != f.pw {
			w.WriteHeader(401)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"user": map[string]any{"id": "root-id", "accessToken": "session-token", "token": "old"}})
	case !ok:
		w.WriteHeader(401)
	case r.URL.Path == "/api/api-keys" && r.Method == "POST":
		if body["userId"] != "root-id" || body["name"] != "HEMB" {
			w.WriteHeader(400)
			return
		}
		f.keyBody = body
		k := map[string]any{"id": "k1", "name": "HEMB", "isActive": body["isActive"]}
		f.keys = append(f.keys, k)
		json.NewEncoder(w).Encode(map[string]any{"apiKey": map[string]any{"apiKey": "api-key-1", "id": "k1", "name": "HEMB"}})
	case r.URL.Path == "/api/api-keys":
		json.NewEncoder(w).Encode(map[string]any{"apiKeys": f.keys})
	case r.URL.Path == "/api/libraries" && r.Method == "POST":
		body["id"] = "lib" + body["name"].(string)
		f.libs = append(f.libs, body)
		json.NewEncoder(w).Encode(body)
	case r.URL.Path == "/api/libraries":
		json.NewEncoder(w).Encode(map[string]any{"libraries": f.libs})
	default:
		w.WriteHeader(404)
	}
}

// Audiobookshelf's first run end to end, from the steps in its manifest: root user once, a sign-in whose user id
// the API key needs, the key kept, the libraries made, and a second run that changes nothing.
// HEMB_TEST_ABS_URL=http://127.0.0.1:13378 runs it against a real, not yet set up Audiobookshelf instead.
func TestAudiobookshelfFirstRun(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	abs, _ := cat.Get("audiobookshelf")
	f := &fakeABS{}
	url := os.Getenv("HEMB_TEST_ABS_URL")
	if url == "" {
		srv := httptest.NewServer(f)
		defer srv.Close()
		url = srv.URL
	}
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(url, "http://"))
	saved := map[string]string{}
	r := &Runner{SaveSecret: func(c, name, v string) error { saved[c+"."+name] = v; return nil }}
	l := abs.Login
	newVars := func() map[string]string {
		v := map[string]string{"host": host, "port": port, "scheme": "http", "admin_user": "admin",
			engine.SecretKey("secret:consumer.admin_password"): "pw-12345678",
			"login.header": l.Header, "login.format": l.Format, "login.base": l.Base,
			"login.session.path": l.Session.Path, "login.session.body": l.Session.Body, "login.session.token": l.Session.Token}
		for name, field := range l.Session.Keep {
			v["login.session.keep."+name] = field
		}
		if k, ok := saved["audiobookshelf.login"]; ok {
			v[engine.SecretKey("login.key")] = k
		}
		return v
	}
	run := func() {
		vars := newVars()
		for _, s := range abs.Install {
			if s.Verb != "http" && s.Verb != "api-ensure" {
				continue
			}
			if o := r.Run(context.Background(), abs, s, vars); o.Status != Done {
				t.Fatalf("%s %s: %+v", s.Verb, s.URL+s.Collection, o)
			}
		}
	}
	run()
	if saved["audiobookshelf.login"] == "" {
		t.Fatalf("no API key saved: %v", saved)
	}
	if os.Getenv("HEMB_TEST_ABS_URL") != "" {
		r.sessions = nil
		run() // the real program: a second run must succeed with the kept key
		return
	}
	if f.user != "admin" || f.pw != "pw-12345678" || len(f.keys) != 1 || f.keyBody["isActive"] != true || len(f.libs) != 2 {
		t.Fatalf("first run: user %q keys %v libs %v", f.user, f.keys, f.libs)
	}
	if f.libs[0]["mediaType"] != "book" || f.libs[1]["mediaType"] != "podcast" {
		t.Fatalf("libraries: %v", f.libs)
	}
	f.calls = nil
	r.sessions = nil
	run()
	for _, c := range f.calls {
		if strings.HasPrefix(c, "POST") {
			t.Fatalf("second run changed something: %v", f.calls)
		}
	}
	// Its data is lost (a dead disk, a rebuilt server) while HEMB still holds the old key: it's all set up again.
	f.mu.Lock()
	f.user, f.pw, f.keys, f.libs = "", "", nil, nil
	f.mu.Unlock()
	r.sessions = nil
	run()
	if len(f.keys) != 1 || len(f.libs) != 2 {
		t.Fatalf("after losing its data: keys %v libs %v", f.keys, f.libs)
	}
}
