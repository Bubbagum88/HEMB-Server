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

func TestParseDockerState(t *testing.T) {
	const one = `[{"Name":"/hemb-sonarr-sonarr-1","Created":"2026-11-18T10:00:00.5Z","RestartCount":14,
  "Config":{"Image":"lscr.io/linuxserver/sonarr","Labels":{"com.docker.compose.project":"hemb-sonarr","com.docker.compose.service":"sonarr"}},
  "State":{"Status":"restarting","Restarting":true,"OOMKilled":true,"ExitCode":137,"Error":"","StartedAt":"2026-11-19T04:00:00Z","FinishedAt":"2026-11-19T04:00:30Z",
    "Health":{"Status":"unhealthy","Log":[{"ExitCode":0,"Output":"ok"},{"ExitCode":1,"Output":"  no answer on 8989\n"}]}},
  "HostConfig":{"NetworkMode":"bridge","RestartPolicy":{"Name":"unless-stopped"},"Memory":629145600},"NetworkSettings":{"Ports":{}}}]`
	list, err := Parse([]byte(one), nil)
	if err != nil {
		t.Fatal(err)
	}
	d := list[0].Services[0].Docker
	if d.Container != "hemb-sonarr-sonarr-1" || d.Restarts != 14 || !d.Restarting || !d.OOMKilled || d.ExitCode != 137 ||
		d.RestartPolicy != "unless-stopped" || d.MemoryLimitMB != 600 || d.Health != "unhealthy" || d.HealthLog != "no answer on 8989" ||
		d.StartedAt.IsZero() || d.Created.IsZero() {
		t.Errorf("docker state: %+v", d)
	}
}

func TestParseLooseAndRepackaged(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	const two = `[
 {"Name":"/binhex-radarr","Config":{"Image":"binhex/arch-radarr:latest","Labels":{}},"State":{"Status":"running"},"HostConfig":{"NetworkMode":"bridge"},"NetworkSettings":{"Ports":{"7878/tcp":[{"HostPort":"7878"}]}}},
 {"Name":"/jelly","Config":{"Image":"lscr.io/linuxserver/jellyfin","Labels":{}},"State":{"Status":"running"},"HostConfig":{"NetworkMode":"host"},"NetworkSettings":{"Ports":{}}},
 {"Name":"/x","Config":{"Image":"someone/jellyfin","Labels":{}},"State":{"Status":"running"},"HostConfig":{},"NetworkSettings":{}}]`
	list, err := parse([]byte(two), cat, true)
	if err != nil || len(list) != 3 {
		t.Fatalf("%v %+v", err, list)
	}
	want := []string{"radarr", "jellyfin", ""} // a stranger's image isn't guessed at
	for i, p := range list {
		if p.Name != "" || p.HEMB || p.Services[0].Component != want[i] {
			t.Errorf("%d: %+v, want %q", i, p, want[i])
		}
	}
	if list, _ := Parse([]byte(two), cat); len(list) != 0 {
		t.Errorf("Parse is for Compose projects only: %+v", list)
	}
}
