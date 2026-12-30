package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/adopt"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/probe"
	"github.com/Bubbagum88/hemb-server/internal/scan"
)

const voiceUsage = `usage:
  hemb voice adopt               take over the voice assistant Home Assistant already runs
  hemb voice phrases             the sentences HEMB can add to Home Assistant, and which are on
  hemb voice phrases on [name]   add them at the next hemb apply (no name: hemb_media, for Jellyfin, books and meals)
  hemb voice phrases off <name>  stop keeping them current (the file in Home Assistant stays)`

// cmdVoice: hemb voice adopt takes over a voice assistant that was set up before HEMB (docs/voice-adopt.md).
func cmdVoice(path string, args []string) error {
	if len(args) > 0 && args[0] == "phrases" {
		return voicePhrases(os.Stdout, path, args[1:])
	}
	if len(args) == 0 || args[0] != "adopt" {
		return errors.New(voiceUsage)
	}
	cfg, err := config.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no config at %s yet: run hemb setup first (pick \"An existing setup\")", path)
	} else if err != nil {
		return err
	}
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	return voiceAdopt(bufio.NewReader(os.Stdin), path, cfg, cat, probeName, scan.IdentifyAt)
}

// echoAPIPort is where a rooted Echo's firmware serves the ESPHome native API (the standard is 6053).
const echoAPIPort = 26053

// probeName asks a Wyoming service its name (the title Home Assistant gave its entry).
func probeName(ctx context.Context, host string, port int) (string, error) {
	return probe.WyomingName(ctx, host, strconv.Itoa(port))
}

type identifier func(ctx context.Context, cat *catalog.Catalog, host string, port int) []scan.Found

