package verbs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// A changed secret in .env stops the app and starts every service again (--force-recreate), so a one-off login
// container writes the new login while the program is stopped; an unchanged .env starts nothing again. A power
// cut between writing .env and starting still recreates on the next run.
func TestChangedSecretRecreates(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cat.Get("qbittorrent")
	var step catalog.Step
	for _, s := range c.Install {
		if s.Verb == "install" {
			step = s
		}
	}
	p := engine.Build(config.Default(), cat, sysinfo.Info{})
	vars := p.Vars(&engine.Node{Instance: config.Instance{ID: c.ID, Install: true}, Component: c}, nil, nil)
	r := New(nil, t.TempDir(), false)
	var calls []string
	fail := false
	r.Exec = func(ctx context.Context, bin string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		if fail && strings.Contains(strings.Join(args, " "), " up ") {
			return []byte("power cut"), os.ErrClosed
		}
		return nil, nil
	}
	up := func(pw string) string {
		calls = nil
		vars[engine.SecretKey("QBT_WEBUI_PASSWORD")] = pw
		r.Run(context.Background(), c, step, vars)
		return strings.Join(calls, "\n")
	}
	if got := up("one"); strings.Contains(got, "force-recreate") || strings.Contains(got, " stop") {
		t.Fatalf("first install: %s", got)
	}
	if got := up("one"); strings.Contains(got, "force-recreate") {
		t.Fatalf("nothing changed: %s", got)
	}
	got := up("two")
	if !strings.Contains(got, "--force-recreate") || !strings.HasSuffix(strings.Split(got, "\n")[0], " stop") {
		t.Fatalf("a new password should stop, then recreate:\n%s", got)
	}
	// cut off after .env was written: the next run (same .env) still recreates, once
	fail = true
	up("three")
	fail = false
	if got := up("three"); !strings.Contains(got, "--force-recreate") {
		t.Fatalf("after a cut-off start: %s", got)
	}
	if got := up("three"); strings.Contains(got, "force-recreate") {
		t.Fatalf("recreated again: %s", got)
	}
}

func TestSentSecretFingerprints(t *testing.T) {
	SentFile = filepath.Join(t.TempDir(), "secrets-sent.json")
	defer func() { SentFile = "" }()
	secret := map[string]bool{"password": true}
	key := "sonarr>qbittorrent|/downloadclient|name qBittorrent"
	if d := changedSecrets(key, map[string]string{"password": "a"}, secret); d != nil {
		t.Fatalf("nothing sent yet: %v", d)
	}
	noteSent(key, map[string]string{"password": "a"}, secret)
	if d := changedSecrets(key, map[string]string{"password": "a"}, secret); d != nil {
		t.Fatalf("same password: %v", d)
	}
	d := changedSecrets(key, map[string]string{"password": "b"}, secret)
	if len(d) != 1 || strings.Contains(d[0], "b") && strings.Contains(d[0], "\"b\"") {
		t.Fatalf("new password: %v", d)
	}
	if b, _ := os.ReadFile(SentFile); strings.Contains(string(b), `"a"`) {
		t.Fatal("the file holds a password")
	}
	if st, _ := os.Stat(SentFile); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
}
