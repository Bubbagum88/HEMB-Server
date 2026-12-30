package main

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	haassets "github.com/Bubbagum88/hemb-server/home-assistant"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

// voicePhrases: hemb voice phrases lists the Home Assistant packages HEMB can keep current and turns them on and
// off (home_assistant.packages in hemb.json). hemb apply does the copying.
func voicePhrases(w io.Writer, path string, args []string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	all := haassets.Names()
	on := cfg.HA.Packages
	if slices.Contains(on, "*") {
		on = all
	}
	if len(args) == 0 {
		for _, n := range all {
			state := "off"
			if slices.Contains(on, n) {
				state = "on"
			}
			fmt.Fprintf(w, "  %-16s %s\n", n, state)
		}
		return nil
	}
	name := "hemb_media"
	if len(args) == 2 {
		name = args[1]
	}
	if len(args) > 2 || (args[0] != "on" && args[0] != "off") || (args[0] == "off" && len(args) != 2) {
		return errors.New(voiceUsage)
	}
	if !slices.Contains(all, name) {
		return fmt.Errorf("no phrases called %q: there are %s", name, strings.Join(all, ", "))
	}
	if slices.Contains(on, name) == (args[0] == "on") {
		fmt.Fprintf(w, "%s is already %s.\n", name, args[0])
		return nil
	}
	if args[0] == "on" {
		cfg.HA.Packages = append(slices.Clone(on), name)
	} else {
		cfg.HA.Packages = slices.DeleteFunc(slices.Clone(on), func(n string) bool { return n == name })
	}
	if err := cfg.Save(path); err != nil {
		return err
	}
	if args[0] == "on" {
		fmt.Fprintf(w, "%s is on. Run hemb apply to put it into Home Assistant.\n", name)
	} else {
		fmt.Fprintf(w, "%s is off: HEMB stops updating it. To take the sentences out, delete packages/%s.yaml in Home Assistant's config folder and restart Home Assistant.\n", name, name)
	}
	return nil
}
