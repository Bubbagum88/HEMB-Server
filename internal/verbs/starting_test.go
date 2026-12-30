package verbs

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
)

func TestHTTPWaitsWhileProgramStarts(t *testing.T) {
	f, e := startingFor, startingEvery
	t.Cleanup(func() { startingFor, startingEvery = f, e })
	startingFor, startingEvery = 5*time.Second, time.Millisecond
	tries, busy := 0, 3
	var last string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		last = string(b)
		if tries++; tries <= busy {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	r := New(nil, t.TempDir(), false)
	step := catalog.Step{Verb: "http", Method: "POST", URL: srv.URL, Body: `{"a":1}`}
	run := func() Outcome { return r.Run(context.Background(), catalog.Component{}, step, map[string]string{}) }
	if o := run(); o.Status != Done || tries != 4 || last != `{"a":1}` {
		t.Errorf("%+v after %d tries, body %q", o, tries, last)
	}
	// one that never gets there fails, with its answer
	tries, busy, startingFor = 0, 1<<30, 20*time.Millisecond
	if o := run(); o.Status != Failed || tries < 2 {
		t.Errorf("%+v after %d tries", o, tries)
	}
	tries, r.NoWait = 0, true
	if o := run(); o.Status != Failed || tries != 1 {
		t.Errorf("no waiting: %+v after %d tries", o, tries)
	}
}
