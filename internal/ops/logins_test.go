package ops

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// fakeJellyfin answers the calls HEMB's Jellyfin login uses: sign in, list users, set a password (with HEMB's
// API key), read and save a user (the rename) and its policy (the unlock). Its one user starts as admin / start-pw.
// A disabled user (a lockout) is refused with 403, whatever the password.
type fakeJellyfin struct {
	mu         sync.Mutex
	name, pw   string
	key        string
	keyRejects bool
	disabled   bool
	misses     int
}

func (f *fakeJellyfin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	keyed := strings.Contains(r.Header.Get("Authorization"), `Token="`+f.key+`"`) && !f.keyRejects ||
		strings.Contains(r.Header.Get("Authorization"), `Token="session-token"`)
	switch {
	case r.URL.Path == "/Users/AuthenticateByName":
		var b struct{ Username, Pw string }
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Username == f.name && f.disabled {
			http.Error(w, "", http.StatusForbidden)
			return
		}
		if b.Username != f.name || b.Pw != f.pw {
			f.misses++
			http.Error(w, "", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"AccessToken": "session-token"})
	case !keyed:
		http.Error(w, "", http.StatusUnauthorized)
	case r.URL.Path == "/Users":
		_ = json.NewEncoder(w).Encode([]map[string]any{{"Name": f.name, "Id": "u1"}})
	case r.URL.Path == "/Users/u1/Password":
		var b struct{ NewPw string }
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.pw = b.NewPw
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/Users/u1" && r.Method == "GET":
		_ = json.NewEncoder(w).Encode(map[string]any{"Name": f.name, "Id": "u1", "Policy": map[string]any{"IsAdministrator": true,
			"IsDisabled": f.disabled, "InvalidLoginAttemptCount": f.misses, "LoginAttemptsBeforeLockout": 3}})
	case r.URL.Path == "/Users/u1/Policy" && r.Method == "POST":
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b["IsAdministrator"] != true || b["LoginAttemptsBeforeLockout"] != float64(3) || b["Name"] != nil {
			http.Error(w, "the whole policy, alone, please", http.StatusBadRequest)
			return
		}
		f.disabled = b["IsDisabled"].(bool)
		f.misses = int(b["InvalidLoginAttemptCount"].(float64))
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/Users/u1" && r.Method == "POST":
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b["Id"] != "u1" || b["Policy"] == nil {
			http.Error(w, "the whole user, please", http.StatusBadRequest)
			return
		}
		f.name = b["Name"].(string)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func loginHome(t *testing.T, f *fakeJellyfin) (*engine.Plan, *catalog.Catalog, string) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "hemb.json")
	cfg := config.Default().WithPath(path)
	cfg.Components = []config.Instance{{ID: "jellyfin", URL: srv.URL}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"admin_password": "start-pw", "login": f.key} {
		if err := cfg.SetSecret("jellyfin", k, v); err != nil {
			t.Fatal(err)
		}
	}
	return engine.Build(cfg, cat, sysinfo.Info{}), cat, path
}

func rebuild(t *testing.T, cat *catalog.Catalog, path string) *engine.Plan {
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return engine.Build(cfg, cat, sysinfo.Info{})
}

func loginOf(t *testing.T, p *engine.Plan, r *verbs.Runner, id string) Login {
	for _, l := range Logins(context.Background(), p, r, true) {
		if l.ID == id {
			return l
		}
	}
	t.Fatalf("no login for %s", id)
	return Login{}
}

func TestLoginsCheckFindsDrift(t *testing.T) {
	f := &fakeJellyfin{name: "admin", pw: "start-pw", key: "k1"}
	p, _, _ := loginHome(t, f)
	r := verbs.New(nil, "", false)
	if l := loginOf(t, p, r, "jellyfin"); l.State != "ok" || l.User != "admin" || !l.HasPassword {
		t.Fatalf("working login: %+v", l)
	}
	f.pw = "changed-by-hand"
	l := loginOf(t, p, r, "jellyfin")
	if l.State != "refused" || strings.Contains(l.Detail, "start-pw") {
		t.Fatalf("drift: %+v", l)
	}
	if u, pw, err := Reveal(p, "jellyfin"); err != nil || u != "admin" || pw != "start-pw" {
		t.Fatalf("reveal: %q %q %v", u, pw, err)
	}
}

