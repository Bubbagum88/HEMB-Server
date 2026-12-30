package verbs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestComposeUpRetriesPassingFailures(t *testing.T) {
	old, oldBusy := ComposeRetry, BusyRetry
	ComposeRetry = []time.Duration{time.Millisecond, time.Millisecond}
	BusyRetry = ComposeRetry
	defer func() { ComposeRetry, BusyRetry = old, oldBusy }()
	r := New(nil, t.TempDir(), false)
	for _, c := range []struct {
		name    string
		answers []string // "" = success
		calls   int
		ok      bool
		detail  string
	}{
		{"a pull that blinked", []string{"Error response from daemon: Get \"https://registry-1.docker.io/v2/\": net/http: TLS handshake timeout", ""}, 2, true, ""},
		{"DNS not up yet after a power cut", []string{"dial tcp: lookup ghcr.io: Temporary failure in name resolution", "toomanyrequests: rate limit", ""}, 3, true, ""},
		{"a wrong image", []string{"manifest for x:latest not found: manifest unknown"}, 1, false, "manifest unknown"},
		{"a busy registry gets longer", []string{"toomanyrequests: retry-after: 1s", "toomanyrequests: retry-after: 1s", "toomanyrequests: retry-after: 1s", ""}, 4, true, ""},
		{"a registry that stays busy", []string{"toomanyrequests", "toomanyrequests", "toomanyrequests", "toomanyrequests", "toomanyrequests", ""}, 5, false, ""},
		{"the network stays down", []string{"i/o timeout", "i/o timeout", "i/o timeout", ""}, 3, false, "(tried 3 times)"},
	} {
		calls := 0
		r.Exec = func(context.Context, string, ...string) ([]byte, error) {
			a := c.answers[calls]
			calls++
			if a == "" {
				return nil, nil
			}
			return []byte(a), errors.New("exit status 1")
		}
		out, tries, err := r.composeUp(context.Background(), []string{"compose", "up"})
		if calls != c.calls || tries != c.calls || (err == nil) != c.ok {
			t.Errorf("%s: %d calls, %d tries, %v", c.name, calls, tries, err)
		}
		if !c.ok && c.detail == "manifest unknown" && !strings.Contains(string(out), c.detail) {
			t.Errorf("%s: %s", c.name, out)
		}
	}
}
