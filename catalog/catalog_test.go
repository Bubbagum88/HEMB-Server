package catalog

import "testing"

// Every manifest in the repo must load and validate: known verbs and probes, files present, every need
// meetable by some component.
func TestCatalogIsValid(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.List) < 10 {
		t.Fatalf("only %d components loaded", len(cat.List))
	}
	for _, err := range cat.Validate() {
		t.Error(err)
	}
	for _, c := range cat.List {
		if len(c.Install) == 0 && c.Check == nil {
			t.Errorf("%s: neither installable nor checkable", c.ID)
		}
		if c.Settings.URL == "" && c.Settings.Note == "" {
			t.Errorf("%s: no settings page or note (where do people go to change it?)", c.ID)
		}
	}
}

func TestProviders(t *testing.T) {
	cat, _ := Load()
	got := map[string]bool{}
	for _, c := range cat.Providers("tts", "wyoming") {
		got[c.ID] = true
	}
	if !got["wyoming-piper"] || !got["echo-stt"] {
		t.Fatalf("tts/wyoming providers: %v", got)
	}
}

func TestStepWhen(t *testing.T) {
	vars := map[string]string{"backup_target": "usb"}
	cases := map[string]bool{"": true, "backup_target=usb": true, "backup_target=sftp": false,
		"backup_target!=sftp": true, "backup_target!=usb": false}
	for when, want := range cases {
		if got := (Step{When: when}).Applies(vars); got != want {
			t.Errorf("when %q with %v: got %v, want %v", when, vars, got, want)
		}
	}
}
