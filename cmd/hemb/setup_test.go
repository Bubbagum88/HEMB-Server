package main

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

// The setup questions read os.Stdin and print to os.Stdout. These tests type the answers into a file
// that stands in for the keyboard and read back what was printed. Every test must answer every question:
// when input runs out, prompt stops the program, as it does for a person who closes the terminal.

// captureStdout runs f with os.Stdout going to a file and returns what it printed.
func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	tmp, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = tmp
	defer func() { os.Stdout = old }()
	f()
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(tmp)
	tmp.Close()
	return string(b)
}

// withStdin makes os.Stdin read the given lines for the rest of the test.
func withStdin(t *testing.T, lines ...string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = old; f.Close() })
}

func reader(lines ...string) *bufio.Reader {
	return bufio.NewReader(strings.NewReader(strings.Join(lines, "\n") + "\n"))
}

func loadCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

// pickNumber is the number setupFresh shows for a component.
func pickNumber(t *testing.T, cat *catalog.Catalog, id string) string {
	t.Helper()
	for i, c := range sortedByCategory(cat.List) {
		if c.ID == id {
			return strconv.Itoa(i + 1)
		}
	}
	t.Fatalf("%s isn't in the catalog", id)
	return ""
}

func TestAskRepeatsUntilValid(t *testing.T) {
	var got string
	out := captureStdout(t, func() { got = ask(reader("maybe", "  Y  "), "> ", "y", "n") })
	if got != "y" {
		t.Errorf("ask = %q, want y (trimmed, lower case)", got)
	}
	if !strings.Contains(out, "please answer y, n") {
		t.Errorf("no hint after a wrong answer:\n%s", out)
	}
	// "" first in opts means Enter is a valid answer
	captureStdout(t, func() { got = ask(reader(""), "> ", "", "y", "n") })
	if got != "" {
		t.Errorf("Enter: ask = %q, want empty", got)
	}
	// without "" in opts, Enter is asked again
	captureStdout(t, func() { got = ask(reader("", "2"), "> ", "1", "2") })
	if got != "2" {
		t.Errorf("ask = %q, want 2", got)
	}
}

func TestNonEmpty(t *testing.T) {
	if got := nonEmpty([]string{"", "y", "", "n"}); strings.Join(got, ",") != "y,n" {
		t.Errorf("nonEmpty = %v", got)
	}
}

func TestAskDevices(t *testing.T) {
	var home config.Home
	n := strconv.Itoa(len(deviceKinds) + 1) // "something else"
	out := captureStdout(t, func() { askDevices(reader("1, 4 99 x "+n, "A weather station"), &home) })
	want := []string{deviceKinds[0], deviceKinds[3], "A weather station"}
	if strings.Join(home.Devices, "|") != strings.Join(want, "|") {
		t.Errorf("devices %q, want %q", home.Devices, want)
	}
	if !strings.Contains(out, `skipping "99"`) || !strings.Contains(out, `skipping "x"`) {
		t.Errorf("bad picks weren't reported:\n%s", out)
	}
	// Enter: no devices, and earlier answers are replaced
	captureStdout(t, func() { askDevices(reader(""), &home) })
	if len(home.Devices) != 0 {
		t.Errorf("devices after Enter: %q", home.Devices)
	}
}

func TestAskNetwork(t *testing.T) {
	var home config.Home
	// a bad entry and a too-big network are asked again; a bare address means the /24 around it
	out := captureStdout(t, func() {
		askNetwork(reader("2", "not-a-network", "10.0.0.0/8", "192.168.1.0/24, 10.20.30.40 172.16.5.9/23"), &home)
	})
	if home.Layout != "several networks" {
		t.Errorf("layout %q", home.Layout)
	}
	want := "192.168.1.0/24|10.20.30.0/24|172.16.4.0/23"
	if got := strings.Join(home.Networks, "|"); got != want {
		t.Errorf("networks %q, want %q", got, want)
	}
	for _, s := range []string{`"not-a-network" isn't a list number`, "/22 or smaller", "using the network around it, 10.20.30.0/24",
		"Smart devices on a separate network"} {
		if !strings.Contains(out, s) {
			t.Errorf("output is missing %q:\n%s", s, out)
		}
	}

	// one network, none listed: nothing may be scanned
	home = config.Home{Networks: []string{"192.168.1.0/24"}}
	out = captureStdout(t, func() { askNetwork(reader("1", ""), &home) })
	if home.Layout != "one network" || len(home.Networks) != 0 {
		t.Errorf("one network, Enter: %+v", home)
	}
	if strings.Contains(out, "Smart devices on a separate network") {
		t.Error("the separate-network note was shown for one network")
	}

	captureStdout(t, func() { askNetwork(reader("3", ""), &home) })
	if home.Layout != "not sure" {
		t.Errorf("layout %q, want not sure", home.Layout)
	}
}

