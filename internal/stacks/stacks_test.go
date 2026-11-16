package stacks

import (
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
)

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"jellyfin/jellyfin":                                           "jellyfin/jellyfin",
		"docker.io/jellyfin/jellyfin:10.10.7":                         "jellyfin/jellyfin",
		"lscr.io/linuxserver/sonarr:latest":                           "lscr.io/linuxserver/sonarr",
		"postgres:16-alpine":                                          "postgres",
		"docker.io/library/redis@sha256:abc":                          "redis",
		"ghcr.io/immich-app/immich-server:${IMMICH_VERSION:-release}": "ghcr.io/immich-app/immich-server",
		"localhost:5000/team/app:1":                                   "localhost:5000/team/app",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

// docker inspect of a stack made by another tool: Jellyfin moved to 8097, a database HEMB doesn't know, and
// one of HEMB's own projects.
const inspect = `[
 {"Config":{"Image":"jellyfin/jellyfin:latest","Labels":{"com.docker.compose.project":"media","com.docker.compose.service":"jellyfin","com.docker.compose.project.working_dir":"/opt/media"}},
  "State":{"Status":"running"},"HostConfig":{"NetworkMode":"media_default"},
  "NetworkSettings":{"Ports":{"8096/tcp":[{"HostIp":"0.0.0.0","HostPort":"8097"}],"7359/udp":null}}},
 {"Config":{"Image":"postgres:16-alpine","Labels":{"com.docker.compose.project":"media","com.docker.compose.service":"db"}},
  "State":{"Status":"running"},"HostConfig":{"NetworkMode":"media_default"},"NetworkSettings":{"Ports":{"5432/tcp":null}}},
 {"Config":{"Image":"lscr.io/linuxserver/sonarr:latest","Labels":{"com.docker.compose.project":"hemb-sonarr","com.docker.compose.service":"sonarr"}},
  "State":{"Status":"exited"},"HostConfig":{"NetworkMode":"bridge"},"NetworkSettings":{"Ports":{}}},
 {"Config":{"Image":"nginx","Labels":{}},"State":{"Status":"running"},"HostConfig":{},"NetworkSettings":{}}
]`

func TestParse(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	list, err := Parse([]byte(inspect), cat)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "hemb-sonarr" || !list[0].HEMB || list[1].Name != "media" || list[1].HEMB {
		t.Fatalf("projects: %+v", list)
	}
	media := list[1]
	if media.Dir != "/opt/media" || len(media.Services) != 2 {
		t.Fatalf("media: %+v", media)
	}
	db, jf := media.Services[0], media.Services[1]
	if db.Component != "" {
		t.Errorf("postgres is used by several components and should match none, got %q", db.Component)
	}
	if jf.Component != "jellyfin" || jf.Ports["media-library"] != 8097 {
		t.Errorf("jellyfin: %+v", jf)
	}
	if list[0].Services[0].Component != "sonarr" || list[0].Services[0].State != "exited" {
		t.Errorf("hemb-sonarr: %+v", list[0].Services[0])
	}
}
