package catalog

import (
	"strings"
	"testing"
)

func TestTransferInCatalog(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"plex", "jellyfin", "emby"} {
		c, _ := cat.Get(id)
		if c.Transfer == nil || c.Transfer.Libraries == nil || c.Transfer.Watched == nil {
			t.Errorf("%s: hemb migrate needs its transfer block", id)
		}
	}
	jf, _ := cat.Get("jellyfin")
	if jf.Transfer.Libraries.Add == nil || jf.Transfer.Users.Add == nil || !jf.Transfer.Users.Password {
		t.Error("Jellyfin takes libraries and users")
	}
	tool, ok := cat.Tool("jellyplex-watched")
	if !ok {
		t.Fatal("no jellyplex-watched tool")
	}
	b, err := tool.File(tool.Config)
	if err != nil || !strings.Contains(string(b), "{library_mappings}") || strings.Contains(strings.ToLower(string(b)), "token:") {
		t.Errorf("the tool's config template has the mappings and never a token: %v\n%s", err, b)
	}
}

func TestTransferErrors(t *testing.T) {
	app := `{"id": "app-a", "name": "A", "category": "media", "tier": "service", "what": "a", "check": {"verb": "test", "probe": "tcp"},
		"login": {"header": "X", "path": "/", "where": "w"}, "transfer": %s}`
	for name, c := range map[string]struct{ transfer, want string }{
		"no name field": {`{"libraries": {"list": "/l", "fields": {"paths": "p"}}}`, "list needs fields.name"},
		"bad field":     {`{"libraries": {"list": "/l", "fields": {"name": "n", "size": "s"}}}`, `unknown shared field "size"`},
		"bad type":      {`{"libraries": {"list": "/l", "fields": {"name": "n"}, "types": {"movie": "films"}}}`, `not a shared type`},
		"add not api":   {`{"users": {"add": {"verb": "http", "url": "/u"}}}`, "add must be an api-ensure step"},
		"lib add":       {`{"libraries": {"add": {"verb": "api-ensure", "collection": "/l", "match": {"Name": "{item.name}"}}}}`, "add needs add_types and paths_param"},
		"no tool":       {`{"watched": {"tool": "nope", "as": "x"}}`, `no tool "nope"`},
	} {
		cat, err := load(testFS(map[string]string{"components/app-a/component.json": strings.Replace(app, "%s", c.transfer, 1)}))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		found := false
		for _, e := range cat.Validate() {
			found = found || strings.Contains(e.Error(), c.want)
		}
		if !found {
			t.Errorf("%s: want an error with %q, got %v", name, c.want, cat.Validate())
		}
	}
}
