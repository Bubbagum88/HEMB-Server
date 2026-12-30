package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// A job's copy of the setup goes to the real data folder: never from a test. Set once, as jobs outlive their test.
func init() { keepCopy = func(string) {} }

func testServer(t *testing.T) *Server {
	t.Helper()
	canInstall = func() (bool, string) { return false, "tests never install" }
	events.KeepIn("") // keep the test's events in memory only
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	key, err := LoadOrCreateKey(filepath.Join(dir, "web-key"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Catalog: cat, ConfigPath: filepath.Join(dir, "hemb.json"), Key: key,
		Sys: sysinfo.Info{Arch: "amd64", RAMMB: 4096, Flags: map[string]bool{"sse4_2": true, "popcnt": true, "ssse3": true, "cx16": true}, Hostname: "box"}}
	t.Cleanup(s.apply.jobs.Wait) // a job left running would touch the next test's settings
	return s
}

func do(h http.Handler, method, target, remote string, hdr map[string]string, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.RemoteAddr = remote
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestKeyIsKeptAndPrivate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "web-key")
	a, err := LoadOrCreateKey(p)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := LoadOrCreateKey(p)
	if a != b || len(a) < 40 {
		t.Fatalf("key changed or too short: %q %q", a, b)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode %v, want 0600", st.Mode().Perm())
	}
}

func TestGuard(t *testing.T) {
	s := testServer(t)
	h := s.guard(s.Handler())
	home := "192.168.1.20:5000"
	bearer := map[string]string{"Authorization": "Bearer " + s.Key}

	if w := do(h, "GET", "/api/setup", home, nil, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("no key: got %d, want 401", w.Code)
	}
	if w := do(h, "GET", "/", home, nil, ""); w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "Sign in") {
		t.Errorf("no key on the page: got %d, want the sign-in page", w.Code)
	}
	if w := do(h, "GET", "/api/setup", "8.8.8.8:5000", bearer, ""); w.Code != http.StatusForbidden {
		t.Errorf("outside client: got %d, want 403", w.Code)
	}
	if w := do(h, "GET", "/api/setup", home, map[string]string{"Authorization": "Bearer wrong"}, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("wrong key: got %d, want 401", w.Code)
	}
	if w := do(h, "GET", "/api/setup", home, bearer, ""); w.Code != http.StatusOK {
		t.Errorf("with key: got %d, want 200", w.Code)
	}

	// the link trades the key for a cookie and drops it from the address
	w := do(h, "GET", "/?key="+s.Key, home, nil, "")
	if w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "key=") {
		t.Fatalf("link: got %d to %q", w.Code, w.Header().Get("Location"))
	}
	c := w.Result().Cookies()
	if len(c) != 1 || !c[0].HttpOnly || c[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie: %+v", c)
	}
	cookie := map[string]string{"Cookie": c[0].Name + "=" + c[0].Value}
	if w := do(h, "GET", "/api/setup", home, cookie, ""); w.Code != http.StatusOK {
		t.Errorf("with cookie: got %d", w.Code)
	}

	// writes from another site are refused, as are non-JSON bodies
	post := map[string]string{"Cookie": cookie["Cookie"], "Origin": "http://evil.example", "Content-Type": "application/json"}
	if w := do(h, "POST", "/api/check", home, post, "{}"); w.Code != http.StatusForbidden {
		t.Errorf("cross-site POST: got %d, want 403", w.Code)
	}
	post["Origin"], post["Content-Type"] = "http://example.com", "text/plain"
	if w := do(h, "POST", "/api/check", home, post, "{}"); w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("form POST: got %d, want 415", w.Code)
	}

	// another HEMB asks /api/mesh during a reinstall, without the key
	if w := do(h, "GET", "/api/mesh", home, nil, ""); w.Code == http.StatusUnauthorized {
		t.Errorf("mesh needs no key")
	}
	// first visit with no config: the wizard
	if w := do(h, "GET", "/", home, bearer, ""); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/setup" {
		t.Errorf("no config: got %d to %q, want the wizard", w.Code, w.Header().Get("Location"))
	}
}

