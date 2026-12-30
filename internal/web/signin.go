package web

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/events"
)

// A HEMB login: a user name and password for the page, so nobody has to fetch the access key from the server
// (hemb link) on every new browser. It sits beside the access key, which keeps working:
//
//   - web-login holds the user name and a PBKDF2-SHA256 hash of the password (mode 0600); never the password.
//   - Signing in makes a session: a random token in an HttpOnly, SameSite=Strict cookie. HEMB keeps only the
//     token's SHA-256 (web-sessions, mode 0600), so a copy of that file signs nobody in.
//   - "Remember this device" keeps the session for 400 days (renewed while it's used); otherwise it ends when
//     the browser closes, and after 12 hours at most.
//   - Changing the password, or hemb password, signs every device out.
//   - Five wrong passwords from one address lock that address out for a minute at a time.
//
// The page still only answers this machine and the home network (guard), so the login never faces the internet.

const (
	sessionCookie  = "hemb_session"
	rememberFor    = 400 * 24 * time.Hour
	browserSession = 12 * time.Hour
	hashIter       = 300_000 // under a second on the oldest supported CPU (Core 2 Duo)
	maxFails       = 5
	lockout        = time.Minute
	// MinPassword is the shortest password HEMB takes for its own login. Short on purpose: the page only answers
	// the home network, which the owner treats as trusted (docs/practices.md).
	MinPassword = 4
)

// Account is the page's login, as kept in web-login.
type Account struct {
	User    string    `json:"user"`
	Hash    string    `json:"hash"` // pbkdf2-sha256$<iterations>$<salt b64>$<hash b64>
	Changed time.Time `json:"changed"`
}

type sessionRec struct {
	ID       string    `json:"id"` // SHA-256 of the cookie's token, hex
	Expires  time.Time `json:"expires"`
	Remember bool      `json:"remember"`
	Created  time.Time `json:"created"`
	From     string    `json:"from,omitempty"` // the address it signed in from
}

// AccountPath and SessionsPath are the login files in dir (the folder of hemb.json).
func AccountPath(dir string) string  { return filepath.Join(dir, "web-login") }
func SessionsPath(dir string) string { return filepath.Join(dir, "web-sessions") }

// ReadAccount reads the page's login; ok is false when none has been set.
func ReadAccount(dir string) (Account, bool) {
	b, err := os.ReadFile(AccountPath(dir))
	if err != nil {
		return Account{}, false
	}
	var a Account
	if json.Unmarshal(b, &a) != nil || a.User == "" || a.Hash == "" {
		return Account{}, false
	}
	return a, true
}

// CheckLogin checks a user name and password for the page's login.
func CheckLogin(user, password string) error {
	if strings.TrimSpace(user) == "" {
		return errors.New("pick a user name")
	}
	if len(user) > 64 {
		return errors.New("the user name is too long (64 characters at most)")
	}
	for _, r := range user {
		if unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return errors.New("the user name can't hold spaces")
		}
	}
	if len([]rune(password)) < MinPassword {
		return fmt.Errorf("the password needs at least %d characters", MinPassword)
	}
	if len(password) > 1024 {
		return errors.New("the password is too long")
	}
	return nil
}