func TestSetVar(t *testing.T) {
	in := config.Instance{ID: "jellyfin"}
	setVar(&in, "gpu", "none", "none")
	if in.Vars != nil {
		t.Errorf("default value was stored: %v", in.Vars)
	}
	setVar(&in, "gpu", "nvidia", "none")
	if in.Vars["gpu"] != "nvidia" {
		t.Errorf("vars %v", in.Vars)
	}
	setVar(&in, "gpu", "none", "none") // back to the default: dropped
	if _, ok := in.Vars["gpu"]; ok {
		t.Errorf("vars %v", in.Vars)
	}
}

func TestCanInstall(t *testing.T) {
	cat := loadCatalog(t)
	for id, want := range map[string]bool{"jellyfin": true, "mealie": true, "home-assistant": true, "kodi": false} {
		c, _ := cat.Get(id)
		if got := canInstall(c); got != want {
			t.Errorf("canInstall(%s) = %v, want %v", id, got, want)
		}
	}
	// HEMB can install Home Assistant Container, but setup connects to the one the person has
	if c, _ := cat.Get("home-assistant"); !c.ConnectFirst {
		t.Error("home-assistant should be connect_first")
	}
}

func TestAskOptions(t *testing.T) {
	cat := loadCatalog(t)
	cfg := config.Default().WithPath(filepath.Join(t.TempDir(), "hemb.json"))

	// choice: a number picks; Enter keeps the default and stores nothing
	in := config.Instance{ID: "jellyfin", Install: true}
	captureStdout(t, func() {
		if err := askOptions(reader("3"), cfg, cat, &in, false); err != nil {
			t.Fatal(err)
		}
	})
	if in.Vars["gpu"] != "nvidia" {
		t.Errorf("jellyfin vars %v, want gpu=nvidia", in.Vars)
	}
	captureStdout(t, func() { _ = askOptions(reader(""), cfg, cat, &in, false) })
	if in.Vars["gpu"] != "nvidia" {
		t.Errorf("Enter should keep the current answer: %v", in.Vars)
	}

	// path and bool: a typed value is stored, a default one isn't
	in = config.Instance{ID: "immich", Install: true}
	captureStdout(t, func() { _ = askOptions(reader("/photos/here", "n"), cfg, cat, &in, false) })
	if in.Vars["photos_dir"] != "/photos/here" || in.Vars["machine_learning"] != "false" {
		t.Errorf("immich vars %v", in.Vars)
	}
	if _, ok := in.Vars["db_password"]; ok {
		t.Error("a generated secret was asked")
	}

	// secrets go to their file, never into the instance
	in = config.Instance{ID: "duplicati", Install: true}
	captureStdout(t, func() {
		if err := askOptions(reader("", "not-a-real-password"), cfg, cat, &in, false); err != nil {
			t.Fatal(err)
		}
	})
	if v, ok := cfg.Secret("duplicati", "web_password"); !ok || v != "not-a-real-password" {
		t.Errorf("secret not saved: %q", v)
	}
	for k, v := range in.Vars {
		if strings.Contains(v, "not-a-real-password") {
			t.Errorf("secret stored in vars[%s]", k)
		}
	}
	// a second run says it's set, and Enter keeps it
	out := captureStdout(t, func() { _ = askOptions(reader("", ""), cfg, cat, &in, false) })
	if !strings.Contains(out, "already set") {
		t.Errorf("didn't say the secret is set:\n%s", out)
	}
	if v, _ := cfg.Secret("duplicati", "web_password"); v != "not-a-real-password" {
		t.Errorf("Enter replaced the secret: %q", v)
	}

	in = config.Instance{ID: "not-a-thing"}
	if err := askOptions(reader(""), cfg, cat, &in, false); err == nil {
		t.Error("an unknown component was accepted")
	}
}

