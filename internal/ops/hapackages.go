package ops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	haassets "github.com/Bubbagum88/hemb-server/home-assistant"
	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// Home Assistant packages (docs/voice-adopt.md, phase 2 step 4): HEMB copies the packages named in
// home_assistant.packages into home_assistant.config_dir/packages, check-first (a file already the same is left
// alone). After a change it asks Home Assistant to check its configuration; when the check fails, the files are
// put back as they were, and when it passes Home Assistant reloads its YAML. HEMB never edits
// configuration.yaml: when the packages folder isn't included there, it says which lines to add.

// haPackages says how configuration.yaml loads packages: packagesOK when homeassistant: packages: includes the
// packages folder (!include_dir_named or !include_dir_merge_named), packagesOther when packages: is set to
// something else, packagesMissing when there's none. Home Assistant's own tags (!secret, !include...) are fine.
func haPackages(conf []byte) (int, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(conf, &doc); err != nil {
		return packagesMissing, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return packagesMissing, nil // empty
	}
	ha := mapValue(doc.Content[0], "homeassistant")
	if ha == nil || ha.Tag == "!!null" {
		return packagesMissing, nil
	}
	if ha.Kind != yaml.MappingNode {
		return packagesOther, nil // homeassistant: !include somewhere-else.yaml: HEMB can't see inside
	}
	pk := mapValue(ha, "packages")
	switch {
	case pk == nil:
		return packagesMissing, nil
	case pk.Kind == yaml.ScalarNode && (pk.Tag == "!include_dir_named" || pk.Tag == "!include_dir_merge_named") &&
		strings.TrimSuffix(strings.TrimSpace(pk.Value), "/") == "packages":
		return packagesOK, nil
	}
	return packagesOther, nil
}

