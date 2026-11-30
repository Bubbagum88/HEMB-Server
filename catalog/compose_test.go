package catalog

import (
	"reflect"
	"strings"
	"testing"
)

// Every compose file and overlay in the catalog must be YAML HEMB can read, {vars} and all.
func TestComposeFilesParse(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range cat.List {
		files := map[string]bool{}
		for _, s := range c.Install {
			files[s.File] = true
		}
		for _, o := range c.Options {
			for _, f := range o.Overlay {
				files[f] = true
			}
		}
		for f := range files {
			if !strings.HasSuffix(f, ".yaml") {
				continue
			}
			b, err := c.File(f)
			if err != nil {
				continue
			}
			if _, err := ParseCompose(string(b)); err != nil {
				t.Errorf("%s/%s: %v", c.ID, f, err)
			}
			n++
		}
	}
	if n == 0 {
		t.Fatal("no compose files read")
	}
}

func TestParseCompose(t *testing.T) {
	cf, err := ParseCompose(`services:
  web:
    image: "ghcr.io/x/web:{version}"
    network_mode: host
    environment:
      TZ: {tz}
      PASS: ${DB_PASSWORD}
    volumes:
      - {data_dir}/web:/config
      - /srv/media:/media:ro,z
      - ./login.py:/login.py:ro
      - cache:/cache
      - /tmp/anon
    devices:
      - /dev/dri:/dev/dri
  db:
    image: postgres:16
    ports: ["5432:5432", "5433:5433"]
volumes:
  cache: {}
`)
	if err != nil {
		t.Fatal(err)
	}
	if len(cf.Services) != 2 || cf.Services[0].Name != "web" || cf.Services[1].Name != "db" {
		t.Fatalf("services: %+v", cf.Services)
	}
	web, db := cf.Services[0], cf.Services[1]
	if web.Image != "ghcr.io/x/web:{version}" || web.NetworkMode != "host" || web.Ports != 0 || db.Ports != 2 {
		t.Errorf("web %+v, db %+v", web, db)
	}
	want := []ComposeVolume{
		{Type: "bind", Source: "{data_dir}/web", Target: "/config"},
		{Type: "bind", Source: "/srv/media", Target: "/media", ReadOnly: true},
		{Type: "bind", Source: "./login.py", Target: "/login.py", ReadOnly: true},
		{Type: "volume", Source: "cache", Target: "/cache"},
		{Type: "volume", Target: "/tmp/anon"},
	}
	if !reflect.DeepEqual(web.Volumes, want) {
		t.Errorf("volumes:\n got %+v\nwant %+v", web.Volumes, want)
	}
	if !reflect.DeepEqual(web.Devices, []string{"/dev/dri"}) {
		t.Errorf("devices: %v", web.Devices)
	}
	if got := cf.Images(); !reflect.DeepEqual(got, []string{"ghcr.io/x/web:{version}", "postgres:16"}) {
		t.Errorf("images: %v", got)
	}
}

func TestParseComposeBadYAML(t *testing.T) {
	if _, err := ParseCompose("services:\n  a:\n    volumes: [\n"); err == nil {
		t.Error("want an error for broken YAML")
	}
}