func TestSetupFresh(t *testing.T) {
	cat := loadCatalog(t)
	path := filepath.Join(t.TempDir(), "hemb.json")
	withStdin(t,
		"1",     // a fresh install
		"1", "", // one network, none to scan
		"3", // a home server
		"x "+pickNumber(t, cat, "mealie")+","+pickNumber(t, cat, "home-assistant")+" "+pickNumber(t, cat, "plex"), // picks
		"192.168.1.10", // Home Assistant's address (HEMB doesn't install it)
		"", "",         // plex: no claim token, keep gpu
	)
	out := captureStdout(t, func() {
		if err := cmdSetup(path); err != nil {
			t.Fatal(err)
		}
	})
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if cfg.Home == nil || cfg.Home.Kind != "fresh" || cfg.Home.Layout != "one network" || cfg.Home.Devices[0] != deviceKinds[2] {
		t.Errorf("home %+v", cfg.Home)
	}
	got := map[string]config.Instance{}
	for _, in := range cfg.Components {
		got[in.ID] = in
	}
	if !got["mealie"].Install || !got["plex"].Install {
		t.Errorf("installable picks aren't marked to install: %+v", cfg.Components)
	}
	if ha := got["home-assistant"]; ha.Install || ha.Host != "192.168.1.10" {
		t.Errorf("home assistant %+v", ha)
	}
	if cfg.HA.URL != "http://192.168.1.10:8123" {
		t.Errorf("HA url %q", cfg.HA.URL)
	}
	if !strings.Contains(out, `skipping "x"`) || strings.Contains(out, "Looking for running pieces") {
		t.Errorf("unexpected output:\n%s", out)
	}
}

func TestSetupFreshLeavesOutUnsetUpPrograms(t *testing.T) {
	cat := loadCatalog(t)
	path := filepath.Join(t.TempDir(), "hemb.json")
	withStdin(t, "1", "1", "", "",
		pickNumber(t, cat, "home-assistant")+" "+pickNumber(t, cat, "mealie"),
		"", // Home Assistant isn't set up yet
	)
	out := captureStdout(t, func() {
		if err := cmdSetup(path); err != nil {
			t.Fatal(err)
		}
	})
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Components) != 1 || cfg.Components[0].ID != "mealie" {
		t.Errorf("components %+v", cfg.Components)
	}
	if !strings.Contains(out, "left out") {
		t.Errorf("didn't say Home Assistant was left out:\n%s", out)
	}
}

func TestSetupFreshKeepsExistingConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hemb.json")
	old := config.Default()
	old.Components = []config.Instance{{ID: "jellyfin", Install: true}}
	if err := old.Save(path); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	withStdin(t, "1", "1", "", "", "") // fresh, ..., then Enter at "Start over?" (default No)
	out := captureStdout(t, func() {
		if err := cmdSetup(path); err != nil {
			t.Fatal(err)
		}
	})
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Error("the existing config changed")
	}
	if !strings.Contains(out, "already a config here with 1 component") || !strings.Contains(out, "Kept the existing config") {
		t.Errorf("output:\n%s", out)
	}
}

func TestSetupExistingWithoutNetworksDoesNotScan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hemb.json")
	withStdin(t, "2", "1", "", "1 2", "") // existing, one network, none to scan, devices, save (Enter = yes)
	out := captureStdout(t, func() {
		if err := cmdSetup(path); err != nil {
			t.Fatal(err)
		}
	})
	if strings.Contains(out, "Looking for running pieces") {
		t.Fatalf("scanned without a network to look on:\n%s", out)
	}
	if !strings.Contains(out, "No networks to look on, so I won't scan") {
		t.Errorf("didn't explain why it won't scan:\n%s", out)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Home == nil || cfg.Home.Kind != "existing" || len(cfg.Home.Devices) != 2 || len(cfg.Home.Networks) != 0 {
		t.Errorf("home %+v", cfg.Home)
	}
}

func TestSetupOtherNoteAndNotSaved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hemb.json")
	withStdin(t, "4", "Moving house next month", "3", "192.168.7.0/24", "", "n", "n") // other, note, ..., don't look, don't save
	out := captureStdout(t, func() {
		if err := cmdSetup(path); err != nil {
			t.Fatal(err)
		}
	})
	if strings.Contains(out, "Looking for running pieces") {
		t.Fatalf("scanned after being told not to:\n%s", out)
	}
	if !strings.Contains(out, "Not saved.") {
		t.Errorf("output:\n%s", out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("a config was written after the person said no")
	}

	// the same answers, saved this time: the note and the network are kept
	withStdin(t, "4", "Moving house next month", "3", "192.168.7.0/24", "", "n", "y")
	captureStdout(t, func() {
		if err := cmdSetup(path); err != nil {
			t.Fatal(err)
		}
	})
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Home.Kind != "other" || cfg.Home.Note != "Moving house next month" || cfg.Home.Networks[0] != "192.168.7.0/24" {
		t.Errorf("home %+v", cfg.Home)
	}
}