func TestApplyAnswers(t *testing.T) {
	s := testServer(t)
	cfg := config.Default().WithPath(s.ConfigPath)
	cfg.Components = []config.Instance{
		{ID: "plex", Host: "192.168.1.9"},                                       // connected, not installed: kept
		{ID: "navidrome", Install: true},                                        // installed, unticked: leaves the list
		{ID: "jellyfin", Install: true, Vars: map[string]string{"gpu": "none"}}, // kept with its options
	}
	var ans wizAnswers
	ans.Situation, ans.Apps = "fresh", []string{"jellyfin", "mealie", "not-a-thing"}
	ans.DataDir, ans.MediaDir = "/srv/hemb", "/srv/hemb/media"
	ans.Backups.Enabled, ans.Backups.Target, ans.Backups.Location = true, "share", "//desktop/HEMB-Backup"
	ans.Backups.Include = []string{"photos", "music"}
	ans.HA.Enabled, ans.HA.URL = true, "http://homeassistant.local:8123"

	got, err := s.applyAnswers(cfg, ans, "192.168.1.50:8780")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]config.Instance{}
	for _, in := range got.Components {
		ids[in.ID] = in
	}
	for _, want := range []string{"plex", "jellyfin", "mealie", "backrest", "home-assistant"} {
		if _, ok := ids[want]; !ok {
			t.Errorf("%s missing from %v", want, got.Components)
		}
	}
	if _, ok := ids["navidrome"]; ok {
		t.Error("unticked app is still in the config")
	}
	if _, ok := ids["not-a-thing"]; ok {
		t.Error("unknown app made it into the config")
	}
	if ids["jellyfin"].Vars["gpu"] != "none" {
		t.Error("jellyfin lost its options")
	}
	if p := ids["backrest"].Vars["backup_paths"]; p != "/media/photos, /media/music, /hemb-data" {
		t.Errorf("backup paths %q", p)
	}
	if p := ids["backrest"].Vars["backup_paths_json"]; p != `"/media/photos", "/media/music", "/hemb-data"` {
		t.Errorf("backup paths for Backrest's config %q", p)
	}
	if d := ids["backrest"].Vars["backup_dir"]; d != "/mnt/hemb-backup" {
		t.Errorf("a shared folder goes in /mnt/hemb-backup, got %q", d)
	}
	if ids["home-assistant"].Host != "homeassistant.local" || ids["home-assistant"].Install {
		t.Errorf("home assistant: %+v", ids["home-assistant"])
	}
	if got.ServerIP != "192.168.1.50" {
		t.Errorf("server ip %q, want the address the page was opened on", got.ServerIP)
	}
	if got.Home == nil || got.Home.Kind != "fresh" {
		t.Errorf("home %+v", got.Home)
	}

	ans.Backups.Target, ans.Backups.Location = "usb", "/media/usb-drive/"
	usb, err := s.applyAnswers(cfg, ans, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range usb.Components {
		if in.ID == "backrest" && (in.Vars["backup_dir"] != "/media/usb-drive" || in.Vars["backup_target"] != "usb") {
			t.Errorf("usb backup: %v", in.Vars)
		}
	}
	ans.Backups.Location = "usb-drive"
	if _, err := s.applyAnswers(cfg, ans, ""); err == nil {
		t.Error("a relative USB folder was accepted")
	}
	ans.Backups.Target = "share"

	ans.DataDir = "relative/path"
	if _, err := s.applyAnswers(cfg, ans, ""); err == nil {
		t.Error("a relative folder was accepted")
	}
}

