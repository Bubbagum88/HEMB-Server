package web

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

var jsonHdr = map[string]string{"Content-Type": "application/json"}

func decode(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("not JSON (%d): %s", w.Code, w.Body.String())
	}
	return m
}

func saveConfig(t *testing.T, s *Server, comps ...config.Instance) config.Config {
	t.Helper()
	cfg := config.Default().WithPath(s.ConfigPath)
	cfg.Components = comps
	if err := cfg.Save(s.ConfigPath); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestHomeClient(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:1": true, "[::1]:1": true, "192.168.1.20:5000": true, "10.0.0.5:1": true, "172.16.0.9:1": true,
		"169.254.10.1:1": true, "[fe80::1]:1": true, "[::ffff:192.168.1.5]:1": true, "[fd00::5]:1": true,
		"8.8.8.8:1": false, "[2001:4860::8888]:1": false, "100.64.0.1:1": false, "nonsense": false, "192.168.1.20": true,
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = addr
		if got := homeClient(r); got != want {
			t.Errorf("homeClient(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestSameOrigin(t *testing.T) {
	cases := []struct {
		origin, fetchSite string
		want              bool
	}{
		{"", "", true},            // not a browser (curl, a script on the server)
		{"", "same-origin", true}, // a browser on this page
		{"", "cross-site", false}, // a browser on another site that left out Origin
		{"http://box.lan:8780", "", true},
		{"http://evil.example", "", false},
		{"http://box.lan:9999", "", false}, // another port is another origin
		{"::not a url", "", false},
	}
	for _, c := range cases {
		r := httptest.NewRequest("POST", "http://box.lan:8780/api/check", nil)
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.fetchSite != "" {
			r.Header.Set("Sec-Fetch-Site", c.fetchSite)
		}
		if got := sameOrigin(r); got != c.want {
			t.Errorf("sameOrigin(origin %q, fetch-site %q) = %v, want %v", c.origin, c.fetchSite, got, c.want)
		}
	}
}

func TestGuardHeadersAndRemote(t *testing.T) {
	s := testServer(t)
	h := s.guard(s.Handler())
	w := do(h, "GET", "/api/setup", "8.8.8.8:1", nil, "")
	for k, v := range map[string]string{"X-Frame-Options": "DENY", "X-Content-Type-Options": "nosniff",
		"Referrer-Policy": "no-referrer", "Cache-Control": "no-store"} {
		if got := w.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q (set even on refusals)", k, got, v)
		}
	}
	// AllowRemote lets outside clients reach the page, but they still need the key
	s.AllowRemote = true
	if w := do(h, "GET", "/api/setup", "8.8.8.8:1", nil, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("remote without key: %d, want 401", w.Code)
	}
	if w := do(h, "GET", "/api/setup", "8.8.8.8:1", map[string]string{"Authorization": "Bearer " + s.Key}, ""); w.Code != http.StatusOK {
		t.Errorf("remote with key: %d, want 200", w.Code)
	}
	// a wrong key in the link shows the sign-in page with a note, and sets no cookie
	s.AllowRemote = false
	w = do(h, "GET", "/?key=wrong", "192.168.1.2:1", nil, "")
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "match. Run hemb link") || len(w.Result().Cookies()) != 0 {
		t.Errorf("wrong link key: %d %v", w.Code, w.Result().Cookies())
	}
	// a server with no key lets nobody in
	s.Key = ""
	if w := do(h, "GET", "/api/setup", "127.0.0.1:1", map[string]string{"Authorization": "Bearer "}, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("empty key: %d, want 401", w.Code)
	}
}

func TestPages(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	if w := do(h, "GET", "/setup", "127.0.0.1:1", nil, ""); w.Code != http.StatusOK ||
		!strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || w.Header().Get("Content-Security-Policy") == "" {
		t.Errorf("/setup: %d %v", w.Code, w.Header())
	}
	if w := do(h, "GET", "/nope", "127.0.0.1:1", nil, ""); w.Code != http.StatusNotFound {
		t.Errorf("/nope: %d, want 404", w.Code)
	}
	if w := do(h, "GET", "/api/mesh", "127.0.0.1:1", nil, ""); w.Code != http.StatusNotFound {
		t.Errorf("mesh before setup: %d, want 404", w.Code)
	}
	saveConfig(t, s, config.Instance{ID: "jellyfin", Install: true})
	if w := do(h, "GET", "/", "127.0.0.1:1", nil, ""); w.Code != http.StatusOK {
		t.Errorf("/ after setup: %d, want the dashboard", w.Code)
	}
	w := do(h, "GET", "/api/mesh", "127.0.0.1:1", nil, "")
	m := decode(t, w)
	if m["machine"] != "box" {
		t.Errorf("mesh machine %v", m["machine"])
	}
	if c, ok := m["config"].(map[string]any); !ok || len(c["components"].([]any)) != 1 {
		t.Errorf("mesh config %v", m["config"])
	}
	for _, p := range []string{"/api/setup/test", "/api/setup/ha", "/api/setup/save", "/api/setup/draft", "/api/setup/voice", "/api/apps/add", "/api/check"} {
		if w := do(h, "GET", p, "127.0.0.1:1", nil, ""); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s: %d, want 405", p, w.Code)
		}
	}
}

