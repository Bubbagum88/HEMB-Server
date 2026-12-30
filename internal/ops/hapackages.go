package ops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	haassets "github.com/Bubbagum88/hemb-server/home-assistant"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/hapkg"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// Home Assistant packages (docs/voice-adopt.md, phase 2 step 4): HEMB copies the packages named in
// home_assistant.packages into the packages folder of Home Assistant's config folder (haFolder), check-first (a file already the same is left
// alone). After a change it asks Home Assistant to check its configuration; when the check fails, the files are
// put back as they were, and when it passes Home Assistant reloads its YAML. HEMB never edits
// configuration.yaml: when the packages folder isn't included there, it says which lines to add.

// agentHAFolder reaches Home Assistant's config folder on a paired machine (tests replace it).
var agentHAFolder = func(cfg config.Config, host string) (hapkg.Folder, error) {
	return agent.For(cfg, host)
}

// haFolder is Home Assistant's config folder and how to name it to the person: home_assistant.config_dir when it's
// set, else the data folder of the Home Assistant HEMB installed, here or through a paired machine's agent. Nil when
// HEMB can't know (Home Assistant was set up some other way).
func haFolder(cfg config.Config) (hapkg.Folder, string, error) {
	if d := cfg.HA.ConfigDir; d != "" {
		return hapkg.Dir(d), d, nil
	}
	for _, in := range cfg.Components {
		if in.ID != "home-assistant" || !in.Install {
			continue
		}
		if in.Local() {
			d := agent.HAConfigDir(cfg)
			return hapkg.Dir(d), d, nil
		}
		f, err := agentHAFolder(cfg, in.Host)
		if err != nil {
			return nil, "", err
		}
		return f, "Home Assistant's config folder on " + placeLabel(cfg, in.Host), nil
	}
	return nil, "", nil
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
	folder, where, err := haFolder(p.Cfg)
	if err != nil {
		res(verbs.Outcome{Status: verbs.Failed, Detail: err.Error()})
		return
	}
	if folder == nil {
		res(verbs.Outcome{Status: verbs.Manual, Detail: "HEMB doesn't know where Home Assistant's config folder is",
			Text: `HEMB finds it by itself when HEMB installed Home Assistant, here or on a paired machine. Otherwise share Home Assistant's config folder with this machine ` +
				`(on Home Assistant OS: the Samba share add-on, then mount its "config" share here), and set "config_dir" under "home_assistant" in hemb.json to that folder. Then run apply again.`})
		return
	}
	state, have, err := folder.Read(ctx, names)
	switch {
	case errors.Is(err, hapkg.ErrNotConfig):
		res(verbs.Outcome{Status: verbs.Manual, Detail: fmt.Sprintf("%s isn't Home Assistant's config folder (no configuration.yaml)", where),
			Text: "Home Assistant writes configuration.yaml the first time it starts: check that it runs. If home_assistant.config_dir is set in hemb.json, check that it points at the folder holding configuration.yaml and that its share is mounted."})
		return
	case err != nil && unreachable(err):
		res(verbs.Outcome{Status: verbs.Manual, Detail: "can't reach the machine Home Assistant is on: " + err.Error(),
			Text: "Turn that machine on (its HEMB agent starts with it), then run apply again."})
		return
	case err != nil:
		res(verbs.Outcome{Status: verbs.Manual, Detail: fmt.Sprintf("couldn't read %s: %v", where, err),
			Text: "If configuration.yaml is the problem, Home Assistant's Developer tools, YAML, Check configuration shows where. Then run apply again."})
		return
	}
	if state != hapkg.Included {
		text := "Add these lines to configuration.yaml in " + where + ", restart Home Assistant once, then run apply again:\n" +
			"homeassistant:\n  packages: !include_dir_named packages"
		if state == hapkg.Other {
			text = "configuration.yaml in " + where + " already has a packages: line that includes something else. Make it include the packages folder (packages: !include_dir_named packages), restart Home Assistant once, then run apply again."
		}
		res(verbs.Outcome{Status: verbs.Manual, Detail: "Home Assistant doesn't load the packages folder yet", Text: text})
		return
	}

	change, back := map[string][]byte{}, map[string][]byte{} // back holds nil for a package that wasn't there
	var which []string
	for _, n := range names {
		if old, ok := have[n]; !ok || !bytes.Equal(old, all[n]) {
			change[n], back[n] = all[n], have[n]
			which = append(which, n)
		}
	}
	if len(which) == 0 {
		res(verbs.Outcome{Status: verbs.Done, Detail: "already current: " + strings.Join(names, ", ")})
		return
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
	putBack := func() error { // also when the person pressed Stop: an unchecked package must not stay
		bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		return folder.Write(bctx, back)
	}
	if err := folder.Write(ctx, change); err != nil {
		detail := "couldn't write into " + where + ": " + err.Error()
		if bad := putBack(); bad != nil {
			detail += " (and putting the files back failed: " + bad.Error() + ")"
		}
		res(verbs.Outcome{Status: verbs.Failed, Detail: detail})
		return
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
		if bad := putBack(); bad != nil {
			detail += " (and putting them back failed: " + bad.Error() + ": fix the files before restarting Home Assistant)"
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