func TestSetupSaveKeepsSecretsOutOfConfig(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	body := `{"situation":"fresh","apps":["jellyfin"],"data_dir":"/srv/hemb","media_dir":"/srv/hemb/media",
		"backups":{"enabled":true,"target":"usb","location":"/mnt/backup","include":["photos"]},
		"ha":{"enabled":true,"url":"http://ha.lan:8123","token":"tok-123"},"backup_password":"pw-abc-def"}`
	w := do(h, "POST", "/api/setup/save", "127.0.0.1:1", map[string]string{"Content-Type": "application/json"}, body)
	if w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	b, err := os.ReadFile(s.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "pw-abc-def") || strings.Contains(string(b), "tok-123") {
		t.Fatalf("a secret leaked into hemb.json:\n%s", b)
	}
	cfg, err := config.Load(s.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := cfg.Secret("backrest", "repo_password"); v != "pw-abc-def" {
		t.Errorf("backup password not saved beside the config: %q", v)
	}
	if cfg.Token() != "tok-123" {
		t.Errorf("HA token not saved: %q", cfg.Token())
	}
	// a second save must never replace the backup password the person already stored
	w = do(h, "POST", "/api/setup/save", "127.0.0.1:1", map[string]string{"Content-Type": "application/json"},
		strings.Replace(body, "pw-abc-def", "different", 1))
	if w.Code != http.StatusOK {
		t.Fatalf("second save: %d", w.Code)
	}
	if v, _ := cfg.Secret("backrest", "repo_password"); v != "pw-abc-def" {
		t.Errorf("backup password was replaced: %q", v)
	}
}

func TestLinks(t *testing.T) {
	l := Links("192.168.1.50:8780", "k/ey")
	if len(l) != 1 || l[0] != "http://192.168.1.50:8780/?key=k%2Fey" {
		t.Errorf("links %v", l)
	}
	if l := Links(":8780", "k"); len(l) == 0 || !strings.HasSuffix(l[len(l)-1], "localhost:8780/?key=k") {
		t.Errorf("all-interfaces links %v", l)
	}
}

func TestGuardJobTurnsCrashIntoFailedStep(t *testing.T) {
	var seen []ops.StepResult
	res := guardJob("apply", func() []ops.StepResult {
		var m map[string]int
		m["boom"]++ //nolint:staticcheck // a nil map write on purpose: the kind of bug that would end the program
		return nil
	}, func(sr ops.StepResult) { seen = append(seen, sr) })
	if len(res) != 1 || len(seen) != 1 || res[0].Outcome.Status != verbs.Failed || !strings.Contains(res[0].Outcome.Detail, "bug") {
		t.Fatalf("results %+v, progress %+v", res, seen)
	}
}

// After a restart the page says so once, and once the apps have had time, whether everything came back.
func TestNoteRestart(t *testing.T) {
	if _, err := os.Stat("/proc/sys/kernel/random/boot_id"); err != nil {
		t.Skip("no boot ID on this system")
	}
	s := testServer(t)
	cfg := config.Default().WithPath(s.ConfigPath)
	settled := ops.Report{Recovery: &ops.Recovery{UpSec: 3600}}
	s.noteRestart(context.Background(), cfg, settled) // first run: just remembers this boot
	bootFile := filepath.Join(filepath.Dir(s.ConfigPath), "state", "boot.json")
	if err := os.WriteFile(bootFile, []byte(`{"boot_id":"an-earlier-boot","reported":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	texts := func() string {
		var out []string
		for _, e := range events.Recent(10) {
			out = append(out, e.Text)
		}
		return strings.Join(out, "\n")
	}
	down := ops.Report{Recovery: &ops.Recovery{UpSec: 60, Settling: true},
		Nodes: []ops.NodeStatus{{Name: "Jellyfin", Local: true, Checked: true}}}
	s.noteRestart(context.Background(), cfg, down)
	if got := texts(); !strings.Contains(got, "started again") || strings.Contains(got, "still not back") {
		t.Fatalf("while settling, only the restart is noted:\n%s", got)
	}
	down.Recovery.Settling = false
	s.noteRestart(context.Background(), cfg, down)
	if got := texts(); !strings.Contains(got, "still not back: Jellyfin") {
		t.Fatalf("after settling:\n%s", got)
	}
	s.noteRestart(context.Background(), cfg, down)
	if n := strings.Count(texts(), "still not back"); n != 1 {
		t.Errorf("the summary is written once, got %d", n)
	}
}
