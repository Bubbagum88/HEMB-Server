package faulttest

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
)

// Docker is a fake Docker whose containers live in a file in the scenario's folder, so they survive a cut like a
// real daemon's would. Its Exec goes into verbs.Runner.Exec. Every command is two crash points: before Docker acts
// and after, before HEMB hears the answer.
type Docker struct {
	State string // the file: dir/docker.json
}

// Project is one Compose project as the fake keeps it.
type Project struct {
	Files []string `json:"files"` // the -f files of its last up
	Up    bool     `json:"up"`
}

func NewDocker(dir string) *Docker { return &Docker{State: filepath.Join(dir, "docker.json")} }

// Projects reads what is running.
func (d *Docker) Projects() map[string]Project {
	m := map[string]Project{}
	if b, err := os.ReadFile(d.State); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func (d *Docker) save(m map[string]Project) error {
	b, _ := json.MarshalIndent(m, "", "  ")
	h := atomicfile.Hook // the daemon's own file isn't HEMB's write: no crash points inside it
	atomicfile.Hook = nil
	defer func() { atomicfile.Hook = h }()
	return atomicfile.Write(d.State, b, 0o644)
}

// Exec answers the docker commands HEMB runs; anything else succeeds with no output.
func (d *Docker) Exec(_ context.Context, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	if Point("before " + short(cmd)) {
		return []byte("Error response from daemon: injected failure"), errors.New("exit status 1")
	}
	out, err := d.do(name, args)
	Point("after " + short(cmd))
	return out, err
}

func (d *Docker) do(name string, args []string) ([]byte, error) {
	if name != "docker" {
		return nil, nil
	}
	if len(args) >= 1 && args[0] == "info" {
		return []byte("json-file\n"), nil
	}
	if len(args) < 3 || args[0] != "compose" || args[1] != "-p" {
		return nil, nil
	}
	project := args[2]
	m := d.Projects()
	var files []string
	for i := 3; i < len(args); i++ {
		switch args[i] {
		case "-f":
			if i+1 < len(args) {
				files = append(files, args[i+1])
				i++
			}
		case "up":
			for _, f := range files {
				if _, err := os.Stat(f); err != nil {
					return []byte("open " + f + ": no such file"), errors.New("exit 1")
				}
			}
			m[project] = Project{Files: files, Up: true}
			return []byte("Container " + project + " Started\n"), d.save(m)
		case "down":
			delete(m, project)
			return []byte("Container " + project + " Removed\n"), d.save(m)
		case "ps":
			if p, ok := m[project]; ok && p.Up {
				return []byte(project + "\n"), nil
			}
			return nil, nil
		}
	}
	return nil, nil
}

// short keeps a command readable in a trace: file paths lose their folders.
func short(cmd string) string {
	f := strings.Fields(cmd)
	for i, x := range f {
		if filepath.IsAbs(x) {
			f[i] = filepath.Base(x)
		}
	}
	return strings.Join(slices.Clip(f), " ")
}
