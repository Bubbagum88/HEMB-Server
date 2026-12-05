package web

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sessionCookieOf(t *testing.T, w interface{ Result() *http.Response }) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie && c.Value != "" {
			return c
		}
	}
	return nil
}

func signInForm(user, pw string, remember bool) string {
	v := url.Values{"user": {user}, "password": {pw}, "next": {"/?tab=logins"}}
	if remember {
		v.Set("remember", "1")
	}
	return v.Encode()
}

func TestPasswordSignIn(t *testing.T) {
	s := testServer(t)
	h := s.guard(s.Handler())
	dir := filepath.Dir(s.ConfigPath)
	home := "192.168.1.20:5000"
	form := map[string]string{"Origin": "http://example.com", "Content-Type": "application/x-www-form-urlencoded"}

	// no login yet: the page offers only the access key
	if w := do(h, "GET", "/", home, nil, ""); !strings.Contains(w.Body.String(), "hemb password") || strings.Contains(w.Body.String(), `name="user"`) {
		t.Fatalf("no login: the sign-in page should ask for the key only:\n%s", w.Body.String())
	}
	if err := SetAccount(dir, "root", "123"); err == nil {
		t.Fatal("a 3-character password was taken")
	}
	if err := SetAccount(dir, "root", "1234"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(AccountPath(dir)); strings.Contains(string(b), "1234") {
		t.Fatal("web-login holds the password itself")
	}
	if st, _ := os.Stat(AccountPath(dir)); st.Mode().Perm() != 0o600 {
		t.Fatalf("web-login mode %v", st.Mode().Perm())
	}
	w0 := do(h, "GET", "/", home, nil, "")
	if !strings.Contains(w0.Body.String(), `name="user"`) || !strings.Contains(w0.Body.String(), "Remember this device") {
		t.Fatal("with a login the page should ask for it")
	}
	// no-referrer would make the browser post the form with "Origin: null", which the origin check refuses
	if rp := w0.Header().Get("Referrer-Policy"); rp != "same-origin" {
		t.Fatalf("sign-in page Referrer-Policy %q, want same-origin", rp)
	}

	// a wrong password, a wrong name, then another site's form: all refused
	if w := do(h, "POST", "/signin", home, form, signInForm("root", "nope", true)); w.Code != http.StatusUnauthorized || sessionCookieOf(t, w) != nil {
		t.Fatalf("wrong password: %d", w.Code)
	}
	if w := do(h, "POST", "/signin", home, form, signInForm("someone", "1234", true)); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong user: %d", w.Code)
	}
	evil := map[string]string{"Origin": "http://evil.example", "Content-Type": "application/x-www-form-urlencoded"}
	if w := do(h, "POST", "/signin", home, evil, signInForm("root", "1234", true)); w.Code != http.StatusForbidden {
		t.Fatalf("cross-site sign-in: %d", w.Code)
	}

	// right: a remembered session, back to where the person was going
	w := do(h, "POST", "/signin", home, form, signInForm("Root", "1234", true))
	c := sessionCookieOf(t, w)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/?tab=logins" || c == nil {
		t.Fatalf("sign-in: %d to %q, cookie %v", w.Code, w.Header().Get("Location"), c)
	}
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.MaxAge < 300*24*3600 {
		t.Fatalf("remembered cookie: %+v", c)
	}
	if b, _ := os.ReadFile(SessionsPath(dir)); strings.Contains(string(b), c.Value) {
		t.Fatal("web-sessions holds the token itself")
	}
	cookie := map[string]string{"Cookie": c.Name + "=" + c.Value}
	if w := do(h, "GET", "/api/setup", home, cookie, ""); w.Code != http.StatusOK {
		t.Fatalf("with a session: %d", w.Code)
	}
	if w := do(h, "GET", "/api/setup", "8.8.8.8:1", cookie, ""); w.Code != http.StatusForbidden {
		t.Fatalf("a session from outside the home network: %d", w.Code)
	}

	// not remembered: a browser-session cookie
	w = do(h, "POST", "/signin", home, form, signInForm("root", "1234", false))
	if c2 := sessionCookieOf(t, w); c2 == nil || c2.MaxAge != 0 {
		t.Fatalf("browser-session cookie: %+v", c2)
	}

	// changing the password from a session needs the current one, and signs other devices out
	js := map[string]string{"Cookie": cookie["Cookie"], "Origin": "http://example.com", "Content-Type": "application/json"}
	if w := do(h, "POST", "/api/account", home, js, `{"user":"root","password":"abcd","current":"bad"}`); w.Code != http.StatusForbidden {
		t.Fatalf("change without the current password: %d", w.Code)
	}
	w = do(h, "POST", "/api/account", home, js, `{"user":"root","password":"abcd","current":"1234"}`)
	if w.Code != http.StatusOK || sessionCookieOf(t, w) == nil {
		t.Fatalf("change: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "GET", "/api/setup", home, cookie, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("the old session should end with the password: %d", w.Code)
	}

	// signing out ends the session
	w = do(h, "POST", "/signin", home, form, signInForm("root", "abcd", true))
	c = sessionCookieOf(t, w)
	cookie = map[string]string{"Cookie": c.Name + "=" + c.Value, "Origin": "http://example.com"}
	if w := do(h, "POST", "/signout", home, cookie, ""); w.Code != http.StatusSeeOther {
		t.Fatalf("sign out: %d", w.Code)
	}
	if w := do(h, "GET", "/api/setup", home, cookie, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("after sign-out: %d", w.Code)
	}

	// the access key still works, and can set a login without the current password
	bearer := map[string]string{"Authorization": "Bearer " + s.Key, "Origin": "http://example.com", "Content-Type": "application/json"}
	if w := do(h, "POST", "/api/account", home, bearer, `{"user":"isaac","password":"4321"}`); w.Code != http.StatusOK {
		t.Fatalf("reset with the key: %d %s", w.Code, w.Body.String())
	}
	if a, _ := ReadAccount(dir); a.User != "isaac" {
		t.Fatalf("account after reset: %+v", a)
	}
}

