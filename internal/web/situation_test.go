package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/setupcopy"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
)

func TestRunningPrograms(t *testing.T) {
	s := testServer(t)
	old := listContainers
	t.Cleanup(func() { listContainers = old })
	listContainers = func(context.Context, *catalog.Catalog) ([]stacks.Project, error) {
		return []stacks.Project{
			{Name: "", Services: []stacks.Service{{Name: "plex", Component: "plex", State: "running", HostNet: true}}},
			{Name: "hemb-sonarr", HEMB: true, Services: []stacks.Service{{Name: "sonarr", Component: "sonarr", State: "running"}}},
			{Name: "media", Services: []stacks.Service{
				{Name: "jellyfin", Component: "jellyfin", State: "running", Published: map[int]int{8096: 8097}, Ports: map[string]int{"media-library": 8097}},
				{Name: "radarr", Component: "radarr", State: "running"},
				{Name: "db", State: "running"}}},
		}, nil
	}
	m := decode(t, do(s.Handler(), "GET", "/api/setup/running", "127.0.0.1:1", nil, ""))
	b, _ := json.Marshal(m["programs"])
	var got []runningProgram
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != "plex" || got[0].Address != 32400 || got[1].Address != 8097 || got[1].Stack != "media" || got[2].Hidden != 7878 {
		t.Errorf("programs: %s", b)
	}
	if o := m["others"].([]any); len(o) != 1 || o[0] != "db" {
		t.Errorf("others: %v", o)
	}
	if o := m["own"].([]any); len(o) != 1 || o[0] != "sonarr" {
		t.Errorf("HEMB's own: %v", o)
	}
}

