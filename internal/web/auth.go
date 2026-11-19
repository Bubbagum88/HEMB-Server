package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
)

// The page can change the machine (the setup wizard installs software), so it is locked two ways:
//
//   - Only clients on this machine or the home network are answered (loopback, private and link-local
//     addresses). Anything else gets 403, unless the server was started with AllowRemote.
//   - Every page and API call needs the access key: a random secret kept beside the config (web-key,
//     mode 0600). `hemb serve` and `hemb link` print a link that carries it once; the page trades it for
//     a cookie (HttpOnly, SameSite=Strict) and drops it from the address bar.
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

// homeClient reports whether the request comes from this machine or a private network.
func homeClient(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	a = a.Unmap()
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast()
}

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
		if r.URL.Path == "/api/mesh" && r.Method == http.MethodGet {
			next.ServeHTTP(w, r)
			return
		}
		// the link from `hemb serve` / `hemb link`: trade the key for a cookie, then drop it from the URL
		if k := r.URL.Query().Get("key"); k != "" && r.Method == http.MethodGet {
			if s.Key == "" || subtle.ConstantTimeCompare([]byte(k), []byte(s.Key)) != 1 {
				s.signIn(w, "That key didn't match. Run hemb link on the server for a fresh link.")
				return
			}
			http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.Key, Path: "/", HttpOnly: true,
				SameSite: http.SameSiteStrictMode, MaxAge: 400 * 24 * 3600, Secure: r.TLS != nil})
			q := r.URL.Query()
			q.Del("key")
			u := *r.URL
			u.RawQuery = q.Encode()
			http.Redirect(w, r, u.RequestURI(), http.StatusSeeOther)
			return
		}
		if !s.keyOK(r) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				http.Error(w, "sign in first: open the link hemb link prints", http.StatusUnauthorized)
				return
			}
			s.signIn(w, "")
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

func (s *Server) signIn(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusUnauthorized)
	note := ""
	if msg != "" {
		note = `<p style="color:#B42318">` + msg + `</p>`
	}
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>HEMB: sign in</title></head>
<body style="margin:0;background:#F4F6F8;font:15px/1.5 system-ui,sans-serif;color:#18202B">
<main style="max-width:520px;margin:10vh auto;background:#fff;border:1px solid #E1E6EC;border-radius:12px;padding:32px">
<h1 style="font-size:24px;margin:0 0 8px">Sign in to HEMB</h1>
<p style="margin:0 0 16px;color:#3D4757">This page can change the server, so it needs the access key. On the server, run <code>hemb link</code> and open the link it prints, or paste the key here.</p>` + note + `
<form method="get" action="/" style="display:flex;gap:8px;flex-wrap:wrap">
<label style="flex:1 1 260px;display:flex;flex-direction:column;gap:6px;font-size:14px;font-weight:600">Access key
<input name="key" type="password" autocomplete="current-password" required style="font:inherit;min-height:44px;padding:0 12px;border:1px solid #C9D1DB;border-radius:8px"></label>
<button style="align-self:flex-end;font:inherit;min-height:44px;padding:0 20px;border:none;border-radius:8px;background:#1D5FC4;color:#fff;font-weight:600;cursor:pointer">Sign in</button>
</form></main></body></html>`))
}