func TestSignInLockout(t *testing.T) {
	s := testServer(t)
	h := s.guard(s.Handler())
	if err := SetAccount(filepath.Dir(s.ConfigPath), "root", "1234"); err != nil {
		t.Fatal(err)
	}
	form := map[string]string{"Origin": "http://example.com", "Content-Type": "application/x-www-form-urlencoded"}
	for i := 0; i < maxFails; i++ {
		do(h, "POST", "/signin", "192.168.1.30:1", form, signInForm("root", "wrong", false))
	}
	w := do(h, "POST", "/signin", "192.168.1.30:1", form, signInForm("root", "1234", false))
	if sessionCookieOf(t, w) != nil || !strings.Contains(w.Body.String(), "Too many") {
		t.Fatalf("locked-out address signed in: %d", w.Code)
	}
	// another device on the network isn't locked out
	if w := do(h, "POST", "/signin", "192.168.1.31:1", form, signInForm("root", "1234", false)); sessionCookieOf(t, w) == nil {
		t.Fatal("another address was locked out too")
	}
	// the lockout passes
	s.logins.mu.Lock()
	f := s.logins.fails["192.168.1.30"]
	f.until = time.Now().Add(-time.Second)
	s.logins.fails["192.168.1.30"] = f
	s.logins.mu.Unlock()
	if w := do(h, "POST", "/signin", "192.168.1.30:1", form, signInForm("root", "1234", false)); sessionCookieOf(t, w) == nil {
		t.Fatal("still locked out after the wait")
	}
}

func TestExpiredSession(t *testing.T) {
	s := testServer(t)
	dir := filepath.Dir(s.ConfigPath)
	if err := SetAccount(dir, "root", "1234"); err != nil {
		t.Fatal(err)
	}
	tok := "token-for-test"
	if err := s.writeSessions([]sessionRec{{ID: tokenID(tok), Expires: time.Now().Add(time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	h := s.guard(s.Handler())
	cookie := map[string]string{"Cookie": sessionCookie + "=" + tok}
	if w := do(h, "GET", "/api/setup", "10.0.0.2:1", cookie, ""); w.Code != http.StatusOK {
		t.Fatalf("live session: %d", w.Code)
	}
	list := s.readSessions()
	list[0].Expires = time.Now().Add(-time.Minute)
	b := list
	s.logins.mu.Lock()
	// write directly: writeSessions drops expired ones, which is the point
	_ = os.WriteFile(SessionsPath(dir), []byte(`[{"id":"`+b[0].ID+`","expires":"`+b[0].Expires.Format(time.RFC3339)+`"}]`), 0o600)
	s.logins.mu.Unlock()
	if w := do(h, "GET", "/api/setup", "10.0.0.2:1", cookie, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("expired session: %d", w.Code)
	}
	// turning the login off ends every session
	if err := s.writeSessions([]sessionRec{{ID: tokenID(tok), Expires: time.Now().Add(time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	if err := RemoveAccount(dir); err != nil {
		t.Fatal(err)
	}
	if w := do(h, "GET", "/api/setup", "10.0.0.2:1", cookie, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("session after the login was turned off: %d", w.Code)
	}
}
