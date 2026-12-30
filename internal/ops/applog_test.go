package ops

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// A failed install comes with the app's own last log lines, without its passwords, and with what they mean.
func TestFailedStepBringsTheAppsLog(t *testing.T) {
	old := logWait
	logWait = time.Millisecond
	defer func() { logWait = old }()
	n := &engine.Node{Component: catalog.Component{ID: "jellyfin", Name: "Jellyfin", Install: []catalog.Step{{Verb: "install"}}}}
	var asked string
	r := verbs.New(nil, t.TempDir(), false)
	r.Exec = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		asked = strings.Join(args, " ")
		return []byte("jellyfin-1  | login with s3cret-pass\njellyfin-1  | no space left on device\n"), nil
	}
	vars := map[string]string{engine.SecretKey("PW"): "s3cret-pass"}
	o := withLog(context.Background(), r, n, vars, verbs.Outcome{Status: verbs.Failed, Detail: "connection refused"})
	if !strings.Contains(asked, "-p hemb-jellyfin logs") || strings.Contains(o.Log, "s3cret") || !strings.Contains(o.Log, "login with (hidden)") || !strings.HasPrefix(o.Text, "The disk is full") {
		t.Errorf("%s: %+v", asked, o)
	}
	if got := WithoutLogs([]StepResult{{"jellyfin", "x", o}}); got[0].Outcome.Log != "" || o.Log == "" {
		t.Error("the log goes to disk")
	}
	asked = ""
	if o := withLog(context.Background(), r, n, vars, verbs.Outcome{Status: verbs.Done}); asked != "" || o.Log != "" {
		t.Error("read the log of a step that worked")
	}
	r.Exec = func(context.Context, string, ...string) ([]byte, error) {
		return []byte("no such project"), errors.New("exit 1")
	}
	if o := withLog(context.Background(), r, n, vars, verbs.Outcome{Status: verbs.Failed}); o.Log != "" {
		t.Errorf("log: %q", o.Log)
	}
}

func TestExplain(t *testing.T) {
	c := catalog.Component{ID: "jellyfin", Name: "Jellyfin"}
	for text, want := range map[string]string{
		"Bind for 0.0.0.0:8096 failed: port is already allocated":                               "Port 8096 is used",
		"failed to bind host port 0.0.0.0:8096/tcp: address already in use":                     "Port 8096 is used",
		"failed to bind host port for 0.0.0.0:8096:172.18.0.2:8096/tcp: address already in use": "Port 8096 is used",
		"listen: address already in use":                                                        "A port Jellyfin needs is",
		"toomanyrequests: You have reached your unauthenticated pull rate limit":                "Docker Hub limits",
		"no matching manifest for linux/arm/v7 in the manifest list entries":                    "Jellyfin isn't made for",
		"dial tcp: lookup ghcr.io: Temporary failure in name resolution":                        "This machine couldn't look up",
		"something nobody has seen before":                                                      "",
	} {
		if got := explain(c, text); !strings.HasPrefix(got, want) || (want == "") != (got == "") {
			t.Errorf("%s: %q", text, got)
		}
	}
}