func voiceAdopt(in *bufio.Reader, path string, cfg config.Config, cat *catalog.Catalog,
	name func(context.Context, string, int) (string, error), identify identifier) error {
	if cfg.Token() == "" {
		return fmt.Errorf("HEMB needs a Home Assistant token to read your voice setup: in Home Assistant open your profile, "+
			"Security > Long-lived access tokens > Create, and save it in %s", cfg.TokenPath())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	fmt.Printf("Reading the voice setup in Home Assistant (%s). Nothing there is changed.\n\n", cfg.HA.URL)
	c := ha.New(cfg.HA.URL, cfg.Token())
	ws, err := c.Dial(ctx)
	if err != nil {
		return fmt.Errorf("Home Assistant at %s: %w", cfg.HA.URL, err)
	}
	defer ws.Close()
	inv, err := adopt.Read(ctx, adopt.Source{C: c, WS: ws})
	if err != nil {
		return err
	}
	if len(inv.Pipelines) == 0 {
		fmt.Println("Home Assistant has no Assist pipeline yet, so there's nothing to adopt. The setup page's Voice step builds one.")
		return nil
	}

	pipe, ok := inv.Pipeline("")
	if len(inv.Pipelines) > 1 || !ok {
		fmt.Println("Home Assistant has these Assist pipelines:")
		var opts []string
		for i, p := range inv.Pipelines {
			mark := ""
			if p.ID == inv.Preferred {
				mark = " (preferred)"
			}
			fmt.Printf("  %d) %s%s\n", i+1, p.Name, mark)
			opts = append(opts, strconv.Itoa(i+1))
		}
		q := "Which one should HEMB keep? "
		if ok {
			q = "Which one should HEMB keep? [Enter: the preferred one] "
			opts = append([]string{""}, opts...)
		}
		if a := ask(in, q, opts...); a != "" {
			n, _ := strconv.Atoi(a)
			pipe = inv.Pipelines[n-1]
		}
	}
	fmt.Printf("\nYour pipeline %q:\n", pipe.Name)
	for _, l := range adopt.Describe(inv, pipe) {
		fmt.Println("  " + l)
	}
	if agent, _ := inv.Engine("agent", pipe.ConversationEngine); agent.Platform != "" && agent.Platform != "homeassistant" {
		fmt.Printf("  The agent's settings and API key stay in Home Assistant (the %s integration). HEMB never reads them.\n", agent.Platform)
	}

	// The speech programs: the person says where each runs; HEMB asks it to be sure it's the same one.
	var progs []adopt.Program
	for _, e := range inv.Speech(pipe) {
		roles := rolesOf(inv, pipe, e.EntryID)
		fmt.Printf("\n%s gives this pipeline its %s.\n", e.EntryTitle, strings.Join(roleWords(roles), " and "))
		for {
			a := prompt(in, "Where does it run? host or host:port (Enter: skip, HEMB leaves it to Home Assistant) ")
			if a == "" {
				break
			}
			host, port := splitAddr(a, 10300)
			got, err := name(ctx, host, port)
			if err != nil {
				fmt.Printf("  %s:%d didn't answer like a speech service (%v). Try again, or Enter to skip.\n", host, port, err)
				continue
			}
			if got != e.EntryTitle {
				fmt.Printf("  %s:%d calls itself %q, not %q: that's another service. Try again, or Enter to skip.\n", host, port, got, e.EntryTitle)
				continue
			}
			found := sure(identify(ctx, cat, host, port))
			if len(found) == 0 {
				fmt.Printf("  It answers, but HEMB's catalog doesn't know this program, so Home Assistant keeps handling it.\n")
				break
			}
			comp, _ := cat.Get(found[0].ID)
			fmt.Printf("  Found %s.\n", comp.Name)
			progs = append(progs, adopt.Program{Component: comp.ID, Host: host, Port: port, Kind: roles[0], Roles: roles})
			break
		}
	}

	// Voice satellites (a rooted Echo and other ESPHome devices): optional, they keep working either way.
	for _, e := range inv.ESPHome {
		a := prompt(in, fmt.Sprintf("\nESPHome device %q: its address, so HEMB can check it (Enter: skip) ", e.Title))
		if a == "" {
			continue
		}
		host, port := splitAddr(a, echoAPIPort)
		found := sure(identify(ctx, cat, host, port))
		if len(found) == 0 && !strings.Contains(a, ":") {
			// a rooted Echo's ESPHome API is on 26053; other ESPHome devices use the standard 6053
			port = 6053
			found = sure(identify(ctx, cat, host, port))
		}
		if len(found) == 0 {
			fmt.Printf("  %s:%d didn't answer like a device HEMB knows; skipped.\n", host, port)
			continue
		}
		comp, _ := cat.Get(found[0].ID)
		fmt.Printf("  Found %s.\n", comp.Name)
		progs = append(progs, adopt.Program{Component: comp.ID, Host: host, Port: port, Kind: "satellite"})
	}

	if ask(in, fmt.Sprintf("\nAdopt this setup? HEMB keeps %q and changes nothing until you run apply. [y/N] ", pipe.Name), "", "y", "n") != "y" {
		fmt.Println("Nothing saved.")
		return nil
	}
	did := adopt.Record(&cfg, cat, inv, pipe, progs)
	snap, err := adopt.Save(cfg, inv)
	if err != nil {
		return fmt.Errorf("saving the snapshot: %w", err)
	}
	if err := cfg.Save(path); err != nil {
		return err
	}
	fmt.Println()
	for _, d := range did {
		fmt.Println("  - " + d)
	}
	fmt.Printf("\nSaved. A copy of every pipeline as it is now (no keys) is in %s.\n", snap)
	fmt.Println("hemb check tests each piece; sudo hemb apply --dry-run shows what apply would do.")
	return nil
}

// rolesOf lists what the pipeline uses one Wyoming entry for.
func rolesOf(inv adopt.Inventory, p ha.Pipeline, entryID string) []string {
	var out []string
	for role, id := range map[string]string{"stt": p.STTEngine, "tts": p.TTSEngine, "wake": p.WakeWordEntity} {
		if e, ok := inv.Engine(role, id); ok && e.EntryID == entryID {
			out = append(out, role)
		}
	}
	order := map[string]int{"stt": 0, "tts": 1, "wake": 2}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && order[out[j]] < order[out[j-1]]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func roleWords(roles []string) []string {
	words := map[string]string{"stt": "speech-to-text", "tts": "voice", "wake": "wake word"}
	var out []string
	for _, r := range roles {
		out = append(out, words[r])
	}
	return out
}

// splitAddr reads host or host:port.
func splitAddr(a string, port int) (string, int) {
	if h, p, err := net.SplitHostPort(a); err == nil {
		if n, err := strconv.Atoi(p); err == nil {
			return h, n
		}
	}
	return a, port
}

func sure(found []scan.Found) []scan.Found {
	var out []scan.Found
	for _, f := range found {
		if f.Sure {
			out = append(out, f)
		}
	}
	return out
}
