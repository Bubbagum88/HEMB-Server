package catalog

import (
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// NZBGet's setup script gives a first start HEMB's folders and the categories the *arr apps ask for, adds only a
// missing category to a config the person has set up, and changes nothing on a second run.
func TestNZBGetSetupScript(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	dir := t.TempDir()
	start, conf := filepath.Join(dir, "start.conf"), filepath.Join(dir, "nzbget.conf")
	// the lines of NZBGet 26.3's own starting file that matter here
	theirs := "MainDir=/config\nDestDir=/downloads/completed\nInterDir=/downloads/intermediate\nCategory1.Name=Movies\n" +
		"Category1.DestDir=\nCategory2.Name=Series\nCategory3.Name=Music\nCategory4.Name=Software\n# RSS\n"
	if err := os.WriteFile(start, []byte(theirs), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(want string) string {
		t.Helper()
		cmd := exec.Command(py, "-I", "components/nzbget/hemb-setup.py")
		cmd.Env = append(os.Environ(), "CONFIG_DIR="+dir, "START="+start)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		b, err := os.ReadFile(conf)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != want {
			t.Errorf("nzbget.conf:\n%s\nwant:\n%s", b, want)
		}
		return string(out)
	}
	first := "MainDir=/config\nDestDir=/data/downloads/usenet/complete\nInterDir=/data/downloads/usenet/incomplete\nCategory1.Name=movies\n" +
		"Category1.DestDir=\nCategory2.Name=Series\nCategory3.Name=music\nCategory4.Name=Software\nCategory5.Name=tv\n# RSS\n"
	run(first)
	if out := run(first); out != "" {
		t.Errorf("a second run changed something: %s", out)
	}
	// set up by the person: their folders and spelling stay
	mine := "DestDir=/mine\nInterDir=/mine/part\nCategory1.Name=Movies\nCategory2.Name=music\nServer1.Host=news.example\n"
	if err := os.WriteFile(conf, []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	run("DestDir=/mine\nInterDir=/mine/part\nCategory1.Name=Movies\nCategory2.Name=music\nCategory3.Name=tv\nServer1.Host=news.example\n")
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
	if s := read(); !strings.Contains(s, "[misc]\napi_key = k1\n") || !strings.Contains(s, "complete_dir = /data/downloads/usenet/complete") ||
		!strings.Contains(s, "[categories]\n[[*]]\n") || !strings.Contains(s, "[[movies]]\n") || !strings.Contains(s, "[[tv]]\n") || !strings.Contains(s, "[[music]]\n") {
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

// qBittorrent's login script writes the login where the file's qBittorrent reads it: [Preferences] WebUI\... on a
// first start (and for older qBittorrent), [WebUI] once qBittorrent 5 has moved it there. A new user name and
// password replace the old ones, the older layout's leftovers go, and a second run changes nothing.
func TestQBittorrentLoginScript(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	conf := filepath.Join(t.TempDir(), "qBittorrent", "qBittorrent.conf")
	run := func(user, pw string) string {
		cmd := exec.Command(py, "-I", "components/qbittorrent/hemb-login.py")
		cmd.Env = append(os.Environ(), "WEBUI_USER="+user, "WEBUI_PASSWORD="+pw, "QBT_CONF="+conf)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	read := func() string { b, _ := os.ReadFile(conf); return string(b) }
	run("admin", "first-pw")
	if c := read(); !strings.Contains(c, "[Preferences]\nWebUI\\Username=admin\nWebUI\\Password_PBKDF2=") {
		t.Fatalf("first start:\n%s", c)
	}
	if out := run("admin", "first-pw"); out != "" {
		t.Fatalf("second run changed something: %s", out)
	}
	// qBittorrent 5 moved the login into [WebUI] and left the old keys behind
	moved := "[Meta]\nMigrationVersion=12\n\n[Preferences]\nWebUI\\Username=admin\nWebUI\\Password_PBKDF2=\"@ByteArray(x:y)\"\nConnection\\ResolvePeerCountries=true\n\n[WebUI]\nAddress=*\nPassword_PBKDF2=\"@ByteArray(a:b)\"\nUsername=admin\n"
	if err := os.WriteFile(conf, []byte(moved), 0o600); err != nil {
		t.Fatal(err)
	}
	run("root", "1234")
	c := read()
	if strings.Contains(c, "WebUI\\Username") || strings.Contains(c, "WebUI\\Password_PBKDF2") || strings.Contains(c, "Username=admin") {
		t.Fatalf("old login left behind:\n%s", c)
	}
	if !strings.Contains(c, "[WebUI]\nUsername=root\nPassword_PBKDF2=") || !strings.Contains(c, "Address=*") || !strings.Contains(c, "Connection\\ResolvePeerCountries=true") {
		t.Fatalf("[WebUI] login or other settings:\n%s", c)
	}
	if out := run("root", "1234"); out != "" {
		t.Fatalf("second run changed something: %s", out)
	}
	if out := run("root", "5678"); out == "" {
		t.Fatal("a new password changed nothing")
	}
}

// Jellyfin's login script does a reset once per request, with Jellyfin's own hash, unlocks the account, renames
// the only administrator when no user has HEMB's name, and never stops Jellyfin from starting (exit 0).
func TestJellyfinLoginScript(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	if exec.Command(py, "-I", "-c", "import sqlite3").Run() != nil {
		t.Skip("python3 has no sqlite3")
	}
	dir := t.TempDir()
	sql := func(code string) string {
		cmd := exec.Command(py, "-I", "-c", "import sqlite3,sys\nd=sqlite3.connect(sys.argv[1])\n"+code, filepath.Join(dir, "data", "jellyfin.db"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run := func(user, pw, request string) string {
		cmd := exec.Command(py, "-I", "components/jellyfin/hemb-login.py")
		cmd.Env = append(os.Environ(), "JF_CONFIG="+dir, "JELLYFIN_ADMIN_USER="+user, "JELLYFIN_ADMIN_PASSWORD="+pw, "JELLYFIN_LOGIN_RESET="+request)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	// no database yet: the first run makes the admin, so the request is done
	if out := run("admin", "pw", "r0"); !strings.Contains(out, "no users yet") {
		t.Fatalf("no database: %q", out)
	}
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	sql(`d.executescript("""CREATE TABLE Users (Id TEXT, Username TEXT, NormalizedUsername TEXT, Password TEXT, InvalidLoginAttemptCount INTEGER);
CREATE TABLE Permissions (Id INTEGER, Kind INTEGER, UserId TEXT, Value INTEGER);
INSERT INTO Users VALUES ('U1', 'admin', 'ADMIN', 'old', 3), ('U2', 'kid', 'KID', 'kid-pw', 0);
INSERT INTO Permissions VALUES (1, 0, 'U1', 1), (2, 2, 'U1', 1), (3, 0, 'U2', 0), (4, 2, 'U2', 0);""")`)
	if out := run("admin", "new pw", ""); out != "" {
		t.Fatalf("no request did something: %q", out)
	}
	if run("admin", "new pw", "r1") == "" {
		t.Fatal("a request did nothing")
	}
	got := sql(`print(d.execute("SELECT Password, InvalidLoginAttemptCount FROM Users WHERE Id='U1'").fetchone()[0]); print(d.execute("SELECT Value FROM Permissions WHERE UserId='U1' AND Kind=2").fetchone()[0])`)
	lines := strings.Split(got, "\n")
	f := strings.Split(lines[0], "$") // "", PBKDF2-SHA512, iterations=210000, SALT, HASH
	if len(f) != 5 || f[1] != "PBKDF2-SHA512" || f[2] != "iterations=210000" || lines[1] != "0" {
		t.Fatalf("after the reset: %q", got)
	}
	salt, _ := hex.DecodeString(f[3])
	want, err := pbkdf2.Key(sha512.New, "new pw", salt, 210000, 64)
	if err != nil || strings.ToUpper(hex.EncodeToString(want)) != f[4] {
		t.Fatalf("not Jellyfin's hash of the password: %q", lines[0])
	}
	if run("admin", "other", "r1") != "" || sql(`print(d.execute("SELECT Password FROM Users WHERE Id='U1'").fetchone()[0])`) != lines[0] {
		t.Fatal("the same request was done twice")
	}
	// HEMB's name isn't there: the only administrator takes it
	if out := run("root", "1234", "r2"); !strings.Contains(out, "admin is now root") {
		t.Fatalf("rename: %q", out)
	}
	if got := sql(`print(d.execute("SELECT Username, NormalizedUsername FROM Users WHERE Id='U1'").fetchone())`); got != "('root', 'ROOT')" {
		t.Fatalf("renamed to %s", got)
	}
	// two administrators and no user with HEMB's name: nothing changes, and it still exits 0
	sql(`d.execute("UPDATE Permissions SET Value=1 WHERE UserId='U2' AND Kind=0"); d.commit()`)
	if out := run("someone", "x", "r3"); !strings.Contains(out, "nothing changed") {
		t.Fatalf("two admins: %q", out)
	}
	if got := sql(`print(d.execute("SELECT Password FROM Users WHERE Id='U2'").fetchone()[0])`); got != "kid-pw" {
		t.Fatalf("another user's password changed: %s", got)
	}
}

// The login scripts go through the template verb, which fills in {name} for any option or setting: they must
// hold no such text, or a script would change with the person's answers.
func TestLoginScriptsHoldNoTemplateNames(t *testing.T) {
	names := regexp.MustCompile(`\{[A-Za-z0-9_.:-]+\}`)
	files, _ := filepath.Glob("components/*/hemb-*.*")
	if len(files) < 3 {
		t.Fatalf("found only %v", files)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if m := names.FindAllString(string(b), -1); len(m) > 0 {
			t.Errorf("%s: %v", f, m)
		}
	}
}
