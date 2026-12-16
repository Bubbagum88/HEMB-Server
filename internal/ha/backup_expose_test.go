package ha_test

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ha/hatest"
)

func dialFake(t *testing.T, h *hatest.HA) (*ha.Client, *ha.WS, context.Context) {
	t.Helper()
	fake := hatest.Start(t, h)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	c := ha.New(fake.URL, hatest.Token)
	ws, err := c.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	return c, ws, ctx
}

func TestEnsureBackup(t *testing.T) {
	fake := &hatest.HA{Backups: []map[string]any{{"backup_id": "x1", "name": "Before HEMB 2026-11-01", "date": "2026-11-01T10:00:00Z"}}}
	_, ws, ctx := dialFake(t, fake)

	// one by that name exists: left as it is
	b, made, err := ws.EnsureBackup(ctx, "Before HEMB 2026-11-01", time.Millisecond)
	if err != nil || made || b.ID != "x1" {
		t.Fatalf("existing backup: %+v made=%v err=%v", b, made, err)
	}
	// a new one goes to Home Assistant's own disk and is waited for
	b, made, err = ws.EnsureBackup(ctx, "Before HEMB 2026-12-16", time.Millisecond)
	if err != nil || !made || b.Name != "Before HEMB 2026-12-16" {
		t.Fatalf("new backup: %+v made=%v err=%v", b, made, err)
	}
	if agent, err := ws.LocalBackupAgent(ctx); err != nil || agent != "backup.local" {
		t.Errorf("local agent %q %v", agent, err)
	}
	list, err := ws.Backups(ctx)
	if err != nil || len(list) != 2 {
		t.Errorf("backups %+v %v", list, err)
	}
	if fake.Changed() {
		t.Error("making a backup doesn't count as changing Home Assistant's setup")
	}
}

func TestEnsureBackupFails(t *testing.T) {
	_, ws, ctx := dialFake(t, &hatest.HA{BackupErr: "upload_failed"})
	_, made, err := ws.EnsureBackup(ctx, "Before HEMB", time.Millisecond)
	if err == nil || made || !strings.Contains(err.Error(), "upload_failed") {
		t.Errorf("made=%v err=%v", made, err)
	}
}

func TestPruneBackups(t *testing.T) {
	fake := &hatest.HA{Backups: []map[string]any{
		{"backup_id": "h1", "name": "HEMB before change", "date": "2026-12-01T10:00:00Z"},
		{"backup_id": "h3", "name": "HEMB before change", "date": "2026-12-03T10:00:00Z"},
		{"backup_id": "h2", "name": "HEMB before change", "date": "2026-12-02T10:00:00Z"},
		{"backup_id": "p1", "name": "Weekly (the family's own)", "date": "2026-11-01T10:00:00Z"},
	}}
	_, ws, ctx := dialFake(t, fake)
	n, err := ws.PruneBackups(ctx, "HEMB ", 2)
	if err != nil || n != 1 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	var left []string
	for _, b := range fake.Backups {
		left = append(left, b["backup_id"].(string))
	}
	if !reflect.DeepEqual(left, []string{"h3", "h2", "p1"}) {
		t.Errorf("left %v: the oldest of HEMB's goes, the newest two and the family's own stay", left)
	}
	if n, err := ws.PruneBackups(ctx, "HEMB ", 2); err != nil || n != 0 {
		t.Errorf("again: %d %v", n, err)
	}
}