func TestSetupInfo(t *testing.T) {
	s := testServer(t)
	s.Sys.Arch = "arm" // immich needs amd64 or arm64
	s.Sys.RAMMB = 2048
	h := s.Handler()
	m := decode(t, do(h, "GET", "/api/setup", "127.0.0.1:1", nil, ""))
	if m["configured"] != false || m["can_install"] != false || m["why_not"] == "" {
		t.Errorf("first visit: configured=%v can_install=%v why=%v", m["configured"], m["can_install"], m["why_not"])
	}
	// The test machine isn't read (Probed false), so the typical mini PC; Home Assistant Cloud isn't offered unasked.
	vr := m["voice"].(map[string]any)
	if vr["suggested"] != "mini-pc" || fmt.Sprint(vr["offered"]) == "" || strings.Contains(fmt.Sprint(vr["offered"]), "cloud") {
		t.Errorf("voice recommendation %v", vr)
	}
	ans := m["answers"].(map[string]any)
	if ans["situation"] != "fresh" || ans["backups"].(map[string]any)["enabled"] != true {
		t.Errorf("first-visit answers %v", ans)
	}
	apps := map[string]map[string]any{}
	for _, a := range m["apps"].([]any) {
		app := a.(map[string]any)
		apps[app["id"].(string)] = app
	}
	if _, ok := apps["kodi"]; ok {
		t.Error("the wizard offers an app HEMB can't install")
	}
	if apps["immich"]["blocked"] != true {
		t.Errorf("immich on arm: %v", apps["immich"])
	}
	if apps["immich"]["fit"] != "doesn't run on this kind of processor" {
		t.Errorf("immich fit %v", apps["immich"]["fit"])
	}
	if apps["jellyfin"]["blocked"] == true {
		t.Errorf("jellyfin blocked: %v", apps["jellyfin"])
	}
	needs, _ := apps["duplicati"]["needs"].([]any)
	if len(needs) != 1 || needs[0].(map[string]any)["name"] != "web_password" || needs[0].(map[string]any)["set"] != false {
		t.Errorf("duplicati needs %v (generated secrets must not be asked)", apps["duplicati"]["needs"])
	}
	if notes, _ := m["notes"].([]any); len(notes) == 0 || !strings.Contains(notes[0].(string), "2048 MB") {
		t.Errorf("low-memory note missing: %v", m["notes"])
	}

	// after setup the answers come back from the config, without secrets
	cfg := saveConfig(t, s,
		config.Instance{ID: "jellyfin", Install: true},
		config.Instance{ID: "home-assistant", Host: "ha.lan"},
		config.Instance{ID: "backrest", Install: true, Vars: map[string]string{"backup_target": "usb", "backup_location": "/mnt/usb", "backup_include": "music,tv"}},
	)
	cfg.Home = &config.Home{Kind: "existing"}
	_ = cfg.Save(s.ConfigPath)
	_ = cfg.SetSecret("backrest", "repo_password", "pw-abc-def")
	w := do(h, "GET", "/api/setup", "127.0.0.1:1", nil, "")
	if strings.Contains(w.Body.String(), "pw-abc-def") {
		t.Fatal("the backup password was sent to the page")
	}
	m = decode(t, w)
	ans = m["answers"].(map[string]any)
	b := ans["backups"].(map[string]any)
	if m["configured"] != true || ans["situation"] != "existing" || m["backup_password_set"] != true {
		t.Errorf("configured answers: %v", m)
	}
	if b["target"] != "usb" || b["location"] != "/mnt/usb" || len(b["include"].([]any)) != 2 {
		t.Errorf("backups %v", b)
	}
	if ans["ha"].(map[string]any)["enabled"] != true {
		t.Errorf("ha %v", ans["ha"])
	}
	if a, _ := ans["apps"].([]any); len(a) != 1 || a[0] != "jellyfin" {
		t.Errorf("apps %v (backrest and HA have their own steps)", ans["apps"])
	}

	// a broken config is reported, not replaced
	_ = os.WriteFile(s.ConfigPath, []byte("{"), 0o600)
	if w := do(h, "GET", "/api/setup", "127.0.0.1:1", nil, ""); w.Code != http.StatusInternalServerError {
		t.Errorf("broken config: %d, want 500", w.Code)
	}
}

