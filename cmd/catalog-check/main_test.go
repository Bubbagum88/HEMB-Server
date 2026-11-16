package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRef(t *testing.T) {
	for in, want := range map[string]string{
		"redis:7-alpine":                      "registry-1.docker.io library/redis 7-alpine",
		"rhasspy/wyoming-piper":               "registry-1.docker.io rhasspy/wyoming-piper latest",
		"lscr.io/linuxserver/sonarr:latest":   "lscr.io linuxserver/sonarr latest",
		"ghcr.io/immich-app/immich-server:v2": "ghcr.io immich-app/immich-server v2",
		"localhost:5000/x/y":                  "localhost:5000 x/y latest",
	} {
		h, r, tag := Ref(in)
		if got := h + " " + r + " " + tag; got != want {
			t.Errorf("Ref(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Defaults("ghcr.io/immich-app/immich-server:${IMMICH_VERSION:-release}"); got != "ghcr.io/immich-app/immich-server:release" {
		t.Errorf("Defaults: %q", got)
	}
}

// A registry that wants an anonymous token, then knows one image.
func TestCheckImage(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			_, _ = w.Write([]byte(`{"token":"t0k"}`))
		case r.Header.Get("Authorization") != "Bearer t0k":
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/token",service="test",scope="repository:x:pull"`)
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/v2/team/app/manifests/latest":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "https://")
	ctx := context.Background()
	if err := CheckImage(ctx, srv.Client(), host+"/team/app"); err != nil {
		t.Fatalf("existing image: %v", err)
	}
	err := CheckImage(ctx, srv.Client(), host+"/team/gone:1.0")
	var m Moved
	if !errors.As(err, &m) {
		t.Fatalf("missing image should be Moved, got %v", err)
	}
}
