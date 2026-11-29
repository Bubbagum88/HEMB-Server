package catalog

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Compose is the part of a compose file HEMB reads: each service's image, network mode, ports, volumes and
// devices, in the order the file lists the services. Docker Compose itself does the rest: HEMB never rewrites
// compose files, it only reads them (the resource table, the folders to make, the catalog checks).
type Compose struct {
	Services []ComposeService
}

// ComposeService is one service of a compose file.
type ComposeService struct {
	Name        string
	Image       string
	NetworkMode string
	Ports       int // how many ports: entries
	Volumes     []ComposeVolume
	Devices     []string // host side of each devices: entry
}

// ComposeVolume is one volumes: entry, short ("host:container[:ro]") or long form (type/source/target).
type ComposeVolume struct {
	Type     string // "bind" or "volume" (also tmpfs, npipe, ...)
	Source   string // a host path for a bind mount, a volume name for a named volume
	Target   string
	ReadOnly bool
}

// placeholder is a catalog template variable: {data_dir}, {secret:app.key}, {param.port}. A bare one isn't
// valid YAML ("- {data_dir}/x:/y" would start a flow mapping), so ParseCompose swaps each for a plain word
// first and puts it back in the values it returns. Docker's own ${VAR} expansions are left alone.
var placeholder = regexp.MustCompile(`\{[a-z][a-z0-9_]*(?:[.:][a-z0-9_.]+)?\}`)

// placeholderWord is the plain word a placeholder stands in as while the YAML is parsed.
var placeholderWord = regexp.MustCompile(`hembvar([0-9]+)x`)

// ParseCompose reads a compose file, a catalog template ({vars} and all) or one HEMB has written.
func ParseCompose(text string) (Compose, error) {
	var vars []string
	text = placeholder.ReplaceAllStringFunc(text, func(v string) string {
		vars = append(vars, v)
		return "hembvar" + strconv.Itoa(len(vars)-1) + "x"
	})
	restore := func(s string) string {
		if len(vars) == 0 {
			return s
		}
		return placeholderWord.ReplaceAllStringFunc(s, func(w string) string {
			i, err := strconv.Atoi(placeholderWord.FindStringSubmatch(w)[1])
			if err != nil || i >= len(vars) {
				return w
			}
			return vars[i]
		})
	}

	var doc struct {
		Services yaml.Node `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return Compose{}, fmt.Errorf("compose file: %w", err)
	}
	var out Compose
	if doc.Services.Kind == 0 { // no services: key
		return out, nil
	}
	if doc.Services.Kind != yaml.MappingNode {
		return out, fmt.Errorf("compose file: line %d: services: should be a mapping", doc.Services.Line)
	}
	for i := 0; i+1 < len(doc.Services.Content); i += 2 {
		name, node := doc.Services.Content[i], doc.Services.Content[i+1]
		var svc struct {
			Image       string      `yaml:"image"`
			NetworkMode string      `yaml:"network_mode"`
			Ports       []yaml.Node `yaml:"ports"`
			Volumes     []yaml.Node `yaml:"volumes"`
			Devices     []yaml.Node `yaml:"devices"`
		}
		if err := node.Decode(&svc); err != nil {
			return Compose{}, fmt.Errorf("compose file: service %s: %w", restore(name.Value), err)
		}
		s := ComposeService{Name: restore(name.Value), Image: restore(svc.Image), NetworkMode: restore(svc.NetworkMode), Ports: len(svc.Ports)}
		for _, v := range svc.Volumes {
			vol, err := composeVolume(&v)
			if err != nil {
				return Compose{}, fmt.Errorf("compose file: service %s: %w", s.Name, err)
			}
			vol.Source, vol.Target = restore(vol.Source), restore(vol.Target)
			s.Volumes = append(s.Volumes, vol)
		}
		for _, d := range svc.Devices {
			if d.Kind == yaml.ScalarNode { // "/dev/dri:/dev/dri"; the long form names no host path HEMB needs
				host, _, _ := strings.Cut(restore(d.Value), ":")
				s.Devices = append(s.Devices, host)
			}
		}
		out.Services = append(out.Services, s)
	}
	return out, nil
}

// composeVolume reads one volumes: entry. In the short form a source that is a path (/x, ./x, ~/x, or a
// catalog placeholder, which always stands for a path) makes a bind mount, anything else names a volume.
func composeVolume(n *yaml.Node) (ComposeVolume, error) {
	if n.Kind == yaml.MappingNode {
		var long struct {
			Type     string `yaml:"type"`
			Source   string `yaml:"source"`
			Target   string `yaml:"target"`
			ReadOnly bool   `yaml:"read_only"`
		}
		if err := n.Decode(&long); err != nil {
			return ComposeVolume{}, fmt.Errorf("line %d: %w", n.Line, err)
		}
		return ComposeVolume(long), nil
	}
	if n.Kind != yaml.ScalarNode {
		return ComposeVolume{}, fmt.Errorf("line %d: a volume should be a string or a mapping", n.Line)
	}
	parts := strings.Split(n.Value, ":")
	if len(parts) == 1 { // "/data": an anonymous volume
		return ComposeVolume{Type: "volume", Target: parts[0]}, nil
	}
	v := ComposeVolume{Type: "volume", Source: parts[0], Target: parts[1]}
	if strings.HasPrefix(v.Source, "/") || strings.HasPrefix(v.Source, ".") || strings.HasPrefix(v.Source, "~") ||
		placeholderWord.MatchString(v.Source) && strings.HasPrefix(v.Source, "hembvar") {
		v.Type = "bind"
	}
	if len(parts) > 2 {
		for _, opt := range strings.Split(parts[len(parts)-1], ",") {
			v.ReadOnly = v.ReadOnly || opt == "ro"
		}
	}
	return v, nil
}

// Images lists the image of every service that names one, in file order.
func (c Compose) Images() []string {
	var out []string
	for _, s := range c.Services {
		if s.Image != "" {
			out = append(out, s.Image)
		}
	}
	return out
}