// listen gives a local port that accepts connections, for the connection tests.
func listen(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestConnectionTest(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	post := func(body string) *httptest.ResponseRecorder {
		return do(h, "POST", "/api/setup/test", "127.0.0.1:1", jsonHdr, body)
	}
	// which computer and port each kind of address means
	cases := []struct {
		kind, to, host string
		port           float64
	}{
		{"share", `//127.0.0.1/HEMB-Backup`, "127.0.0.1", 445},
		{"share", `\\127.0.0.1\HEMB-Backup`, "127.0.0.1", 445},
		{"sftp", "backup@127.0.0.1:/srv/backup", "127.0.0.1", 22},
		{"sftp", "sftp://127.0.0.1/srv/backup", "127.0.0.1", 22},
		{"ha", "http://127.0.0.1", "127.0.0.1", 8123},
	}
	for _, c := range cases {
		b, _ := json.Marshal(map[string]string{"kind": c.kind, "to": c.to})
		m := decode(t, post(string(b)))
		if m["host"] != c.host || m["port"] != c.port {
			t.Errorf("%s %q: tested %v:%v, want %s:%v", c.kind, c.to, m["host"], m["port"], c.host, c.port)
		}
	}
	// an address that answers
	port := listen(t)
	m := decode(t, post(`{"kind":"ha","to":"http://127.0.0.1:`+strconv.Itoa(port)+`"}`))
	if m["ok"] != true || m["port"] != float64(port) {
		t.Errorf("open port: %v", m)
	}
	for _, body := range []string{`{"kind":"share","to":"//"}`, `{"kind":"sftp","to":"user@ :/x"}`, `{"kind":"ha","to":"not a url"}`} {
		if m := decode(t, post(body)); m["ok"] != false || m["detail"] == "" {
			t.Errorf("%s: %v", body, m)
		}
	}
	if w := post(`{"kind":"ssh","to":"x"}`); w.Code != http.StatusBadRequest {
		t.Errorf("unknown kind: %d, want 400 (it isn't a general port scanner)", w.Code)
	}
	if w := post(`{`); w.Code != http.StatusBadRequest {
		t.Errorf("bad JSON: %d", w.Code)
	}
}

func TestHATest(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	var gotAuth string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/api/" || gotAuth != "Bearer good-token" {
			http.Error(w, "401: Unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"message":"API running."}`))
	}))
	defer fake.Close()
	post := func(body string) map[string]any {
		return decode(t, do(h, "POST", "/api/setup/ha", "127.0.0.1:1", jsonHdr, body))
	}
	if m := post(`{"url":"ftp://ha","token":"x"}`); m["ok"] != false || !strings.Contains(m["detail"].(string), "homeassistant.local") {
		t.Errorf("bad url: %v", m)
	}
	if m := post(`{"url":"` + fake.URL + `"}`); m["ok"] != false || !strings.Contains(m["detail"].(string), "token") {
		t.Errorf("no token: %v", m)
	}
	if m := post(`{"url":"` + fake.URL + `","token":" good-token "}`); m["ok"] != true {
		t.Errorf("good token: %v (sent %q)", m, gotAuth)
	}
	if m := post(`{"url":"` + fake.URL + `","token":"bad-token"}`); m["ok"] != false {
		t.Errorf("bad token: %v", m)
	}
	// with no token typed, the saved one is used
	cfg := saveConfig(t, s)
	if err := os.WriteFile(cfg.TokenPath(), []byte("good-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if m := post(`{"url":"` + fake.URL + `"}`); m["ok"] != true {
		t.Errorf("saved token: %v", m)
	}
}

