// Package haassets holds the Home Assistant packages in this folder, built into hemb so `hemb apply` can install
// them into Home Assistant's config folder (home_assistant.config_dir and .packages in hemb.json;
// docs/voice-adopt.md, phase 2 step 4). A new *.yaml in packages/ is picked up by the next build.
package haassets

import (
	"embed"
	"io/fs"
	"sort"
	"strings"
)

//go:embed packages/*.yaml
var files embed.FS

// Packages maps each package's name (the file name without .yaml) to its contents. Example files
// (*.example.yaml) are left out: they hold placeholders for the person to fill in.
func Packages() map[string][]byte {
	out := map[string][]byte{}
	entries, _ := fs.ReadDir(files, "packages")
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".yaml") || strings.HasSuffix(n, ".example.yaml") {
			continue
		}
		b, err := files.ReadFile("packages/" + n)
		if err == nil {
			out[strings.TrimSuffix(n, ".yaml")] = b
		}
	}
	return out
}

// Names lists the packages, sorted.
func Names() []string {
	var out []string
	for n := range Packages() {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
