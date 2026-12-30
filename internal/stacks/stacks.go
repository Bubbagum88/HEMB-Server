// Package stacks finds the Docker Compose projects already running on this machine, from the labels Compose puts
// on every container, and says which catalog programs are in them. It only reads: HEMB never changes a stack it
// didn't create, and only connects to one after the person says yes.
package stacks

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
)

// Project is one Compose project and its containers.
type Project struct {
	Name     string    `json:"name"`
	Dir      string    `json:"dir,omitempty"`   // where its compose file lives
	Files    string    `json:"files,omitempty"` // its compose files
	HEMB     bool      `json:"hemb"`            // made by HEMB (project hemb-<id>)
	Services []Service `json:"services"`
}

// Service is one container of a project.
type Service struct {
	Name      string         `json:"name"`
	Image     string         `json:"image"`
	State     string         `json:"state"`           // running, exited, ...
	HostNet   bool           `json:"host_network"`    // network_mode: host
	Published map[int]int    `json:"published"`       // container port -> port on this machine
	Component string         `json:"component"`       // catalog id it matches ("" = none)
	CompName  string         `json:"component_name"`  // that component's name
	Ports     map[string]int `json:"ports,omitempty"` // endpoint kind -> port on this machine, where it differs from the catalog
	Docker    DockerState    `json:"docker"`          // Docker's own record of the container: restarts, exit, health
}

// DockerState is what Docker itself knows about a container, beyond "running": the restart policy and how often
// it has used it, how the last run ended, and the image's health check. Read from the same docker inspect.
type DockerState struct {
	Container     string    `json:"container"`                 // container name (for docker logs)
	RestartPolicy string    `json:"restart_policy,omitempty"`  // no, always, unless-stopped, on-failure
	Restarts      int       `json:"restarts"`                  // times Docker restarted it since it was created
	Restarting    bool      `json:"restarting,omitempty"`      // waiting to be restarted again right now
	OOMKilled     bool      `json:"oom_killed,omitempty"`      // its last run was killed for lack of memory
	ExitCode      int       `json:"exit_code"`                 // how its last run ended (0 while running)
	Error         string    `json:"error,omitempty"`           // why Docker couldn't start it
	MemoryLimitMB int64     `json:"memory_limit_mb,omitempty"` // its own memory cap (0 = none)
	Health        string    `json:"health,omitempty"`          // starting, healthy, unhealthy ("" = no health check)
	HealthLog     string    `json:"health_log,omitempty"`      // the last health check's output, when it failed
	Created       time.Time `json:"created"`
	StartedAt     time.Time `json:"started_at"`
	FinishedAt    time.Time `json:"finished_at"`
}

// container is the part of `docker inspect` that's read.
type container struct {
	Config struct {
		Image  string
		Labels map[string]string
	}
	Name    string
	Created time.Time
	State   struct {
		Status                string
		Restarting, OOMKilled bool
		ExitCode              int
		Error                 string
		StartedAt, FinishedAt time.Time
		Health                *struct {
			Status string
			Log    []struct {
				ExitCode int
				Output   string
			}
		}
	}
	RestartCount int
	HostConfig   struct {
		NetworkMode   string
		RestartPolicy struct{ Name string }
		Memory        int64
	}
	NetworkSettings struct {
		Ports map[string][]struct{ HostIP, HostPort string }
	}
}

// List asks Docker for every container (running or not) and groups the Compose ones by project.
func List(ctx context.Context, cat *catalog.Catalog) ([]Project, error) {
	return list(ctx, cat, "--filter", "label=com.docker.compose.project")
}

// ListAll is List plus the containers no Compose project made (docker run, a NAS's own app page, Portainer): each
// is a project of its own with an empty Name, and its service is named after the container.
func ListAll(ctx context.Context, cat *catalog.Catalog) ([]Project, error) { return list(ctx, cat) }

func list(ctx context.Context, cat *catalog.Catalog, filter ...string) ([]Project, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ids, err := exec.CommandContext(ctx, "docker", append([]string{"ps", "-aq"}, filter...)...).Output()
	if err != nil {
		return nil, fmt.Errorf("docker ps: %w (is Docker running, and is this run with sudo?)", err)
	}
	if strings.TrimSpace(string(ids)) == "" {
		return nil, nil
	}
	out, err := exec.CommandContext(ctx, "docker", append([]string{"inspect"}, strings.Fields(string(ids))...)...).Output()
	if err != nil {
		return nil, fmt.Errorf("docker inspect: %w", err)
	}
	return parse(out, cat, len(filter) == 0)
}

// Parse reads `docker inspect` output, for the containers of Compose projects.
func Parse(inspect []byte, cat *catalog.Catalog) ([]Project, error) {
	return parse(inspect, cat, false)
}

