package catalog

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Deluge's login script sets the web password as Deluge checks it (sha1(salt + password)), keeps web.conf's other
// settings, writes core.conf only on a first start, and changes nothing on a second run.
func TestDelugeLoginScript(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	dir := t.TempDir()
	run := func(pw string) string {
		cmd := exec.Command(py, "-I", "components/deluge/hemb-login.py")
		cmd.Env = append(os.Environ(), "DELUGE_WEB_PASSWORD="+pw, "TORRENT_PORT=6882", "CONFIG_DIR="+dir)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	settings := func(name string) map[string]any {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(strings.NewReader(string(b)))
		var version, s map[string]any
		if dec.Decode(&version) != nil || dec.Decode(&s) != nil {
			t.Fatalf("%s isn't two JSON objects: %s", name, b)
		}
		return s
	}
	matches := func(s map[string]any, pw string) bool {
		sum := sha1.Sum([]byte(s["pwd_salt"].(string) + pw))
		return hex.EncodeToString(sum[:]) == s["pwd_sha1"]
	}
	run("pw-1")
	if c := settings("core.conf"); c["download_location"] != "/data/downloads/torrents" || c["random_port"] != false {
		t.Fatalf("core.conf: %v", c)
	}
	if !matches(settings("web.conf"), "pw-1") {
		t.Fatal("web.conf password doesn't match")
	}
	if out := run("pw-1"); out != "" {
		t.Fatalf("second run changed something: %s", out)
	}
	// A person's own settings stay; a new password replaces the old one; core.conf is never rewritten.
	_ = os.WriteFile(filepath.Join(dir, "core.conf"), []byte(`{"file": 1, "format": 1}{"download_location": "/mine"}`), 0o644)
	web := settings("web.conf")
	web["theme"] = "gray"
	b, _ := json.Marshal(web)
	_ = os.WriteFile(filepath.Join(dir, "web.conf"), append([]byte(`{"file": 2, "format": 1}`), b...), 0o644)
	run("pw-2")
	if w := settings("web.conf"); !matches(w, "pw-2") || w["theme"] != "gray" {
		t.Fatalf("web.conf after a new password: %v", w)
	}
	if c := settings("core.conf"); c["download_location"] != "/mine" {
		t.Fatalf("core.conf was rewritten: %v", c)
	}
}

// SABnzbd's key script writes [misc] api_key (and the folders on a first start), changes only that line in an
// existing file, and changes nothing on a second run.
func TestSABnzbdKeyScript(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	dir := t.TempDir()
	ini := filepath.Join(dir, "sabnzbd.ini")
	run := func(key string) string {
		cmd := exec.Command(py, "-I", "components/sabnzbd/hemb-key.py")
		cmd.Env = append(os.Environ(), "SABNZBD_API_KEY="+key, "CONFIG_DIR="+dir)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	read := func() string { b, _ := os.ReadFile(ini); return string(b) }
	run("k1")
	if s := read(); !strings.Contains(s, "[misc]\napi_key = k1\n") || !strings.Contains(s, "complete_dir = /data/downloads/usenet/complete") {
		t.Fatalf("first start:\n%s", s)
	}
	if out := run("k1"); out != "" {
		t.Fatalf("second run changed something: %s", out)
	}
	mine := "__version__ = 19\n[misc]\nhost = ::\napi_key = old\ncomplete_dir = /mine\n[servers]\n[[news.example.com]]\nhost = news.example.com\n"
	_ = os.WriteFile(ini, []byte(mine), 0o644)
	run("k2")
	if want := strings.Replace(mine, "api_key = old\n", "", 1); read() != strings.Replace(want, "[misc]\n", "[misc]\napi_key = k2\n", 1) {
		t.Fatalf("existing file:\n%s", read())
	}
}
