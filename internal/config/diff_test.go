package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every save says what changed, and nothing secret is in it.
func TestSaveTellsWhatChanged(t *testing.T) {
	var got []string
	Changed = func(c Config, d []Difference, secret string) {
		who, _ := c.Who().(string)
		for _, x := range d {
			got = append(got, who+" "+x.What+": "+x.Old+">"+x.New)
		}
		if secret != "" {
			got = append(got, who+" secret "+secret)
		}
	}
	defer func() { Changed = nil }()
	path := filepath.Join(t.TempDir(), "hemb.json")
	c := Default().WithPath(path)
	c.Components = []Instance{{ID: "plex", Host: "192.168.1.9"}, {ID: "jellyfin", Install: true, Vars: map[string]string{"gpu": "none"}}}
	if err := c.Save(path); err != nil || len(got) == 0 {
		t.Fatalf("the first save: %v %q", err, got)
	}
	got = nil
	if err := c.Save(path); err != nil || got != nil {
		t.Fatalf("saved again unchanged: %v %q", err, got)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	// the first app leaves the list: the second isn't taken for a changed first
	c.Components = []Instance{{ID: "jellyfin", Install: true, Vars: map[string]string{"gpu": "intel", "admin_password": "hunter2"}}}
	c.Vars = map[string]string{"mount": "username=x,password=hunter2"}
	c.HA.URL = "http://isaac:hunter2@ha.lan:8123"
	if err := c.For("isaac").Save(path); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{"isaac jellyfin.vars.gpu: none>intel", "isaac plex: in this home>", "isaac plex.host: 192.168.1.9>",
		"isaac jellyfin.vars.admin_password: >(hidden)", "isaac vars.mount: >(hidden)", "home_assistant.url: http://homeassistant.local:8123>http://hidden@ha.lan:8123"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	if strings.Contains(all, "hunter2") || strings.Contains(all, "jellyfin.install") {
		t.Errorf("too much:\n%s", all)
	}
	got = nil
	for _, v := range []string{"hunter2", "hunter2", "hunter3"} {
		if err := c.SetSecret("jellyfin", "admin_password", v); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(got, ",") != " secret jellyfin: admin password, secret jellyfin: admin password" {
		t.Errorf("secrets: %q", got)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "isaac\"") {
		t.Error("who made the change was saved in the config")
	}
}