// SetAccount saves the page's login and signs every device out (they sign in again with the new password).
func SetAccount(dir, user, password string) error {
	if err := CheckLogin(user, password); err != nil {
		return err
	}
	h, err := hashPassword(password)
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(Account{User: user, Hash: h, Changed: time.Now().UTC()}, "", "  ")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := atomicfile.Write(AccountPath(dir), append(b, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Remove(SessionsPath(dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// RemoveAccount turns the login off (the access key still works) and signs every device out.
func RemoveAccount(dir string) error {
	for _, p := range []string{AccountPath(dir), SessionsPath(dir)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func hashPassword(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	k, err := pbkdf2.Key(sha256.New, pw, salt, hashIter, 32)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", hashIter, enc.EncodeToString(salt), enc.EncodeToString(k)), nil
}

// passwordMatches compares pw with a stored hash in constant time.
func passwordMatches(stored, pw string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1 || iter > 10_000_000 {
		return false
	}
	enc := base64.RawStdEncoding
	salt, err1 := enc.DecodeString(parts[2])
	want, err2 := enc.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iter, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

// dummyHash is compared against when the user name is wrong, so a wrong name takes as long as a wrong password.
var dummyHash = func() string { h, _ := hashPassword("not a password"); return h }()

// logins is the page's sign-in state: sessions (kept on disk) and recent failures per address (in memory).
type logins struct {
	mu    sync.Mutex
	fails map[string]failCount
}

type failCount struct {
	n     int
	until time.Time
}

func (s *Server) authDir() string {
	if s.AuthDir != "" {
		return s.AuthDir
	}
	if s.ConfigPath != "" {
		return filepath.Dir(s.ConfigPath)
	}
	return ""
}

func (s *Server) readSessions() []sessionRec {
	b, err := os.ReadFile(SessionsPath(s.authDir()))
	if err != nil {
		return nil
	}
	var list []sessionRec
	_ = json.Unmarshal(b, &list)
	return list
}

func (s *Server) writeSessions(list []sessionRec) error {
	now := time.Now()
	keep := list[:0]
	for _, x := range list {
		if x.Expires.After(now) {
			keep = append(keep, x)
		}
	}
	b, _ := json.MarshalIndent(keep, "", "  ")
	return atomicfile.Write(SessionsPath(s.authDir()), append(b, '\n'), 0o600)
}

func tokenID(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// sessionOK says whether the request carries a live session, renewing a remembered one that's being used.
func (s *Server) sessionOK(w http.ResponseWriter, r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" || s.authDir() == "" {
		return false
	}
	if _, ok := ReadAccount(s.authDir()); !ok {
		return false // the login was turned off: its sessions end with it
	}
	id := tokenID(c.Value)
	s.logins.mu.Lock()
	defer s.logins.mu.Unlock()
	list := s.readSessions()
	now := time.Now()
	for i, x := range list {
		if subtle.ConstantTimeCompare([]byte(x.ID), []byte(id)) != 1 {
			continue
		}
		if !x.Expires.After(now) {
			return false
		}
		// a remembered device stays signed in while it's used: renew once a day at most, so the file isn't
		// rewritten on every request
		if x.Remember && x.Expires.Sub(now) < rememberFor-24*time.Hour {
			list[i].Expires = now.Add(rememberFor)
			if s.writeSessions(list) == nil {
				setSessionCookie(w, r, c.Value, true)
			}
		}
		return true
	}
	return false
}

// who is the person behind a request, for the history: the login they signed in with, or the access key.
func (s *Server) who(r *http.Request) events.Who {
	w := events.Who{By: "someone with the access key (web page)", From: clientAddr(r)}
	c, err := r.Cookie(sessionCookie)
	if err != nil || s.authDir() == "" {
		return w
	}
	a, ok := ReadAccount(s.authDir())
	if !ok {
		return w
	}
	id := tokenID(c.Value)
	s.logins.mu.Lock()
	defer s.logins.mu.Unlock()
	for _, x := range s.readSessions() {
		if x.Expires.After(time.Now()) && subtle.ConstantTimeCompare([]byte(x.ID), []byte(id)) == 1 {
			w.By = a.User + " (web page)"
		}
	}
	return w
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, tok string, remember bool) {
	c := &http.Cookie{Name: sessionCookie, Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil}
	if remember {
		c.MaxAge = int(rememberFor / time.Second)
	}
	http.SetCookie(w, c)
}

func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// throttled says whether addr must wait before trying again, and for how long.
func (s *Server) throttled(addr string) (time.Duration, bool) {
	s.logins.mu.Lock()
	defer s.logins.mu.Unlock()
	f := s.logins.fails[addr]
	if wait := time.Until(f.until); wait > 0 {
		return wait, true
	}
	return 0, false
}

func (s *Server) noteFail(addr string) {
	s.logins.mu.Lock()
	defer s.logins.mu.Unlock()
	if s.logins.fails == nil {
		s.logins.fails = map[string]failCount{}
	}
	f := s.logins.fails[addr]
	f.n++
	if f.n >= maxFails {
		f.until = time.Now().Add(lockout)
	}
	s.logins.fails[addr] = f
}

func (s *Server) noteSuccess(addr string) {
	s.logins.mu.Lock()
	defer s.logins.mu.Unlock()
	delete(s.logins.fails, addr)
}

// startSession signs the browser in.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, remember bool) error {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return err
	}
	tok := base64.RawURLEncoding.EncodeToString(buf)
	now := time.Now()
	rec := sessionRec{ID: tokenID(tok), Created: now.UTC(), Remember: remember, From: clientAddr(r), Expires: now.Add(browserSession)}
	if remember {
		rec.Expires = now.Add(rememberFor)
	}
	s.logins.mu.Lock()
	err := s.writeSessions(append(s.readSessions(), rec))
	s.logins.mu.Unlock()
	if err != nil {
		return err
	}
	setSessionCookie(w, r, tok, remember)
	return nil
}

// endSession signs this browser out: its session and both cookies go.
func (s *Server) endSession(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil && s.authDir() != "" {
		id := tokenID(c.Value)
		s.logins.mu.Lock()
		list := s.readSessions()
		keep := list[:0]
		for _, x := range list {
			if x.ID != id {
				keep = append(keep, x)
			}
		}
		_ = s.writeSessions(keep)
		s.logins.mu.Unlock()
	}
	for _, name := range []string{sessionCookie, cookieName} {
		http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	}
}

// handleSignIn takes the sign-in form (POST /signin, a plain form so it works without scripts).
func (s *Server) handleSignIn(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "cross-site request refused", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		s.signIn(w, "That didn't come through. Try again.")
		return
	}
	addr := clientAddr(r)
	if wait, ok := s.throttled(addr); ok {
		s.signIn(w, fmt.Sprintf("Too many wrong passwords. Wait %d seconds and try again.", int(wait.Seconds())+1))
		return
	}
	acct, ok := ReadAccount(s.authDir())
	if !ok {
		s.signIn(w, "There's no HEMB login yet. Use the access key below, then set one under Logins.")
		return
	}
	user, pw := strings.TrimSpace(r.PostFormValue("user")), r.PostFormValue("password")
	hash := acct.Hash
	sameUser := subtle.ConstantTimeCompare([]byte(strings.ToLower(user)), []byte(strings.ToLower(acct.User))) == 1
	if !sameUser {
		hash = dummyHash
	}
	if !passwordMatches(hash, pw) || !sameUser {
		s.noteFail(addr)
		// what was typed isn't kept: people type a password in the wrong box
		events.Record(events.Who{By: "someone", From: addr}, events.Event{Kind: events.Access, Level: "failed", Text: "a sign-in with a wrong user name or password"})
		s.signIn(w, "That user name and password didn't match.")
		return
	}
	s.noteSuccess(addr)
	if err := s.startSession(w, r, r.PostFormValue("remember") != ""); err != nil {
		http.Error(w, "couldn't save the sign-in: "+err.Error(), http.StatusInternalServerError)
		return
	}
	events.Record(events.Who{By: acct.User + " (web page)", From: addr}, events.Event{Kind: events.Access, Level: "done", Text: "signed in"})
	next := r.PostFormValue("next")
	if u, err := url.Parse(next); err != nil || next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || u.Host != "" || strings.HasPrefix(next, "/signin") {
		next = "/"
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// accountView is what the Logins tab shows about the page's own login.
type accountView struct {
	Set      bool      `json:"set"`
	User     string    `json:"user,omitempty"`
	Changed  time.Time `json:"changed,omitzero"`
	Devices  int       `json:"devices"` // devices signed in with it
	ViaKey   bool      `json:"via_key"` // this browser came in with the access key (changing needs no current password)
	MinChars int       `json:"min_chars"`
}

// handleAccount: GET shows the page's login; POST sets or changes it ({user, password, current}) or turns it
// off ({off: true}), or signs every other device out ({sign_out_others: true}). Changing an existing login from a session needs its current password; with the access key
// (which only someone with the server could have) it doesn't.
func (s *Server) handleAccount(w http.ResponseWriter, r *http.Request) {
	dir := s.authDir()
	if dir == "" {
		http.Error(w, "HEMB has no folder for its login", http.StatusInternalServerError)
		return
	}
	viaKey, who := s.keyOK(r), s.who(r)
	if r.Method == http.MethodGet {
		a, ok := ReadAccount(dir)
		v := accountView{Set: ok, User: a.User, Changed: a.Changed, ViaKey: viaKey, MinChars: MinPassword}
		if ok {
			now := time.Now()
			for _, x := range s.readSessions() {
				if x.Expires.After(now) {
					v.Devices++
				}
			}
		}
		writeJSON(w, v)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		User     string `json:"user"`
		Password string `json:"password"`
		Current  string `json:"current"`
		Off      bool   `json:"off"`
		SignOut  bool   `json:"sign_out_others"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	if a, ok := ReadAccount(dir); ok && !viaKey && !req.SignOut {
		addr := clientAddr(r)
		if wait, t := s.throttled(addr); t {
			http.Error(w, fmt.Sprintf("too many wrong passwords: wait %d seconds", int(wait.Seconds())+1), http.StatusTooManyRequests)
			return
		}
		if !passwordMatches(a.Hash, req.Current) {
			s.noteFail(addr)
			http.Error(w, "your current HEMB password didn't match", http.StatusForbidden)
			return
		}
	}
	var err error
	what := "changed this page's login"
	switch {
	case req.SignOut:
		what = "signed every other device out"
		err = os.Remove(SessionsPath(dir))
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
	case req.Off:
		what = "turned this page's login off"
		err = RemoveAccount(dir)
	default:
		err = SetAccount(dir, strings.TrimSpace(req.User), req.Password)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	events.Record(who, events.Event{Kind: events.Access, Level: "done", Text: what})
	// every session ended; keep this browser in (a fresh session, remembered) unless the login was turned off
	if !req.Off && !viaKey {
		_ = s.startSession(w, r, true)
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// signInPage is the sign-in page: user name and password when a login is set, with the access key as the
// other way in.
func (s *Server) signInPage(msg, next string) []byte {
	a, hasLogin := ReadAccount(s.authDir())
	note := ""
	if msg != "" {
		note = `<p role="alert" style="color:#B42318;margin:0 0 16px">` + html.EscapeString(msg) + `</p>`
	}
	field := `display:flex;flex-direction:column;gap:6px;font-size:14px;font-weight:600`
	input := `font:inherit;min-height:44px;padding:0 12px;border:1px solid #C9D1DB;border-radius:8px`
	button := `font:inherit;min-height:44px;padding:0 20px;border:none;border-radius:8px;background:#1D5FC4;color:#fff;font-weight:600;cursor:pointer`
	keyForm := `<form method="get" action="/" style="display:flex;gap:8px;flex-wrap:wrap">
<label style="flex:1 1 260px;` + field + `">Access key
<input name="key" type="password" autocomplete="off" required style="` + input + `"></label>
<button style="align-self:flex-end;` + button + `">Sign in</button></form>`
	var body string
	if hasLogin {
		body = `<p style="margin:0 0 16px;color:#3D4757">Sign in with your HEMB login.</p>` + note + `
<form method="post" action="/signin" style="display:flex;flex-direction:column;gap:14px">
<input type="hidden" name="next" value="` + html.EscapeString(next) + `">
<label style="` + field + `">User name<input name="user" autocomplete="username" required autofocus value="` + html.EscapeString(a.User) + `" style="` + input + `"></label>
<label style="` + field + `">Password<input name="password" type="password" autocomplete="current-password" required style="` + input + `"></label>
<label style="display:flex;gap:8px;align-items:center;font-size:14px"><input type="checkbox" name="remember" value="1" checked style="width:18px;height:18px"> Remember this device (stay signed in for a year)</label>
<button style="` + button + `">Sign in</button></form>
<details style="margin-top:20px;font-size:14px;color:#3D4757"><summary style="cursor:pointer">Forgot it? Use the access key</summary>
<p>On the server, run <code>hemb link</code> and open the link it prints, or paste the key here. Then set a new password under Logins, or run <code>hemb password</code> on the server.</p>` + keyForm + `</details>`
	} else {
		body = `<p style="margin:0 0 16px;color:#3D4757">This page can change the server, so it needs the access key this once. On the server, run <code>hemb link</code> and open the link it prints, or paste the key here. Then set a HEMB login under Logins (or run <code>hemb password</code> on the server), and next time just sign in with it.</p>` + note + keyForm
	}
	return []byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>HEMB: sign in</title></head>
<body style="margin:0;background:#F4F6F8;font:15px/1.5 system-ui,sans-serif;color:#18202B">
<main style="max-width:520px;margin:10vh auto;background:#fff;border:1px solid #E1E6EC;border-radius:12px;padding:32px">
<h1 style="font-size:24px;margin:0 0 8px">Sign in to HEMB</h1>` + body + `</main></body></html>`)
}
