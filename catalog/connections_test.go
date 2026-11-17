package catalog

import (
	"strings"
	"testing"
	"testing/fstest"
)

// Every *arr app's download clients and Prowlarr link come from the two templates, with the consumer's and the
// client's names filled in, and nothing left as a {param.*} placeholder.
func TestConnectionsApplied(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"sonarr", "radarr", "lidarr", "readarr"} {
		c, _ := cat.Get(id)
		for _, n := range c.Needs {
			want := map[string]string{"download-client": "arr-download-client", "indexers": "prowlarr-arr-app", "media-library": "arr-media-server-rescan"}[n.Kind]
			if n.Protocol == "deluge" || n.Protocol == "sabnzbd" || n.Protocol == "nzbget" {
				want = "arr-download-client-by-hand"
			}
			if n.Template != want {
				t.Errorf("%s needs %s/%s: template %q, want %q", id, n.Kind, n.Protocol, n.Template, want)
			}
			for _, s := range n.Link {
				if strings.Contains(s.Text, "{param.") || strings.Contains(s.Text, "{consumer.") {
					t.Errorf("%s needs %s: unfilled placeholder in %q", id, n.Kind, s.Text)
				}
			}
		}
	}
	// Each consumer's own category field and each client's own implementation are filled in.
	for _, id := range []string{"sonarr", "radarr"} {
		c, _ := cat.Get(id)
		for _, n := range c.Needs {
			if n.Protocol != "qbittorrent" {
				continue
			}
			s := n.Link[0]
			field := map[string]string{"sonarr": "tvCategory", "radarr": "movieCategory"}[id]
			if s.Verb != "api-ensure" || s.Pick["implementation"] != "QBittorrent" || s.Data[field] == "" ||
				s.Data["password"] != "{secret:provider.webui_password}" || !strings.HasPrefix(s.Text, "In "+c.Name+":") {
				t.Errorf("%s qBittorrent link: %+v", id, s)
			}
			if u := n.UndoSteps(); len(u) != 1 || !u[0].Absent {
				t.Errorf("%s qBittorrent undo: %+v", id, u)
			}
		}
	}
	// Home Assistant's own download-client links are not *arr links: its integration steps stay its own.
	ha, _ := cat.Get("home-assistant")
	for _, n := range ha.Needs {
		if n.Template != "" {
			t.Errorf("home-assistant needs %s/%s: picked up template %s", n.Kind, n.Protocol, n.Template)
		}
	}
}

const topics = `{"topics": []}`

func testFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{"help/topics.json": {Data: []byte(topics)}, "connections/.keep": {Data: nil}}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

const (
	appA = `{"id": "app-a", "name": "A", "category": "automation", "tier": "acquisition", "what": "a",
		"provides": [{"kind": "tv-manager", "protocol": "arr"}],
		"needs": [{"kind": "download-client", "protocol": "dl"%s}],
		"check": {"verb": "test", "probe": "tcp"}, "settings": {"url": "x"}}`
	appB = `{"id": "app-b", "name": "B", "category": "downloads", "tier": "acquisition", "what": "b",
		"provides": [{"kind": "download-client", "protocol": "dl"}], "check": {"verb": "test", "probe": "tcp"}}`
	tmpl = `{"id": "%s", "name": "n", "what": "w", "consumer": {"tier": "acquisition"}, "need": {"kind": "download-client"},
		"params": {"dl": {"client": "Dee \"L\""}},
		"connect": [{"verb": "manual", "text": "In {consumer.name}: add {param.client}"}]}`
)

func loadTest(t *testing.T, needExtra string, files map[string]string) (*Catalog, error) {
	t.Helper()
	all := map[string]string{
		"components/app-a/component.json": strings.Replace(appA, "%s", needExtra, 1),
		"components/app-b/component.json": appB,
	}
	for k, v := range files {
		all[k] = v
	}
	return load(testFS(all))
}

