package web

import (
	"net/http"
	"strings"
	"testing"
)

// The page works on a home network with no internet: its fonts and icon come from HEMB, and the pages name no
// outside host.
func TestFontsAndIconAreServedHere(t *testing.T) {
	s := testServer(t)
	h := s.guard(s.Handler())
	home := "192.168.1.20:5000"
	for path, ctype := range map[string]string{
		"/fonts/fonts.css":                 "text/css",
		"/fonts/inter-latin.woff2":         "font/woff2",
		"/fonts/space-grotesk-latin.woff2": "font/woff2",
		"/fonts/OFL-Inter.txt":             "text/plain",
		"/favicon.svg":                     "image/svg+xml",
	} {
		w := do(h, "GET", path, home, nil, "") // no key: the sign-in page uses them too
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), ctype) || w.Body.Len() == 0 {
			t.Errorf("%s: %d %q, %d bytes", path, w.Code, w.Header().Get("Content-Type"), w.Body.Len())
		}
	}
	if w := do(h, "GET", "/fonts/inter-latin.woff2", "8.8.8.8:5000", nil, ""); w.Code != http.StatusForbidden {
		t.Errorf("outside client: got %d, want 403", w.Code)
	}
	for name, b := range map[string][]byte{"index.html": page, "setup.html": setupPage} {
		if strings.Contains(string(b), "https://fonts.") {
			t.Errorf("%s still loads fonts from the internet", name)
		}
	}
	if strings.Contains(csp, "https:") {
		t.Errorf("the page's policy allows an outside host: %s", csp)
	}
}