func TestExposure(t *testing.T) {
	fake := &hatest.HA{
		Entities: []map[string]any{
			{"entity_id": "media_player.living_room", "platform": "jellyfin"},
			{"entity_id": "media_player.bedroom", "platform": "jellyfin"},
			{"entity_id": "media_player.old_tv", "platform": "jellyfin", "disabled_by": "user"},
			{"entity_id": "sensor.jellyfin_active_clients", "platform": "jellyfin"},
			{"entity_id": "media_player.kitchen", "platform": "cast"},
			{"entity_id": "button.tv_identify", "platform": "webostv"},
			{"entity_id": "button.tv_restart", "platform": "webostv"},
		},
		Exposed: map[string]map[string]bool{"media_player.bedroom": {ha.Assist: true}, "media_player.kitchen": {"cloud.alexa": true}},
	}
	_, ws, ctx := dialFake(t, fake)

	ids, err := ws.IntegrationEntities(ctx, "jellyfin", "media_player")
	if err != nil || !reflect.DeepEqual(ids, []string{"media_player.bedroom", "media_player.living_room"}) {
		t.Fatalf("jellyfin players %v %v (a disabled one and a sensor are left out)", ids, err)
	}
	changed, err := ws.EnsureExposed(ctx, ha.Assist, ids)
	if err != nil || !reflect.DeepEqual(changed, []string{"media_player.living_room"}) {
		t.Errorf("expose: changed %v %v (bedroom was exposed already)", changed, err)
	}
	if changed, err := ws.EnsureExposed(ctx, ha.Assist, ids); err != nil || changed != nil {
		t.Errorf("second time changes nothing: %v %v", changed, err)
	}
	got, _ := ws.Exposed(ctx, ha.Assist)
	if !got["media_player.living_room"] || !got["media_player.bedroom"] || got["media_player.kitchen"] {
		t.Errorf("exposed to Assist: %v (kitchen is exposed to Alexa only)", got)
	}

	buttons, err := ws.MatchingEntities(ctx, "webostv", []string{"button.*_identify"})
	if err != nil || !reflect.DeepEqual(buttons, []string{"button.tv_identify"}) {
		t.Errorf("matching %v %v", buttons, err)
	}
	fake.Mu.Lock()
	fake.Exposed["button.tv_identify"] = map[string]bool{ha.Assist: true}
	fake.Mu.Unlock()
	hidden, err := ws.EnsureHidden(ctx, ha.Assist, buttons)
	if err != nil || !reflect.DeepEqual(hidden, []string{"button.tv_identify"}) {
		t.Errorf("hide: %v %v", hidden, err)
	}
	if hidden, err := ws.EnsureHidden(ctx, ha.Assist, buttons); err != nil || hidden != nil {
		t.Errorf("second hide changes nothing: %v %v", hidden, err)
	}
}

func TestInternalURLAndConfig(t *testing.T) {
	fake := &hatest.HA{InternalURL: "http://192.168.1.53:8123"}
	c, _, ctx := dialFake(t, fake)
	if u, err := c.InternalURL(ctx); err != nil || u != "http://192.168.1.53:8123" {
		t.Errorf("internal url %q %v", u, err)
	}
	if err := c.SetInternalURL(ctx, "http://192.168.1.60:8123"); err != nil {
		t.Fatal(err)
	}
	if u, _ := c.InternalURL(ctx); u != "http://192.168.1.60:8123" {
		t.Errorf("after set: %q", u)
	}
	if valid, _, err := c.CheckConfig(ctx); err != nil || !valid {
		t.Errorf("check config: %v %v", valid, err)
	}
	fake.Mu.Lock()
	fake.ConfigErr = "Invalid config for 'automation' at automations.yaml, line 3"
	fake.Mu.Unlock()
	if valid, errs, err := c.CheckConfig(ctx); err != nil || valid || !strings.Contains(errs, "automations.yaml") {
		t.Errorf("broken config: %v %q %v", valid, errs, err)
	}
	if err := c.ReloadAll(ctx); err != nil || fake.Reloads != 1 {
		t.Errorf("reload: %v, %d reloads", err, fake.Reloads)
	}
	if !c.HasToken() || ha.New(fake.URL, "").HasToken() {
		t.Error("HasToken")
	}
	if err := ha.New(fake.URL, "wrong").Ping(ctx); err == nil || !strings.Contains(err.Error(), "refused HEMB's token") {
		t.Errorf("wrong token: %v", err)
	}
}

func TestSameURL(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"http://ha.lan:8123", "HTTP://HA.lan:8123/", true},
		{"http://ha.lan:80", "http://ha.lan", true},
		{"https://ha.lan:443/", "https://ha.lan", true},
		{"http://ha.lan:8123", "http://ha.lan:8124", false},
		{"http://192.168.1.53:8123", "http://192.168.1.60:8123", false},
	} {
		if got := ha.SameURL(tc.a, tc.b); got != tc.same {
			t.Errorf("SameURL(%q, %q) = %v", tc.a, tc.b, got)
		}
	}
}