func TestSetupReinstallFromOldConfig(t *testing.T) {
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "backup", "hemb.json")
	old := config.Default()
	old.ServerName = "old-box"
	old.Components = []config.Instance{{ID: "jellyfin", Install: true, Vars: map[string]string{"gpu": "nvidia"}}}
	if err := old.Save(oldPath); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "new", "hemb.json")
	withStdin(t,
		"3", "1", "", "", // reinstall, one network, no networks, no devices
		"2",                        // I have the old hemb.json
		filepath.Join(dir, "nope"), // wrong path: asked again
		`"`+oldPath+`"`,            // quotes from a copied path are fine
		"",                         // save (Enter = yes)
	)
	out := captureStdout(t, func() {
		if err := cmdSetup(path); err != nil {
			t.Fatal(err)
		}
	})
	if strings.Contains(out, "Looking for running pieces") {
		t.Fatalf("scanned without a network to look on:\n%s", out)
	}
	if !strings.Contains(out, "can't use that") {
		t.Errorf("a wrong path wasn't reported:\n%s", out)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if cfg.ServerName != "old-box" || len(cfg.Components) != 1 || cfg.Components[0].Vars["gpu"] != "nvidia" {
		t.Errorf("the old config wasn't carried over: %+v", cfg)
	}
	if cfg.Home == nil || cfg.Home.Kind != "reinstall" {
		t.Errorf("home %+v", cfg.Home)
	}
	if !strings.Contains(out, "hemb check") {
		t.Errorf("no next steps:\n%s", out)
	}
}

func TestSetupReinstallNothingToSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hemb.json")
	withStdin(t, "3", "1", "", "", "3") // reinstall, ..., rebuild from what's running (nothing, with no networks)
	out := captureStdout(t, func() {
		if err := cmdSetup(path); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "Nothing to save yet") {
		t.Errorf("output:\n%s", out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("an empty config was written")
	}
}

func TestScanNeedsANetwork(t *testing.T) {
	cat := loadCatalog(t)
	if _, err := scanNetwork(cat, nil); err == nil {
		t.Error("scanNetwork ran with no network")
	}
	path := filepath.Join(t.TempDir(), "hemb.json")
	err := cmdScan(path, nil)
	if err == nil || !strings.Contains(err.Error(), "HEMB doesn't guess") {
		t.Errorf("hemb scan with no network and no config: %v", err)
	}
	if err := cmdScan(path, []string{"192.168.1.5"}); err == nil {
		t.Error("hemb scan accepted an address that isn't a network")
	}
}

func TestCmdAddAndOptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hemb.json")
	withStdin(t, "2") // jellyfin's gpu: intel-amd
	captureStdout(t, func() {
		if err := cmdAdd(path, []string{"jellyfin"}); err != nil {
			t.Fatal(err)
		}
		if err := cmdAdd(path, []string{"home-assistant", "192.168.1.10"}); err != nil {
			t.Fatal(err)
		}
	})
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Components) != 2 || !cfg.Components[0].Install || cfg.Components[0].Vars["gpu"] != "intel-amd" ||
		cfg.Components[1].Host != "192.168.1.10" {
		t.Fatalf("components %+v", cfg.Components)
	}

	for _, args := range [][]string{nil, {"not-a-thing"}, {"jellyfin"}, {"home-assistant"}} {
		if err := cmdAdd(path, args); err == nil {
			t.Errorf("hemb add %v: no error", args)
		}
	}

	out := captureStdout(t, func() {
		if err := cmdOptions(path, []string{"jellyfin"}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "intel-amd") {
		t.Errorf("options listing:\n%s", out)
	}
	captureStdout(t, func() {
		if err := cmdOptions(path, []string{"jellyfin", "gpu=none"}); err != nil {
			t.Fatal(err)
		}
	})
	cfg, _ = config.Load(path)
	if _, ok := cfg.Components[0].Vars["gpu"]; ok {
		t.Errorf("setting the default should drop the var: %v", cfg.Components[0].Vars)
	}
	for _, args := range [][]string{nil, {"jellyfin", "gpu=amiga"}, {"jellyfin", "nope=1"}, {"jellyfin", "gpu"}, {"mealie"}, {"not-a-thing"}} {
		if err := cmdOptions(path, args); err == nil {
			t.Errorf("hemb options %v: no error", args)
		}
	}
}