func TestIdentify(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	jf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"LocalAddress":"x","ServerName":"tv","Version":"10.10.3","ProductName":"Jellyfin Server","Id":"1"}`))
	}))
	defer jf.Close()
	addr := strings.TrimPrefix(jf.URL, "http://")
	m := decode(t, do(h, "POST", "/api/setup/identify", "127.0.0.1:1", jsonHdr, `{"address":"`+addr+`"}`))
	f, _ := m["found"].([]any)
	if len(f) != 1 || f[0].(map[string]any)["id"] != "jellyfin" || f[0].(map[string]any)["url"] != jf.URL {
		t.Errorf("identify: %v", m)
	}
	// the person says what it is: nothing is asked, and the usual port is just the machine's name
	m = decode(t, do(h, "POST", "/api/setup/identify", "127.0.0.1:1", jsonHdr, `{"address":"nas.lan:8096","as":"jellyfin"}`))
	if x := m["found"].([]any)[0].(map[string]any); x["host"] != "nas.lan" || x["url"] != nil {
		t.Errorf("named: %v", x)
	}
	for _, bad := range []string{"", "ftp://x", "http://me:pw@nas:1"} {
		if w := do(h, "POST", "/api/setup/identify", "127.0.0.1:1", jsonHdr, `{"address":"`+bad+`"}`); w.Code != 400 {
			t.Errorf("%q: %d", bad, w.Code)
		}
	}
}

func save(t *testing.T, s *Server, ans map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	full := map[string]any{"data_dir": "/srv/hemb", "media_dir": "/srv/hemb/media", "platform": "computer"}
	for k, v := range ans {
		full[k] = v
	}
	b, _ := json.Marshal(full)
	return do(s.Handler(), "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, string(b))
}

func TestConnectInsteadOfInstall(t *testing.T) {
	s := testServer(t)
	mine := []map[string]any{{"id": "jellyfin", "stack": "media", "ports": map[string]int{"media-library": 8097}}, {"id": "sonarr", "host": "nas.lan"}}
	if w := save(t, s, map[string]any{"apps": []string{"jellyfin"}, "connect": mine}); w.Code != 400 || !strings.Contains(w.Body.String(), "not both") {
		t.Fatalf("installed and connected: %d %s", w.Code, w.Body)
	}
	if w := save(t, s, map[string]any{"apps": []string{"glances"}, "connect": mine}); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	get := func() map[string]config.Instance {
		c, err := config.Load(s.ConfigPath)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]config.Instance{}
		for _, in := range c.Components {
			m[in.ID] = in
		}
		return m
	}
	m := get()
	if jf := m["jellyfin"]; jf.Install || jf.Stack != "media" || jf.Ports["media-library"] != 8097 || m["sonarr"].Host != "nas.lan" || !m["glances"].Install {
		t.Fatalf("config: %+v", m)
	}
	// what was said about it elsewhere stays when the wizard sends the list back
	c, _ := config.Load(s.ConfigPath)
	for i := range c.Components {
		if c.Components[i].ID == "jellyfin" {
			c.Components[i].Vars = map[string]string{"x": "y"}
		}
	}
	if err := c.Save(s.ConfigPath); err != nil {
		t.Fatal(err)
	}
	ans := decode(t, do(s.Handler(), "GET", "/api/setup", "127.0.0.1:1", nil, ""))["answers"].(map[string]any)
	list := ans["connect"].([]any)
	if len(list) != 2 {
		t.Fatalf("connect on the way out: %v", list)
	}
	save(t, s, map[string]any{"apps": []string{"glances"}, "connect": list[:1]})
	if m = get(); m["jellyfin"].Vars["x"] != "y" || len(m) != 2 {
		t.Errorf("after unticking one: %+v", m)
	}
	// a page that doesn't ask changes nothing
	save(t, s, map[string]any{"apps": []string{"glances"}})
	if _, ok := get()["jellyfin"]; !ok {
		t.Error("a program was forgotten without being unticked")
	}
}

func TestRestoreEarlierSetup(t *testing.T) {
	old := testServer(t)
	data := filepath.Join(t.TempDir(), "disk")
	if err := os.MkdirAll(filepath.Join(data, "sonarr"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := config.Default().WithPath(old.ConfigPath)
	c.ServerName, c.DataDir, c.MediaDir = "attic", data, data+"/media"
	c.Components = []config.Instance{{ID: "sonarr", Install: true}, {ID: "mealie", Install: true}}
	if err := c.Save(old.ConfigPath); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSecret("sonarr", "api_key", "k1"); err != nil {
		t.Fatal(err)
	}
	if err := setupcopy.Save(old.ConfigPath); err != nil {
		t.Fatal(err)
	}

	s := testServer(t)
	h := s.Handler()
	w := do(h, "POST", "/api/setup/restore/look", "127.0.0.1:1", jsonHdr, `{"path":"`+data+`"}`)
	if strings.Contains(w.Body.String(), "k1") {
		t.Error("the page was sent a secret")
	}
	f := decode(t, w)["found"].([]any)
	if len(f) != 1 {
		t.Fatalf("found: %v", f)
	}
	x := f[0].(map[string]any)
	if x["server"] != "attic" || len(x["apps"].([]any)) != 2 || x["secrets"] != float64(1) {
		t.Errorf("found: %v", x)
	}
	if m := x["missing"].([]any); len(m) != 1 || m[0] != "Mealie" {
		t.Errorf("apps with no data: %v", m)
	}
	if w := do(h, "POST", "/api/setup/restore", "127.0.0.1:1", jsonHdr, `{"path":"`+data+`"}`); w.Code != 204 {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	got, err := config.Load(s.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := got.Secret("sonarr", "api_key"); v != "k1" || got.ServerName != "attic" || len(got.Components) != 2 {
		t.Errorf("restored: %+v, key %q", got, v)
	}
	if w := do(h, "POST", "/api/setup/restore", "127.0.0.1:1", jsonHdr, `{"path":"`+data+`"}`); w.Code != 409 {
		t.Errorf("restored twice: %d", w.Code)
	}
	for _, bad := range []string{"srv", "/srv/../etc"} {
		if w := do(h, "POST", "/api/setup/restore/look", "127.0.0.1:1", jsonHdr, `{"path":"`+bad+`"}`); w.Code != 400 {
			t.Errorf("%q: %d", bad, w.Code)
		}
	}
}

func TestNASAnswers(t *testing.T) {
	s := testServer(t)
	m := decode(t, do(s.Handler(), "GET", "/api/setup/nas?which=Unraid", "127.0.0.1:1", nil, ""))
	if m["data_dir"] != "/mnt/user/appdata/hemb" || m["puid"] != float64(99) {
		t.Errorf("preset: %v", m)
	}
	nas := map[string]any{"platform": "nas", "platform_detail": "Unraid", "data_dir": "/mnt/user/appdata/hemb", "media_dir": "/mnt/user/media",
		"stack_dir": "/mnt/user/appdata/hemb/stack", "puid": 99, "pgid": 100}
	if w := save(t, s, nas); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	c, _ := config.Load(s.ConfigPath)
	if c.PUID != 99 || c.PGID != 100 || c.StackDir != "/mnt/user/appdata/hemb/stack" {
		t.Errorf("config: %+v", c)
	}
	nas["stack_dir"] = "stack"
	if w := save(t, s, nas); w.Code != 400 {
		t.Errorf("a folder that isn't a full path: %d", w.Code)
	}
	// on anything else those fields change nothing
	s2 := testServer(t)
	save(t, s2, map[string]any{"stack_dir": "/x", "puid": 5})
	if c, _ := config.Load(s2.ConfigPath); c.PUID != 1000 || c.StackDir != "/opt/hemb/stack" {
		t.Errorf("not a NAS: %+v", c)
	}
}
