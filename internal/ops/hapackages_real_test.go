package ops

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// TestRealHAPackages installs every package into a real Home Assistant whose config folder this machine can
// write, when one is named (its configuration.yaml must include the packages folder):
// HEMB_TEST_HA_URL=http://127.0.0.1:8123 HEMB_TEST_HA_TOKEN_FILE=path HEMB_TEST_HA_CONFIG_DIR=dir go test ./internal/ops -run RealHA
// It backs Home Assistant up first (as apply does), copies, checks and reloads, then runs again and expects no change.
func TestRealHAPackages(t *testing.T) {
	haURL, tokFile, dir := os.Getenv("HEMB_TEST_HA_URL"), os.Getenv("HEMB_TEST_HA_TOKEN_FILE"), os.Getenv("HEMB_TEST_HA_CONFIG_DIR")
	if haURL == "" || tokFile == "" || dir == "" {
		t.Skip("set HEMB_TEST_HA_URL, HEMB_TEST_HA_TOKEN_FILE and HEMB_TEST_HA_CONFIG_DIR to test against a real Home Assistant")
	}
	tok, err := os.ReadFile(tokFile)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(haURL)
	cfg := config.Default()
	cfg.HA = config.HomeAssistant{URL: haURL, ConfigDir: dir, Packages: []string{"*"}}
	cfg.Components = []config.Instance{{ID: "home-assistant", Host: u.Hostname(), Vars: map[string]string{"port": u.Port()}}}
	run := func() *StepResult {
		res := Apply(context.Background(), plan(t, cfg, 0), verbs.New(ha.New(haURL, strings.TrimSpace(string(tok))), t.TempDir(), false), nil)
		for _, r := range res {
			t.Logf("%s: %s: %s %s", r.Component, r.Label, r.Outcome.Status, r.Outcome.Detail)
		}
		return stepNamed(res, "packages")
	}
	if s := run(); s == nil || s.Outcome.Status != verbs.Done {
		t.Fatalf("first apply: %+v", s)
	}
	if s := run(); s == nil || !strings.Contains(s.Outcome.Detail, "already current") {
		t.Fatalf("second apply: %+v", s)
	}
}