func TestChangeLoginThroughAPI(t *testing.T) {
	// the app holds a password HEMB doesn't know (changed by hand): HEMB's API key still changes it
	f := &fakeJellyfin{name: "admin", pw: "changed-by-hand", key: "k1"}
	p, cat, path := loginHome(t, f)
	r := verbs.New(nil, "", false)
	changed, res := ChangeLogins(context.Background(), p, r, LoginChange{IDs: []string{"jellyfin"}, User: "root", Password: "1234"}, nil)
	if len(changed) != 1 || f.name != "root" || f.pw != "1234" {
		t.Fatalf("changed %v, app has %s/%s: %+v", changed, f.name, f.pw, res)
	}
	for _, sr := range res {
		if strings.Contains(sr.Outcome.Detail, "1234") {
			t.Fatalf("a password in a step: %+v", sr)
		}
	}
	p = rebuild(t, cat, path)
	if pw, _ := p.Cfg.Secret("jellyfin", "admin_password"); pw != "1234" {
		t.Fatalf("kept password %q", pw)
	}
	if out := CheckChanged(context.Background(), p, r, changed, nil); len(out) == 0 || out[0].Outcome.Status != verbs.Done {
		t.Fatalf("check after the change: %+v", out)
	}
	if l := loginOf(t, p, r, "jellyfin"); l.User != "root" || l.State != "ok" {
		t.Fatalf("after: %+v", l)
	}
}

func TestChangeLoginFailureKeepsTheOldOne(t *testing.T) {
	// neither HEMB's key nor its password works any more
	f := &fakeJellyfin{name: "admin", pw: "changed-by-hand", key: "k1", keyRejects: true}
	p, cat, path := loginHome(t, f)
	changed, res := ChangeLogins(context.Background(), p, verbs.New(nil, "", false), LoginChange{IDs: []string{"jellyfin"}, Password: "new-pw"}, nil)
	if len(changed) != 0 || len(res) != 1 || res[0].Outcome.Status == verbs.Done {
		t.Fatalf("a refused change: %v %+v", changed, res)
	}
	if pw, _ := rebuild(t, cat, path).Cfg.Secret("jellyfin", "admin_password"); pw != "start-pw" {
		t.Fatalf("the old password was replaced by one the app never took: %q", pw)
	}
}

func TestChangeLoginSignsInWhenTheKeyIsGone(t *testing.T) {
	// the API key was deleted in Jellyfin (or Jellyfin set up again), but HEMB's password still works
	f := &fakeJellyfin{name: "admin", pw: "start-pw", key: "k1", keyRejects: true}
	p, _, _ := loginHome(t, f)
	changed, res := ChangeLogins(context.Background(), p, verbs.New(nil, "", false), LoginChange{IDs: []string{"jellyfin"}, Password: "new-pw"}, nil)
	if len(changed) != 1 || f.pw != "new-pw" {
		t.Fatalf("changed %v, app has %q: %+v", changed, f.pw, res)
	}
}

func TestTellLoginSavesWithoutChangingTheApp(t *testing.T) {
	f := &fakeJellyfin{name: "admin", pw: "changed-by-hand", key: "k1", keyRejects: true}
	p, cat, path := loginHome(t, f)
	r := verbs.New(nil, "", false)
	changed, _ := ChangeLogins(context.Background(), p, r, LoginChange{IDs: []string{"jellyfin"}, Password: "changed-by-hand", Tell: true}, nil)
	if len(changed) != 1 {
		t.Fatal("tell saved nothing")
	}
	if l := loginOf(t, rebuild(t, cat, path), r, "jellyfin"); l.State != "ok" {
		t.Fatalf("after tell: %+v", l)
	}
}