func TestDrives(t *testing.T) {
	s := testServer(t)
	m := decode(t, do(s.Handler(), "GET", "/api/setup/drives", "127.0.0.1:1", nil, ""))
	drives, ok := m["drives"].([]any)
	if !ok {
		t.Fatalf("drives should be a list, even an empty one: %v", m)
	}
	for _, d := range drives {
		p := d.(string)
		if (filepath.Dir(p) != "/media" && filepath.Dir(p) != "/mnt") || strings.Count(p, "/") != 2 {
			t.Errorf("%q isn't one level under /media or /mnt", p)
		}
	}
}

func TestSaveOnlyKnownSecrets(t *testing.T) {
	s := testServer(t)
	body := `{"situation":"fresh","apps":["duplicati"],"data_dir":"/srv/hemb","media_dir":"/srv/hemb/media",
		"secrets":{"duplicati.web_password":"web-pw-1","duplicati.settings_key":"gen-1","nope.thing":"x","duplicati.backup_source":"/etc"}}`
	w := do(s.Handler(), "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, body)
	if w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	cfg, err := config.Load(s.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := cfg.Secret("duplicati", "web_password"); v != "web-pw-1" {
		t.Errorf("a login the person chose wasn't saved: %q", v)
	}
	for _, k := range [][2]string{{"duplicati", "settings_key"}, {"nope", "thing"}, {"duplicati", "backup_source"}} {
		if _, set := cfg.Secret(k[0], k[1]); set {
			t.Errorf("%s.%s was saved; only secrets the person chooses may be", k[0], k[1])
		}
	}
	m := decode(t, w)
	if m["mode"] != "terminal" || m["done"] != true {
		t.Errorf("without root the wizard should hand over to the terminal: %v", m)
	}
	if m := decode(t, do(s.Handler(), "GET", "/api/apply", "127.0.0.1:1", nil, "")); m["mode"] != "terminal" {
		t.Errorf("/api/apply %v", m)
	}

	// a bad answer saves nothing
	s2 := testServer(t)
	w = do(s2.Handler(), "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, `{"data_dir":"srv","media_dir":"/m"}`)
	if w.Code != http.StatusBadRequest {
		t.Errorf("relative folder: %d", w.Code)
	}
	if _, err := os.Stat(s2.ConfigPath); !os.IsNotExist(err) {
		t.Error("a config was written for bad answers")
	}
}

func TestAddApp(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	add := func(id string) *httptest.ResponseRecorder {
		return do(h, "POST", "/api/apps/add", "127.0.0.1:1", jsonHdr, `{"id":"`+id+`"}`)
	}
	if w := add("mealie"); w.Code != http.StatusConflict {
		t.Errorf("before setup: %d, want 409", w.Code)
	}
	saveConfig(t, s, config.Instance{ID: "jellyfin", Install: true}, config.Instance{ID: "plex", Host: "192.168.1.9"})
	if w := add("not-a-thing"); w.Code != http.StatusBadRequest {
		t.Errorf("unknown app: %d", w.Code)
	}
	if w := add("kodi"); w.Code != http.StatusBadRequest {
		t.Errorf("app HEMB doesn't install: %d", w.Code)
	}
	if w := add("plex"); w.Code != http.StatusConflict {
		t.Errorf("already in the home: %d", w.Code)
	}
	s.Sys.Arch = "arm"
	if w := add("immich"); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "can't run here") {
		t.Errorf("blocked app: %d %s", w.Code, w.Body.String())
	}
	s.Sys.Arch = "amd64"
	w := add("mealie")
	if w.Code != http.StatusOK {
		t.Fatalf("add: %d %s", w.Code, w.Body.String())
	}
	m := decode(t, w)
	if apps, _ := m["apps"].([]any); len(apps) != 2 || apps[0] != "jellyfin" || apps[1] != "mealie" {
		t.Errorf("apply would cover %v, want the installed apps plus the new one", m["apps"])
	}
	cfg, _ := config.Load(s.ConfigPath)
	if n := len(cfg.Components); n != 3 || cfg.Components[2].ID != "mealie" || !cfg.Components[2].Install {
		t.Errorf("components %+v", cfg.Components)
	}
}

func TestApplyAnswersRefuses(t *testing.T) {
	s := testServer(t)
	cfg := config.Default().WithPath(s.ConfigPath)
	base := func() wizAnswers {
		var a wizAnswers
		a.DataDir, a.MediaDir = "/srv/hemb", "/srv/hemb/media"
		return a
	}
	cases := map[string]func(*wizAnswers){
		"dots in a folder":   func(a *wizAnswers) { a.MediaDir = "/srv/../etc" },
		"relative media":     func(a *wizAnswers) { a.MediaDir = "media" },
		"newline in backup":  func(a *wizAnswers) { a.Backups.Enabled, a.Backups.Location = true, "/mnt/x\nrm" },
		"template in backup": func(a *wizAnswers) { a.Backups.Enabled, a.Backups.Location = true, "/mnt/{secret}" },
		"bad HA address":     func(a *wizAnswers) { a.HA.Enabled, a.HA.URL = true, "homeassistant.local" },
		"blocked app": func(a *wizAnswers) {
			s.Sys.Arch = "arm"
			a.Apps = []string{"immich"}
		},
	}
	for name, edit := range cases {
		a := base()
		edit(&a)
		if _, err := s.applyAnswers(cfg, a, ""); err == nil {
			t.Errorf("%s: accepted", name)
		}
		s.Sys.Arch = "amd64"
	}

	a := base()
	a.Situation = "nonsense"
	a.Apps = []string{"mealie", "mealie", "backrest"} // duplicates and backrest (it has its own step) are dropped
	a.Backups.Enabled, a.Backups.Target = true, "floppy"
	a.HA.Enabled, a.HA.URL = true, "https://ha.lan:8123/"
	got, err := s.applyAnswers(cfg, a, "8.8.8.8:8780")
	if err != nil {
		t.Fatal(err)
	}
	if got.Home.Kind != "fresh" {
		t.Errorf("unknown situation: %q, want fresh", got.Home.Kind)
	}
	n := map[string]int{}
	for _, in := range got.Components {
		n[in.ID]++
		if in.ID == "backrest" && in.Vars["backup_target"] != "share" {
			t.Errorf("unknown backup target kept: %v", in.Vars)
		}
	}
	if n["mealie"] != 1 || n["backrest"] != 1 {
		t.Errorf("components %v", n)
	}
	if got.HA.URL != "https://ha.lan:8123" {
		t.Errorf("HA url %q, want it without the trailing slash", got.HA.URL)
	}
	if got.ServerIP != "" {
		t.Errorf("server ip %q from a public address", got.ServerIP)
	}
	if got.DownloadsDir != "/srv/hemb/downloads" {
		t.Errorf("downloads %q, want beside media", got.DownloadsDir)
	}
}

func TestDescribeTarget(t *testing.T) {
	cases := []struct{ target, loc, want string }{
		{"usb", "/mnt/usb", "the USB drive at /mnt/usb"},
		{"usb", "", "a USB drive plugged into this machine"},
		{"sftp", "me@nas:/b", "the Linux machine at me@nas:/b over SFTP"},
		{"sftp", "", "another Linux machine over SFTP"},
		{"share", "//pc/B", "the shared folder //pc/B"},
		{"", "", "a shared folder on another computer"},
	}
	for _, c := range cases {
		if got := describeTarget(c.target, c.loc, defaultShareMount); !strings.HasPrefix(got, c.want) {
			t.Errorf("describeTarget(%q, %q) = %q, want it to start %q", c.target, c.loc, got, c.want)
		}
	}
	if got := describeTarget("share", "//pc/B", "/mnt/b"); !strings.Contains(got, "mounted at /mnt/b") {
		t.Errorf("a shared folder's description should name where it's mounted: %q", got)
	}
}

func TestExistingParent(t *testing.T) {
	dir := t.TempDir()
	if got := existingParent(dir); got != dir {
		t.Errorf("existing folder: %q", got)
	}
	if got := existingParent(filepath.Join(dir, "not", "made", "yet")); got != dir {
		t.Errorf("missing folder: %q, want %q", got, dir)
	}
	if got := existingParent("/no-such-top-folder-hemb"); got != "/" {
		t.Errorf("missing top folder: %q, want /", got)
	}
	f := filepath.Join(dir, "file")
	_ = os.WriteFile(f, nil, 0o600)
	if got := existingParent(filepath.Join(f, "x")); got != dir {
		t.Errorf("under a file: %q, want %q", got, dir)
	}
	if got := existingParent(""); got != "" {
		t.Errorf("empty: %q", got)
	}
}

func TestRemoveApp(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	remove := func(id string) *httptest.ResponseRecorder {
		return do(h, "POST", "/api/apps/remove", "127.0.0.1:1", jsonHdr, `{"id":"`+id+`"}`)
	}
	if w := remove("jellyfin"); w.Code != http.StatusConflict {
		t.Errorf("before setup: %d, want 409", w.Code)
	}
	saveConfig(t, s, config.Instance{ID: "jellyfin", Install: true})
	if w := remove("plex"); w.Code != http.StatusBadRequest {
		t.Errorf("an app that isn't here: %d", w.Code)
	}
	// Tests never install or remove: the page says how to do it in a terminal, and changes nothing.
	w := remove("jellyfin")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "sudo hemb remove jellyfin") {
		t.Errorf("can't remove here: %d %s", w.Code, w.Body.String())
	}
	if cfg, _, _ := s.loadConfig(); len(cfg.Components) != 1 {
		t.Error("the config changed though nothing was removed")
	}
	if w := do(h, "GET", "/api/apps/remove", "127.0.0.1:1", nil, ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d, want 405", w.Code)
	}
}

func TestVoiceStep(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	// the recommendation for answers as the person changes them; cloud only when they said they have it
	m := decode(t, do(h, "POST", "/api/setup/voice", "127.0.0.1:1", jsonHdr, `{"want":"cloud-ok","ha_cloud":"no"}`))
	if m["suggested"] != "mini-pc" || strings.Contains(fmt.Sprint(m["choices"]), "cloud") {
		t.Errorf("no cloud subscription: %v", m)
	}
	m = decode(t, do(h, "POST", "/api/setup/voice", "127.0.0.1:1", jsonHdr, `{"want":"cloud-ok","ha_cloud":"yes","profile":"cloud"}`))
	if m["chosen"] != true || !strings.Contains(fmt.Sprint(m["choices"]), "Home Assistant Cloud") {
		t.Errorf("has cloud and picked it: %v", m)
	}
	if w := do(h, "POST", "/api/setup/voice", "127.0.0.1:1", jsonHdr, `{"want":"sure","ha_cloud":"maybe"}`); w.Code != http.StatusBadRequest {
		t.Errorf("bad answers: %d", w.Code)
	}

	// saved with the rest of the wizard, and given back on the next visit
	body := `{"situation":"fresh","apps":[],"data_dir":"/srv/hemb","media_dir":"/srv/hemb/media",
		"voice":{"want":"local","devices":["echo","phones"],"echo":"dot3","link":["siri"],"ha_cloud":"no","language":"en-US"}}`
	if w := do(h, "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, body); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	cfg, err := config.Load(s.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if v := cfg.Voice; v == nil || v.Echo != "dot3" || v.HACloud != "no" || len(v.Devices) != 2 {
		t.Fatalf("voice answers saved as %+v", cfg.Voice)
	}
	ans := decode(t, do(h, "GET", "/api/setup", "127.0.0.1:1", nil, ""))["answers"].(map[string]any)
	if v := ans["voice"].(map[string]any); v["echo"] != "dot3" || v["ha_cloud"] != "no" {
		t.Errorf("voice answers given back as %v", v)
	}

	// a pipeline adopted with hemb voice adopt survives the wizard, which doesn't ask about it
	cfg.Voice.Adopted = &config.AdoptedPipeline{Name: "Awexa", Agent: "conversation.claude"}
	if err := cfg.Save(s.ConfigPath); err != nil {
		t.Fatal(err)
	}
	if w := do(h, "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, body); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	if cfg, _ = config.Load(s.ConfigPath); cfg.Voice.Adopted == nil || cfg.Voice.Adopted.Name != "Awexa" {
		t.Errorf("adopted pipeline lost: %+v", cfg.Voice)
	}

	// "no" keeps only that answer
	body = strings.Replace(body, `"want":"local"`, `"want":"no"`, 1)
	if w := do(h, "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, body); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	if cfg, _ = config.Load(s.ConfigPath); cfg.Voice == nil || cfg.Voice.Want != "no" || cfg.Voice.Echo != "" {
		t.Errorf("no voice saved as %+v", cfg.Voice)
	}
}

// With Home Assistant linked, the picked engines are installed and Home Assistant uses them.
func TestVoiceEnginesInstalled(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	body := `{"situation":"fresh","apps":[],"data_dir":"/srv/hemb","media_dir":"/srv/hemb/media",
		"ha":{"enabled":true,"url":"http://homeassistant.local:8123"},
		"voice":{"want":"local","ha_cloud":"no","language":"de-DE"}}`
	if w := do(h, "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, body); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	cfg, err := config.Load(s.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]config.Instance{}
	for _, in := range cfg.Components {
		got[in.ID] = in
	}
	w, p, hass := got["wyoming-whisper"], got["wyoming-piper"], got["home-assistant"]
	if !w.Install || w.Vars["model"] != "base-int8" || w.Vars["language"] != "de" || !p.Install {
		t.Fatalf("engines: %+v %+v", w, p)
	}
	if hass.Use["stt"] != "wyoming-whisper" || hass.Use["tts"] != "wyoming-piper" {
		t.Fatalf("Home Assistant uses %v", hass.Use)
	}
	// German: Piper starts with a German voice, not its English default
	if p.Vars["voice"] != "de_DE-thorsten-medium" {
		t.Errorf("Piper voice %q, want the first German starter voice", p.Vars["voice"])
	}

	// a voice picked on the Voice step is the one Piper is installed with
	picked := strings.Replace(body, `"language":"de-DE"`, `"language":"de-DE","voice":"de_DE-kerstin-medium"`, 1)
	if w := do(h, "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, picked); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	cfg, _ = config.Load(s.ConfigPath)
	for _, in := range cfg.Components {
		if in.ID == "wyoming-piper" && in.Vars["voice"] != "de_DE-kerstin-medium" {
			t.Errorf("picked voice not installed: %v", in.Vars)
		}
	}
	if cfg.Voice.Voice != "de_DE-kerstin-medium" {
		t.Errorf("picked voice not saved: %+v", cfg.Voice)
	}
	// a voice name HEMB can't use is refused
	bad := strings.Replace(body, `"language":"de-DE"`, `"language":"de-DE","voice":"x\" ; rm"`, 1)
	if w := do(h, "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, bad); w.Code == http.StatusOK {
		t.Errorf("bad voice name saved")
	}

	// voice off: the engines leave HEMB's list (nothing is deleted), like an unticked app
	body = strings.Replace(body, `"want":"local"`, `"want":"no"`, 1)
	if w := do(h, "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, body); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	cfg, _ = config.Load(s.ConfigPath)
	for _, in := range cfg.Components {
		if in.ID == "wyoming-whisper" || in.ID == "wyoming-piper" {
			t.Errorf("%s still listed with voice off", in.ID)
		}
		if in.ID == "home-assistant" && len(in.Use) > 0 {
			t.Errorf("Home Assistant still pointed at %v", in.Use)
		}
	}
}

// On an old processor, Immich stays on offer with machine learning turned off, and saving writes that answer.
func TestSetupTurnsOffWhatDoesNotFit(t *testing.T) {
	s := testServer(t)
	s.Sys = sysinfo.Info{Arch: "amd64", RAMMB: 8192, Cores: 4, Probed: true, Flags: map[string]bool{"ssse3": true}}
	im, _ := s.Catalog.Get("immich")
	cfg := config.Default()
	a := s.appInfo(im, cfg)
	if a.Blocked || !strings.Contains(a.Fit, "face recognition and smart search off") || a.MachineRAMMB != 4096 {
		t.Fatalf("Immich on a Core 2: %+v", a)
	}
	out, err := s.applyAnswers(cfg, wizAnswers{Apps: []string{"immich"}, DataDir: cfg.DataDir, MediaDir: cfg.MediaDir}, "box")
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range out.Components {
		if in.ID == "immich" && in.Vars["machine_learning"] != "false" {
			t.Errorf("Immich saved with machine_learning=%q, want false", in.Vars["machine_learning"])
		}
	}
	// An answer the person gave is kept.
	cfg.Components = []config.Instance{{ID: "immich", Install: true, Vars: map[string]string{"machine_learning": "true"}}}
	if a := s.appInfo(im, cfg); !a.Blocked {
		t.Errorf("machine learning chosen on a Core 2 should block: %+v", a)
	}
}

// "Not yet: I'll install it later" on the Smart home step: saved, nothing checked, given back to the page.
func TestWizardHALater(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	body := `{"situation":"fresh","apps":["jellyfin"],"data_dir":"/srv/hemb","media_dir":"/srv/hemb/media","ha":{"enabled":false,"later":true,"url":""}}`
	if w := do(h, "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, body); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	cfg, err := config.Load(s.ConfigPath)
	if err != nil || !cfg.HA.Later {
		t.Fatalf("%+v %v", cfg.HA, err)
	}
	info := decode(t, do(h, "GET", "/api/setup", "127.0.0.1:1", nil, ""))
	if a := info["answers"].(map[string]any)["ha"].(map[string]any); a["later"] != true || a["enabled"] != false {
		t.Errorf("answers: %v", a)
	}
	// linking it later clears the mark
	body = strings.Replace(body, `"enabled":false,"later":true,"url":""`, `"enabled":true,"later":false,"url":"http://192.0.2.53:8123"`, 1)
	if w := do(h, "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, body); w.Code != http.StatusOK {
		t.Fatalf("save linked: %d %s", w.Code, w.Body.String())
	}
	if cfg, _ := config.Load(s.ConfigPath); cfg.HA.Later || cfg.HA.URL != "http://192.0.2.53:8123" {
		t.Errorf("linked: %+v", cfg.HA)
	}
}

func TestOldProcessorBlocksOnlyAppsThatRunHere(t *testing.T) {
	s := testServer(t)
	s.Sys.Flags = map[string]bool{} // older than x86-64-v2
	c, ok := s.Catalog.Get("mealie")
	if !ok {
		t.Fatal("no mealie in the catalog")
	}
	cfg := config.Default()
	if a := s.appInfo(c, cfg); !a.Blocked {
		t.Error("Mealie on this old processor should be blocked")
	}
	cfg.Proxmox = &config.Proxmox{InGuests: true}
	if a := s.appInfo(c, cfg); a.Blocked {
		t.Errorf("Mealie going into Proxmox guests was blocked: %s", a.Fit)
	}
	cfg.Proxmox = nil
	cfg.Components = []config.Instance{{ID: "mealie", Install: true, Host: "192.168.1.30"}}
	if a := s.appInfo(c, cfg); a.Blocked {
		t.Errorf("Mealie on another machine was blocked: %s", a.Fit)
	}
	cfg.Components = []config.Instance{{ID: "mealie", Install: true, Host: "local"}}
	if a := s.appInfo(c, cfg); !a.Blocked {
		t.Error("Mealie with host \"local\" runs here and should be blocked")
	}
}
