// Package hapkg reads and writes the Home Assistant packages HEMB keeps in Home Assistant's config folder, whether
// that folder is on this machine or on one whose agent does it (internal/agent).
package hapkg

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
)

// ErrNotConfig means a folder has no configuration.yaml: it isn't Home Assistant's config folder.
var ErrNotConfig = errors.New("no configuration.yaml there")

// Folder is Home Assistant's config folder.
type Folder interface {
	// Read says how configuration.yaml loads packages, and gives the named packages that are there now.
	Read(ctx context.Context, names []string) (Include, map[string][]byte, error)
	// Write puts packages in place by name; a nil one is removed.
	Write(ctx context.Context, files map[string][]byte) error
}

var nameOK = regexp.MustCompile(`^[a-z0-9][a-z0-9_]*$`)

// Dir is a config folder on this machine.
type Dir string

func (d Dir) path(name string) (string, error) {
	if !nameOK.MatchString(name) { // names can come from another machine: never a path
		return "", fmt.Errorf("%q isn't a package name", name)
	}
	return filepath.Join(string(d), "packages", name+".yaml"), nil
}

func (d Dir) Read(_ context.Context, names []string) (Include, map[string][]byte, error) {
	conf, err := os.ReadFile(filepath.Join(string(d), "configuration.yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		return Missing, nil, ErrNotConfig
	} else if err != nil {
		return Missing, nil, err
	}
	inc, err := ReadInclude(conf)
	if err != nil {
		return Missing, nil, fmt.Errorf("configuration.yaml isn't valid YAML: %w", err)
	}
	have := map[string][]byte{}
	for _, n := range names {
		p, err := d.path(n)
		if err != nil {
			return inc, nil, err
		}
		b, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return inc, nil, err
		}
		have[n] = append([]byte{}, b...) // never nil: nil means there's no such file
	}
	return inc, have, nil
}

func (d Dir) Write(_ context.Context, files map[string][]byte) error {
	if _, err := os.Stat(filepath.Join(string(d), "configuration.yaml")); err != nil {
		return ErrNotConfig
	}
	for n := range files {
		if _, err := d.path(n); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Join(string(d), "packages"), 0o755); err != nil {
		return err
	}
	var bad []error
	for n, b := range files {
		p, _ := d.path(n)
		var err error
		if b == nil {
			if err = os.Remove(p); errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
		} else {
			err = atomicfile.Write(p, b, 0o644)
		}
		if err != nil {
			bad = append(bad, err)
		}
	}
	return errors.Join(bad...)
}

// ReadInclude says how configuration.yaml loads packages: Included when homeassistant: packages: includes the
// packages folder (!include_dir_named or !include_dir_merge_named), Other when packages: is set to something else,
// Missing when there's none. Home Assistant's own tags (!secret, !include...) are fine.
func ReadInclude(conf []byte) (Include, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(conf, &doc); err != nil {
		return Missing, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return Missing, nil // empty
	}
	ha := mapValue(doc.Content[0], "homeassistant")
	if ha == nil || ha.Tag == "!!null" {
		return Missing, nil
	}
	if ha.Kind != yaml.MappingNode {
		return Other, nil // homeassistant: !include somewhere-else.yaml: HEMB can't see inside
	}
	pk := mapValue(ha, "packages")
	switch {
	case pk == nil:
		return Missing, nil
	case pk.Kind == yaml.ScalarNode && (pk.Tag == "!include_dir_named" || pk.Tag == "!include_dir_merge_named") &&
		strings.TrimSuffix(strings.TrimSpace(pk.Value), "/") == "packages":
		return Included, nil
	}
	return Other, nil
}

// Include is how configuration.yaml loads packages.
type Include string

const (
	Missing  Include = "missing"
	Included Include = "included"
	Other    Include = "other"
)

// mapValue is the value under key in a YAML mapping, or nil.
func mapValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}
