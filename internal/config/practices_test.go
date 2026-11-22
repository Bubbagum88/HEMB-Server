package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPractices(t *testing.T) {
	load := func(practices string) (Config, error) {
		t.Helper()
		p := filepath.Join(t.TempDir(), "hemb.json")
		body := `{"data_dir": "/srv/hemb", "media_dir": "/srv/hemb/media", "stack_dir": "/opt/hemb/stack", "components": []`
		if practices != "" {
			body += `, "practices": ` + practices
		}
		if err := os.WriteFile(p, []byte(body+"}"), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(p)
	}
	for _, tc := range []struct {
		json  string
		size  string
		files int
		on    bool
	}{
		{"", "10m", 3, true}, // no section: the safe default
		{`{}`, "10m", 3, true},
		{`{"log_rotation": true}`, "10m", 3, true},
		{`{"log_rotation": false}`, "", 0, false},
		{`{"log_rotation": {"max_size": "50m"}}`, "50m", 3, true},
		{`{"log_rotation": {"max_size": "1g", "max_file": 7}}`, "1g", 7, true},
	} {
		c, err := load(tc.json)
		if err != nil {
			t.Errorf("%s: %v", tc.json, err)
			continue
		}
		size, files, on := c.Logs()
		if size != tc.size || files != tc.files || on != tc.on {
			t.Errorf("%s: got %s %d %v", tc.json, size, files, on)
		}
	}
	for _, bad := range []string{
		`{"log_rotation": {"max_size": "10MB"}}`,
		`{"log_rotation": {"max_file": 500}}`,
		`{"log_rotation": {"size": "10m"}}`,
		`{"log_rotation": "yes"}`,
		`{"proxy": {}}`, // settings arrive with their features; until then they are refused, not ignored
	} {
		if _, err := load(bad); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
	// Saving keeps an explicit "off" as false, and a default config writes no section at all.
	c := Default()
	c.Practices = &Practices{LogRotation: &LogRotation{Off: true}}
	p := filepath.Join(t.TempDir(), "hemb.json")
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `"log_rotation": false`) {
		t.Errorf("off not saved as false:\n%s", b)
	}
	if err := Default().Save(p); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); strings.Contains(string(b), "practices") {
		t.Errorf("a default config grew a practices section:\n%s", b)
	}
}

func TestHABackupPractice(t *testing.T) {
	c := Default()
	if !c.BackupHA() {
		t.Fatal("on by default")
	}
	off := false
	c.Practices = &Practices{HABackup: &off}
	if c.BackupHA() {
		t.Fatal("ha_backup false")
	}
	var p Practices
	if err := json.Unmarshal([]byte(`{"ha_backup": false}`), &p); err != nil || p.HABackup == nil || *p.HABackup {
		t.Fatalf("%+v %v", p, err)
	}
}