const (
	packagesMissing = iota
	packagesOK
	packagesOther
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

func applyHAPackages(ctx context.Context, p *engine.Plan, r *verbs.Runner, gate *haGate, emit func(StepResult)) {
	ha := p.Cfg.HA
	if len(ha.Packages) == 0 {
		return
	}
	res := func(o verbs.Outcome) { emit(StepResult{"home-assistant", "packages", o}) }
	all := haassets.Packages()
	var names []string
	for _, n := range ha.Packages {
		if n == "*" {
			names = haassets.Names()
			break
		}
		if _, ok := all[n]; !ok {
			res(verbs.Outcome{Status: verbs.Manual, Detail: fmt.Sprintf("there's no Home Assistant package %q", n),
				Text: "home_assistant.packages in hemb.json can name: " + strings.Join(haassets.Names(), ", ") + `, or "*" for all.`})
			return
		}
		names = append(names, n)
	}
	sort.Strings(names)
	if ha.ConfigDir == "" {
		res(verbs.Outcome{Status: verbs.Manual, Detail: "HEMB doesn't know where Home Assistant's config folder is",
			Text: `Share Home Assistant's config folder with this machine (on Home Assistant OS: the Samba share add-on, then mount its "config" share here), ` +
				`and set "config_dir" under "home_assistant" in hemb.json to that folder. Then run apply again.`})
		return
	}
	confYAML, err := os.ReadFile(filepath.Join(ha.ConfigDir, "configuration.yaml"))
	if err != nil {
		res(verbs.Outcome{Status: verbs.Manual, Detail: fmt.Sprintf("%s isn't Home Assistant's config folder (no configuration.yaml): %v", ha.ConfigDir, errors.Unwrap(err)),
			Text: "Check that the share is mounted and that home_assistant.config_dir points at the folder holding configuration.yaml."})
		return
	}
	state, err := haPackages(confYAML)
	if err != nil {
		res(verbs.Outcome{Status: verbs.Manual, Detail: fmt.Sprintf("configuration.yaml in %s isn't valid YAML: %v", ha.ConfigDir, err),
			Text: "Fix configuration.yaml (Home Assistant's Developer tools, YAML, Check configuration shows where), then run apply again."})
		return
	}
	if state != packagesOK {
		text := "Add these lines to configuration.yaml in Home Assistant (File editor, or the share), restart Home Assistant once, then run apply again:\n" +
			"homeassistant:\n  packages: !include_dir_named packages"
		if state == packagesOther {
			text = "configuration.yaml already has a packages: line that includes something else. Make it include the packages folder (packages: !include_dir_named packages), restart Home Assistant once, then run apply again."
		}
		res(verbs.Outcome{Status: verbs.Manual, Detail: "Home Assistant doesn't load the packages folder yet", Text: text})
		return
	}

	dir := filepath.Join(ha.ConfigDir, "packages")
	type change struct {
		path string
		old  []byte // nil: the file is new
	}
	var changes []change
	for _, n := range names {
		path := filepath.Join(dir, n+".yaml")
		old, err := os.ReadFile(path)
		if err == nil && bytes.Equal(old, all[n]) {
			continue
		}
		if err != nil {
			old = nil
		}
		changes = append(changes, change{path, old})
	}
	if len(changes) == 0 {
		res(verbs.Outcome{Status: verbs.Done, Detail: "already current: " + strings.Join(names, ", ")})
		return
	}
	var which []string
	for _, c := range changes {
		which = append(which, strings.TrimSuffix(filepath.Base(c.path), ".yaml"))
	}
	if r.DryRun {
		res(verbs.Outcome{Status: verbs.Planned, Detail: "copy into Home Assistant's packages folder, check and reload: " + strings.Join(which, ", ")})
		return
	}
	if !r.HA.HasToken() {
		res(verbs.Outcome{Status: verbs.Manual, Detail: "HEMB has no Home Assistant token, so it can't check and reload after copying",
			Text: "Save a long-lived token on the setup page's Smart home step, then run apply again."})
		return
	}
	if !gate.ready(ctx, p, r, emit) {
		res(verbs.Outcome{Status: verbs.Manual, Detail: "not copied: Home Assistant's backup didn't work", Text: "Fix the backup (above), then run apply again."})
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		res(verbs.Outcome{Status: verbs.Failed, Detail: err.Error()})
		return
	}
	putBack := func() []string {
		var bad []string
		for _, c := range changes {
			var err error
			if c.old == nil {
				err = os.Remove(c.path)
			} else {
				err = atomicfile.Write(c.path, c.old, 0o644)
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				bad = append(bad, err.Error())
			}
		}
		return bad
	}
	for _, c := range changes {
		n := strings.TrimSuffix(filepath.Base(c.path), ".yaml")
		if err := atomicfile.Write(c.path, all[n], 0o644); err != nil {
			putBack()
			res(verbs.Outcome{Status: verbs.Failed, Detail: "couldn't write " + c.path + ": " + err.Error()})
			return
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	valid, errs, err := r.HA.CheckConfig(cctx)
	if err != nil || !valid {
		why := errs
		if err != nil {
			why = err.Error()
		}
		detail := "Home Assistant's configuration check failed, so the packages were put back as they were: " + why
		if bad := putBack(); len(bad) > 0 {
			detail += " (and putting them back failed: " + strings.Join(bad, "; ") + ": fix the files before restarting Home Assistant)"
		}
		res(verbs.Outcome{Status: verbs.Failed, Detail: detail})
		return
	}
	if err := r.HA.ReloadAll(cctx); err != nil {
		res(verbs.Outcome{Status: verbs.Failed, Detail: "copied " + strings.Join(which, ", ") + ", but Home Assistant didn't reload: " + err.Error(),
			Text: "Restart Home Assistant (Settings > the menu at the top right > Restart) to load them."})
		return
	}
	res(verbs.Outcome{Status: verbs.Done, Detail: "copied into Home Assistant, checked and reloaded: " + strings.Join(which, ", ")})
}