func TestConnectionFill(t *testing.T) {
	cat, err := loadTest(t, "", map[string]string{"connections/t1.json": strings.Replace(tmpl, "%s", "t1", 1)})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := cat.Get("app-a")
	if a.Needs[0].Template != "t1" || a.Needs[0].Link[0].Text != `In A: add Dee "L"` {
		t.Fatalf("filled need: %+v", a.Needs[0])
	}
	if errs := cat.Validate(); len(errs) > 0 {
		t.Fatalf("valid test catalog: %v", errs)
	}
}

func TestConnectionErrors(t *testing.T) {
	t1 := strings.Replace(tmpl, "%s", "t1", 1)
	check := func(name, needExtra string, files map[string]string, want string) {
		t.Helper()
		_, err := loadTest(t, needExtra, files)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want an error with %q", name, err, want)
		}
	}
	check("own link and a template", `, "link": [{"verb": "manual", "text": "x"}]`,
		map[string]string{"connections/t1.json": t1}, "has its own steps")
	check("two templates", "", map[string]string{"connections/t1.json": t1,
		"connections/t2.json": strings.Replace(tmpl, "%s", "t2", 1)}, "matches templates t1 and t2")
	check("missing param", "", map[string]string{"connections/t1.json": strings.Replace(t1, `"dl": {"client": "Dee \"L\""}`, `"other": {}`, 1)},
		"no value for {param.client}")
	check("id and file name", "", map[string]string{"connections/t9.json": t1}, "must match its file name")
	check("unknown field", "", map[string]string{"connections/t1.json": strings.Replace(t1, `"what"`, `"wat"`, 1)}, "unknown field")
}

// The schema rules every manifest and template is held to: a known tier, a check for anything HEMB installs, a
// wait after starting it, and verify and undo for any link HEMB makes itself.
func TestSchemaRules(t *testing.T) {
	t1 := strings.Replace(tmpl, "%s", "t1", 1)
	auto := strings.Replace(t1, `[{"verb": "manual", "text": "In {consumer.name}: add {param.client}"}]`,
		`[{"verb": "http", "url": "http://x/{param.client}"}]`, 1)
	installs := `{"id": "app-c", "name": "C", "category": "media", "tier": "service", "what": "c",
		"provides": [{"kind": "ui", "protocol": "http", "port": 8000}], "install": [{"verb": "install", "file": "compose.yaml"}]}`
	cases := []struct {
		name, needExtra string
		files           map[string]string
		want            []string
	}{
		{"unknown tier", "", map[string]string{"components/app-b/component.json": strings.Replace(appB, `"tier": "acquisition"`, `"tier": "server"`, 1)},
			[]string{`app-b: tier must be one of`}},
		{"unknown category", "", map[string]string{"components/app-b/component.json": strings.Replace(appB, `"downloads"`, `"torrents"`, 1)},
			[]string{`app-b: unknown category "torrents"`}},
		{"installed without check or wait", "", map[string]string{"components/app-c/component.json": installs, "components/app-c/compose.yaml": "services: {}\n"},
			[]string{"app-c: installed by HEMB and answers on a port, so it needs a check", "app-c: install: a wait-for step must follow"}},
		{"automatic link without verify and undo", `, "link": [{"verb": "http", "url": "http://x"}]`, nil,
			[]string{"app-a: needs download-client/dl: the link is automatic, so it needs verify", "the link is automatic, so it needs undo"}},
		{"automatic template without verify and undo", "", map[string]string{"connections/t1.json": auto},
			[]string{"connection t1: connect is automatic, so it needs verify", "connection t1: connect is automatic, so it needs undo"}},
		{"unused template", "", map[string]string{"connections/t1.json": strings.Replace(t1, `"download-client"}`, `"stt"}`, 1)},
			[]string{"connection t1: applies to no need in the catalog"}},
	}
	for _, tc := range cases {
		cat, err := loadTest(t, tc.needExtra, tc.files)
		if err != nil {
			t.Errorf("%s: load: %v", tc.name, err)
			continue
		}
		var got []string
		for _, e := range cat.Validate() {
			got = append(got, e.Error())
		}
		all := strings.Join(got, "\n")
		for _, w := range tc.want {
			if !strings.Contains(all, w) {
				t.Errorf("%s: no error with %q in:\n%s", tc.name, w, all)
			}
		}
	}
}

