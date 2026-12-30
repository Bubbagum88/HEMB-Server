package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/homenet"
)

// The page can change the machine (the setup wizard installs software), so it is locked two ways:
//
//   - Only clients on this machine or the home network are answered (loopback, private and link-local
//     addresses). Anything else gets 403, unless the server was started with AllowRemote.
//   - Every page and API call needs the access key or a HEMB login session (signin.go). The key is a random
//     secret kept beside the config (web-key, mode 0600); `hemb serve` and `hemb link` print a link that
//     carries it once, and the page trades it for a cookie (HttpOnly, SameSite=Strict) and drops it from the
//     address bar. The login (a user name and password set under Logins or with hemb password) is the
//     everyday way in, so nobody has to go to the server for a link.
//
// /api/mesh stays open to home-network clients without the key: another HEMB machine asks it during a
// reinstall, and the config it hands out holds addresses and choices, never secrets.

const cookieName = "hemb_key"

// LoadOrCreateKey reads the access key, making one (32 random bytes, base64url) the first time.
func LoadOrCreateKey(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil {
		if k := strings.TrimSpace(string(b)); len(k) >= 20 {
			return k, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	k := base64.RawURLEncoding.EncodeToString(buf)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := atomicfile.Write(path, []byte(k+"\n"), 0o600); err != nil {
		return "", err
	}
	return k, nil
}

// homeClient: the request comes from this machine, a private network, or a VPN this machine is on (Tailscale).
func homeClient(r *http.Request) bool { return homenet.ClientAt(r.RemoteAddr) }

func (s *Server) keyOK(r *http.Request) bool {
	if s.Key == "" {
		return false
	}
	got := ""
	if c, err := r.Cookie(cookieName); err == nil {
		got = c.Value
	} else if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		got = strings.TrimPrefix(h, "Bearer ")
	}
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(s.Key)) == 1
}

// sameOrigin rejects cross-site writes: a browser always sends Origin on POST, and it must name this host.
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return r.Header.Get("Sec-Fetch-Site") == "" || r.Header.Get("Sec-Fetch-Site") == "same-origin"
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

// guard wraps the whole handler with the checks above.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer") // the key may be in the address bar for one request
		h.Set("Cache-Control", "no-store")
		if !s.AllowRemote && !homeClient(r) {
			http.Error(w, "HEMB only answers this machine and the home network", http.StatusForbidden)
			return
		}
		if (strings.HasPrefix(r.URL.Path, "/fonts/") || r.URL.Path == "/favicon.svg") && r.Method == http.MethodGet {
			next.ServeHTTP(w, r) // the page's own fonts and icon: public files, so the sign-in page has them too
			return
		}
		if r.URL.Path == "/api/mesh" && r.Method == http.MethodGet {
			next.ServeHTTP(w, r)
			return
		}
		// the sign-in form posts here: a plain form, so it's the one write that isn't JSON (handleSignIn
		// checks the origin itself)
		if r.URL.Path == "/signin" && r.Method == http.MethodPost {
			s.handleSignIn(w, r)
			return
		}
		if r.URL.Path == "/signout" && r.Method == http.MethodPost && sameOrigin(r) {
			s.endSession(w, r)
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		// the link from `hemb serve` / `hemb link`: trade the key for a cookie, then drop it from the URL
		if k := r.URL.Query().Get("key"); k != "" && r.Method == http.MethodGet {
			if s.Key == "" || subtle.ConstantTimeCompare([]byte(k), []byte(s.Key)) != 1 {
				events.Record(events.Who{By: "someone", From: clientAddr(r)}, events.Event{Kind: events.Access, Level: "failed", Text: "a sign-in with a wrong access key"})
				s.signIn(w, "That key didn't match. Run hemb link on the server for a fresh link.")
				return
			}
			http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.Key, Path: "/", HttpOnly: true,
				SameSite: http.SameSiteStrictMode, MaxAge: 400 * 24 * 3600, Secure: r.TLS != nil})
			events.Record(events.Who{By: "someone with the access key (web page)", From: clientAddr(r)}, events.Event{Kind: events.Access, Level: "done", Text: "signed in with the access key"})
			q := r.URL.Query()
			q.Del("key")
			u := *r.URL
			u.RawQuery = q.Encode()
			http.Redirect(w, r, u.RequestURI(), http.StatusSeeOther)
			return
		}
		if !s.keyOK(r) && !s.sessionOK(w, r) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				http.Error(w, "sign in first: your HEMB login, or the link hemb link prints", http.StatusUnauthorized)
				return
			}
			next := r.URL.RequestURI()
			if r.Method != http.MethodGet || r.URL.Path == "/signin" {
				next = "/"
			}
			s.signInFor(w, "", next)
			return
		}
		if r.URL.Path == "/signin" {
			http.Redirect(w, r, "/", http.StatusSeeOther) // signed in already
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !sameOrigin(r) {
				http.Error(w, "cross-site request refused", http.StatusForbidden)
				return
			}
			// JSON bodies only: a plain HTML form on another site can't send this content type
			if ct := r.Header.Get("Content-Type"); r.ContentLength != 0 && !strings.HasPrefix(ct, "application/json") {
				http.Error(w, "send JSON", http.StatusUnsupportedMediaType)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) signIn(w http.ResponseWriter, msg string) { s.signInFor(w, msg, "/") }

func (s *Server) signInFor(w http.ResponseWriter, msg, next string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	// With no-referrer a browser sends "Origin: null" when the form is posted, which the origin check refuses:
	// same-origin keeps the origin on the post and still sends nothing to another site.
	w.Header().Set("Referrer-Policy", "same-origin")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write(s.signInPage(msg, next))
}
