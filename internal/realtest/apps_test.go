package realtest

import (
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

// TestRealApps installs each home's real apps and connects them, then does what happens to a home over time: apply
// again, a restart, every app removed and added back, every app's data lost. After each, the apps must answer, be
// connected exactly once, and HEMB must still hold the same passwords. One home at a time:
//
//	sudo HEMB_TEST_APPS=1 go test ./internal/realtest -run TestRealApps/voice -v -timeout 60m
//
// HEMB_TEST_SKIP_APPS=immich,mealie leaves apps out (an image this machine can't download).
func TestRealApps(t *testing.T) {
	if os.Getenv("HEMB_TEST_APPS") == "" {
		t.Skip("set HEMB_TEST_APPS=1 to install real apps with the Docker on this machine")
	}
	for name, h := range homes {
		t.Run(name, func(t *testing.T) { live(t, h.without(strings.Split(os.Getenv("HEMB_TEST_SKIP_APPS"), ",")...)) })
	}
}

func live(t *testing.T, h home) {
	m := newMachine(t, h)
	ok := t.Run("install", func(t *testing.T) {
		m.apply(t, false)
		m.firstRun(t)
		m.apply(t, true)
		m.healthy(t)
		m.linked(t)
	})
	if !ok {
		return // nothing to repeat on
	}
	t.Run("home assistant client", func(t *testing.T) {
		// the tests of HEMB's Home Assistant client that need a real one: voice pipelines and backups
		cmd := exec.Command("go", "test", "../ha", "-run", "TestRealHomeAssistant", "-count=1", "-v")
		cmd.Env = append(os.Environ(), "HEMB_TEST_HA_URL="+m.cfg.HA.URL, "HEMB_TEST_HA_TOKEN_FILE="+m.cfg.TokenPath())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%v\n%s", err, out)
		}
	})
	t.Run("apply again", func(t *testing.T) {
		before, secrets := m.running(t), m.secrets(t)
		m.apply(t, true)
		if after := m.running(t); !reflect.DeepEqual(before, after) {
			t.Errorf("an apply with nothing to do touched the containers:\nbefore %v\nafter  %v", before, after)
		}
		m.sameSecrets(t, secrets)
		m.healthy(t)
		m.linked(t)
	})
	t.Run("restart", func(t *testing.T) {
		m.restart(t)
		m.healthy(t) // by themselves, before any apply
		m.linked(t)
		m.apply(t, true)
		m.linked(t)
	})
	for _, a := range h.apps {
		if a.ID == hub {
			continue // without Home Assistant there is nothing to look at; its account is the person's
		}
		ok := t.Run("reinstall "+a.ID, func(t *testing.T) {
			secrets := m.secrets(t)
			if out, err := m.run(t, "remove", a.ID, "--yes"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			m.now = h.afterRemoving(a.ID)
			defer func() { m.now = h }()
			m.healthy(t)
			m.linked(t)
			m.putBack(t, a)
			m.now = h
			m.apply(t, true)
			m.sameSecrets(t, secrets)
			m.healthy(t)
			m.linked(t)
		})
		if !ok { // so one app's trouble isn't every later app's too
			_, _ = m.run(t, "add", a.ID)
			_, _ = m.run(t, "apply")
		}
	}
	for _, a := range h.apps {
		if a.ID == hub {
			continue
		}
		if !t.Run("lost data "+a.ID, func(t *testing.T) {
			m.loseData(t, a.ID)
			m.apply(t, true)
			m.healthy(t)
			m.linked(t)
		}) {
			return // every later apply would trip over the same app
		}
	}
}