func TestAPIEnsureRules(t *testing.T) {
	ensure := `, "link": [{"verb": "api-ensure", "collection": "/downloadclient", "match": {"name": "x"}%s}]`
	cases := []struct {
		name, needExtra string
		files           map[string]string
		want            string
	}{
		{"no login", strings.Replace(ensure, "%s", "", 1), nil, "api-ensure on app-a needs a login"},
		{"provider without login", strings.Replace(ensure, "%s", `, "on": "provider"`, 1), nil, "api-ensure on the provider, but app-b has no login"},
		{"schema without pick", strings.Replace(ensure, "%s", `, "schema": "/s"`, 1), nil, "schema and pick go together"},
		{"no collection", `, "link": [{"verb": "api-ensure", "match": {"name": "x"}}]`, nil, "needs a collection"},
		{"api-ensure fields on another verb", `, "link": [{"verb": "manual", "text": "t", "collection": "/x"}]`, nil, "are for api-ensure steps"},
	}
	for _, tc := range cases {
		cat, err := loadTest(t, tc.needExtra, tc.files)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		var all []string
		for _, e := range cat.Validate() {
			all = append(all, e.Error())
		}
		if !strings.Contains(strings.Join(all, "\n"), tc.want) {
			t.Errorf("%s: no error with %q in %v", tc.name, tc.want, all)
		}
	}

	// A link made only of api-ensure steps checks itself: no separate verify or undo needed, and they're derived.
	withLogin := strings.Replace(appA, `"what": "a",`, `"what": "a", "login": {"header": "X-Api-Key", "path": "/api", "where": "w"},`, 1)
	cat, err := load(testFS(map[string]string{
		"components/app-a/component.json": strings.Replace(withLogin, "%s", strings.Replace(ensure, "%s", "", 1)+`, "why": "w"`, 1),
		"components/app-b/component.json": appB,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if errs := cat.Validate(); len(errs) > 0 {
		t.Fatalf("self-checking link: %v", errs)
	}
	a, _ := cat.Get("app-a")
	n := a.Needs[0]
	if v := n.VerifySteps(); len(v) != 1 || v[0].Verb != "api-ensure" || v[0].Absent {
		t.Errorf("derived verify: %+v", v)
	}
	if u := n.UndoSteps(); len(u) != 1 || !u[0].Absent || n.Link[0].Absent {
		t.Errorf("derived undo: %+v (link must stay unchanged: %+v)", u, n.Link[0])
	}
}

// Home Assistant's integrations for programs whose login HEMB holds get that login, so they connect without a
// person typing a key or password into Home Assistant.
func TestHALinksCarryCredentials(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	ha, _ := cat.Get("home-assistant")
	want := map[string]string{"sonarr": "api_key", "radarr": "api_key", "qbittorrent": "password", "jellyfin": "password",
		"mealie": "api_token", "immich": "api_key", "caldav": "password"}
	for _, n := range ha.Needs {
		for _, s := range n.Link {
			field, ok := want[s.Domain]
			if !ok || s.When == "provider.id!=radicale" {
				continue
			}
			if !strings.HasPrefix(s.Data[field], "{secret:provider.") {
				t.Errorf("home-assistant %s link: %s is %q, want a secret HEMB holds", s.Domain, field, s.Data[field])
			}
			delete(want, s.Domain)
		}
	}
	if len(want) > 0 {
		t.Errorf("no Home Assistant link for %v", want)
	}
}