func TestLoginRules(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	get := func(id string) catalog.Component { c, _ := cat.Get(id); return c }
	if why := loginRules(get("deluge"), "", "", "1234"); why != "" {
		t.Errorf("deluge (password only): %s", why)
	}
	if why := loginRules(get("radicale"), "family", "bad name", "1234"); !strings.Contains(why, "doesn't take") {
		t.Errorf("radicale name with a space: %q", why)
	}
	if why := loginRules(get("jellyfin"), "admin", "root", "1234"); why != "" {
		t.Errorf("jellyfin rename: %s", why)
	}
	c := get("jellyfin")
	a := *c.Account
	a.Rename, a.MinPassword = false, 6
	c.Account = &a
	if why := loginRules(c, "admin", "root", "123456"); !strings.Contains(why, "always admin") {
		t.Errorf("fixed name: %q", why)
	}
	if why := loginRules(c, "admin", "admin", "1234"); !strings.Contains(why, "6 characters") {
		t.Errorf("short password: %q", why)
	}
}

func TestChangeLoginUnlocksALockedOutAccount(t *testing.T) {
	f := &fakeJellyfin{name: "admin", pw: "start-pw", key: "k1", disabled: true, misses: 3}
	p, cat, path := loginHome(t, f)
	r := verbs.New(nil, "", false)
	if l := loginOf(t, p, r, "jellyfin"); l.State != "refused" || !strings.Contains(l.Detail, "locked") || !l.CanReset {
		t.Fatalf("locked account: %+v", l)
	}
	changed, res := ChangeLogins(context.Background(), p, r, LoginChange{IDs: []string{"jellyfin"}, Password: "new-pw"}, nil)
	if len(changed) != 1 || f.disabled || f.misses != 0 || f.pw != "new-pw" {
		t.Fatalf("changed %v, disabled %v misses %d pw %q: %+v", changed, f.disabled, f.misses, f.pw, res)
	}
	if l := loginOf(t, rebuild(t, cat, path), r, "jellyfin"); l.State != "ok" {
		t.Fatalf("after: %+v", l)
	}
}

func TestResetLoginLeavesItToTheLoginContainer(t *testing.T) {
	// no API key works: a reset saves the login and a new request, and the apply's login container writes it
	f := &fakeJellyfin{name: "admin", pw: "lost", key: "k1", keyRejects: true}
	p, cat, path := loginHome(t, f)
	r := verbs.New(nil, "", false)
	changed, res := ChangeLogins(context.Background(), p, r, LoginChange{IDs: []string{"jellyfin"}, Password: "found-again"}, nil)
	if len(changed) != 0 || !strings.Contains(res[0].Outcome.Text, "--reset") {
		t.Fatalf("a refused change should point at reset: %+v", res)
	}
	changed, res = ChangeLogins(context.Background(), p, r, LoginChange{IDs: []string{"jellyfin"}, Password: "found-again", Reset: true}, nil)
	if len(changed) != 1 || f.pw != "lost" {
		t.Fatalf("reset: %v %+v (the app must not be called: %q)", changed, res, f.pw)
	}
	p = rebuild(t, cat, path)
	pw, _ := p.Cfg.Secret("jellyfin", "admin_password")
	req1, ok := p.Cfg.Secret("jellyfin", "login_reset")
	if pw != "found-again" || !ok || req1 == "" {
		t.Fatalf("kept %q, request %q", pw, req1)
	}
	// each reset is a new request, or the container would take it as done
	if changed, _ = ChangeLogins(context.Background(), p, r, LoginChange{IDs: []string{"jellyfin"}, Password: "again", Reset: true}, nil); len(changed) != 1 {
		t.Fatal("second reset")
	}
	if req2, _ := rebuild(t, cat, path).Cfg.Secret("jellyfin", "login_reset"); req2 == req1 {
		t.Fatal("the same request twice")
	}
	if _, res = ChangeLogins(context.Background(), p, r, LoginChange{IDs: []string{"jellyfin"}, Password: "x", Reset: true, Tell: true}, nil); res[0].Outcome.Status != verbs.Failed {
		t.Fatalf("tell and reset together: %+v", res)
	}
}