func parse(inspect []byte, cat *catalog.Catalog, loose bool) ([]Project, error) {
	var cs []container
	if err := json.Unmarshal(inspect, &cs); err != nil {
		return nil, err
	}
	byImage := images(cat)
	projects := map[string]*Project{}
	for _, c := range cs {
		l := c.Config.Labels
		name := l["com.docker.compose.project"]
		key, service := name, l["com.docker.compose.service"]
		if name == "" {
			if !loose {
				continue
			}
			service = strings.TrimPrefix(c.Name, "/")
			key = "/" + service // no project name has a slash
		}
		p := projects[key]
		if p == nil {
			p = &Project{Name: name, Dir: l["com.docker.compose.project.working_dir"], Files: l["com.docker.compose.project.config_files"],
				HEMB: strings.HasPrefix(name, "hemb-")}
			projects[key] = p
		}
		s := Service{Name: service, Image: c.Config.Image, State: c.State.Status,
			HostNet: c.HostConfig.NetworkMode == "host", Published: map[int]int{}, Docker: dockerState(c)}
		for spec, binds := range c.NetworkSettings.Ports {
			port, proto, _ := strings.Cut(spec, "/")
			cp, err := strconv.Atoi(port)
			if err != nil || proto != "tcp" || len(binds) == 0 {
				continue
			}
			if hp, err := strconv.Atoi(binds[0].HostPort); err == nil {
				s.Published[cp] = hp
			}
		}
		if comp, ok := match(byImage, s.Image); ok {
			s.Component, s.CompName = comp.ID, comp.Name
			s.Ports = moved(comp, s)
		}
		p.Services = append(p.Services, s)
	}
	var list []Project
	for _, p := range projects {
		sort.Slice(p.Services, func(i, j int) bool { return p.Services[i].Name < p.Services[j].Name })
		list = append(list, *p)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Name != list[j].Name {
			return list[i].Name < list[j].Name
		}
		return list[i].Services[0].Name < list[j].Services[0].Name
	})
	return list, nil
}

// repackagers publish other people's programs under the program's own name (binhex puts arch- before it), with the
// program's usual ports.
var repackagers = map[string]string{"linuxserver": "", "hotio": "", "binhex": "arch-"}

// match finds the component an image is: the catalog's own image for it, or the same program from a repackager.
func match(byImage map[string]catalog.Component, image string) (catalog.Component, bool) {
	img := Normalize(image)
	if c, ok := byImage[img]; ok {
		return c, true
	}
	parts := strings.Split(img, "/")
	if len(parts) < 2 {
		return catalog.Component{}, false
	}
	prefix, ok := repackagers[parts[len(parts)-2]]
	if !ok {
		return catalog.Component{}, false
	}
	name := strings.TrimPrefix(parts[len(parts)-1], prefix)
	for _, c := range byImage {
		if c.ID == name {
			return c, true
		}
	}
	return catalog.Component{}, false
}

func dockerState(c container) DockerState {
	d := DockerState{Container: strings.TrimPrefix(c.Name, "/"), RestartPolicy: c.HostConfig.RestartPolicy.Name,
		Restarts: c.RestartCount, Restarting: c.State.Restarting, OOMKilled: c.State.OOMKilled, ExitCode: c.State.ExitCode,
		Error: c.State.Error, MemoryLimitMB: c.HostConfig.Memory >> 20, Created: c.Created, StartedAt: c.State.StartedAt, FinishedAt: c.State.FinishedAt}
	if h := c.State.Health; h != nil {
		d.Health = h.Status
		if n := len(h.Log); n > 0 && h.Log[n-1].ExitCode != 0 {
			d.HealthLog = strings.TrimSpace(h.Log[n-1].Output)
		}
	}
	return d
}

// moved: the endpoints this container publishes on another port than the catalog's (8097 instead of 8096).
// Only the catalog's own port is matched: when the program listens inside on something else, the person
// is asked to check it.
func moved(c catalog.Component, s Service) map[string]int {
	if s.HostNet {
		return nil
	}
	out := map[string]int{}
	for _, e := range c.Provides {
		if hp, ok := s.Published[e.Port]; ok && hp != e.Port {
			out[e.Kind] = hp
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// images maps the main image of every installable component (programImage, in its compose.yaml) to it.
// Images used by more than one component (databases, Redis) match none.
func images(cat *catalog.Catalog) map[string]catalog.Component {
	m := map[string]catalog.Component{}
	if cat == nil { // listing projects only, without matching programs
		return m
	}
	shared := map[string]bool{}
	for _, c := range cat.List {
		for _, st := range c.Install {
			if st.Verb != "install" {
				continue
			}
			b, err := c.File(st.File)
			if err != nil {
				break
			}
			cf, err := catalog.ParseCompose(string(b))
			if err != nil {
				break
			}
			if main := programImage(cf, c.ID); main != "" {
				img := Normalize(main)
				if prev, ok := m[img]; ok && prev.ID != c.ID {
					shared[img] = true
				}
				m[img] = c
			}
			break
		}
	}
	for img := range shared {
		delete(m, img)
	}
	return m
}

// programImage is the program's own image in its compose file: the service named after the component, else the
// first one with an image. Helpers (a one-off login container, a database) can come before it.
func programImage(cf catalog.Compose, id string) string {
	for _, s := range cf.Services {
		if s.Name == id && s.Image != "" {
			return s.Image
		}
	}
	if imgs := cf.Images(); len(imgs) > 0 {
		return imgs[0]
	}
	return ""
}

// Normalize drops the tag, digest and default registry, so ghcr.io/x/y:1.2 and ghcr.io/x/y match, and so do
// jellyfin/jellyfin and docker.io/jellyfin/jellyfin:latest.
func Normalize(image string) string {
	if i := strings.Index(image, "${"); i >= 0 { // a tag from the environment: ${IMMICH_VERSION:-release}
		image = image[:i]
	}
	if i := strings.Index(image, "@"); i >= 0 {
		image = image[:i]
	}
	image = strings.TrimSuffix(image, ":")
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		image = image[:i]
	}
	image = strings.TrimPrefix(image, "docker.io/")
	image = strings.TrimPrefix(image, "index.docker.io/")
	image = strings.TrimPrefix(image, "library/")
	return strings.ToLower(image)
}
