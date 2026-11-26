package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDefaultIsValid(t *testing.T) {
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatalf("Default() doesn't validate: %v", err)
	}
	if c.HA.TokenFile == "" || c.StackDir == "" {
		t.Errorf("Default() is missing basics: %+v", c)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "hemb.json") // Save makes the folder
	c := Default()
	c.ServerName, c.ServerIP = "box", "192.168.1.50"
	c.Home = &Home{Kind: "existing", Layout: "one network", Networks: []string{"192.168.1.0/24"}, Devices: []string{"A NAS"}}
	c.Components = []Instance{
		{ID: "jellyfin", Install: true, Vars: map[string]string{"gpu": "intel-amd"}, Ports: map[string]int{"http": 8097}},
		{ID: "home-assistant", Host: "homeassistant.local"},
	}
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Path() != p {
		t.Errorf("Path() = %q, want %q", got.Path(), p)
	}
	if got.ServerIP != "192.168.1.50" || got.Home == nil || got.Home.Networks[0] != "192.168.1.0/24" {
		t.Errorf("lost values: %+v %+v", got, got.Home)
	}
	if len(got.Components) != 2 || got.Components[0].Vars["gpu"] != "intel-amd" || got.Components[0].Ports["http"] != 8097 {
		t.Errorf("components: %+v", got.Components)
	}
	if _, err := os.Stat(p + ".tmp"); !os.IsNotExist(err) {
		t.Error("Save left its temporary file behind")
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
			t.Errorf("hemb.json mode %v, want 0600", st.Mode().Perm())
		}
	}
}

func TestLoadFillsDefaults(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hemb.json")
	if err := os.WriteFile(p, []byte(`{"server_name":"box"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.ServerName != "box" || c.DataDir != Default().DataDir || c.HA.URL != Default().HA.URL {
		t.Errorf("missing keys should keep their defaults: %+v", c)
	}
}

func TestLoadErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(filepath.Join(dir, "missing.json")); !os.IsNotExist(err) {
		t.Errorf("missing file: got %v, want a not-exist error", err)
	}
	cases := map[string]string{
		"typo":     `{"sever_name":"box"}`, // unknown keys are refused, so a typo doesn't silently do nothing
		"bad json": `{"server_name":`,
		"relative": `{"data_dir":"srv/hemb"}`,
	}
	for name, body := range cases {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil {
			t.Errorf("%s: loaded without an error", name)
		}
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Config)
		want string // part of the error; empty: valid
	}{
		{"ok", func(c *Config) { c.Components = []Instance{{ID: "a", Install: true}, {ID: "b", Host: "nas.lan"}} }, ""},
		{"local host may install", func(c *Config) { c.Components = []Instance{{ID: "a", Host: "local", Install: true}} }, ""},
		{"relative media", func(c *Config) { c.MediaDir = "media" }, "media_dir must be an absolute path"},
		{"relative stack", func(c *Config) { c.StackDir = "./stack" }, "stack_dir must be an absolute path"},
		{"no id", func(c *Config) { c.Components = []Instance{{Host: "x"}} }, "a component has no id"},
		{"twice", func(c *Config) { c.Components = []Instance{{ID: "a"}, {ID: "a"}} }, "component a listed twice"},
		{"install elsewhere", func(c *Config) { c.Components = []Instance{{ID: "a", Host: "nas.lan", Install: true}} }, "only once that machine is paired"},
	}
	for _, tc := range cases {
		c := Default()
		tc.edit(&c)
		err := c.Validate()
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: got %v, want an error containing %q", tc.name, err, tc.want)
		}
	}
	// Save refuses an invalid config and writes nothing
	p := filepath.Join(t.TempDir(), "hemb.json")
	c := Default()
	c.DataDir = "relative"
	if err := c.Save(p); err == nil {
		t.Error("Save accepted an invalid config")
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Error("Save wrote an invalid config")
	}
}

func TestLocal(t *testing.T) {
	for host, want := range map[string]bool{"": true, "local": true, "192.168.1.9": false, "nas.lan": false} {
		if got := (Instance{Host: host}).Local(); got != want {
			t.Errorf("Local(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestToken(t *testing.T) {
	dir := t.TempDir()
	c := Default().WithPath(filepath.Join(dir, "hemb.json"))
	if c.TokenPath() != filepath.Join(dir, "ha-token") {
		t.Errorf("relative token file should sit beside the config: %q", c.TokenPath())
	}
	if c.Token() != "" {
		t.Error("token before one was saved")
	}
	if err := os.WriteFile(c.TokenPath(), []byte("  test-token \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c.Token() != "test-token" {
		t.Errorf("Token() = %q, want it trimmed", c.Token())
	}
	abs := filepath.Join(t.TempDir(), "elsewhere-token")
	c.HA.TokenFile = abs
	if c.TokenPath() != abs {
		t.Errorf("absolute token file moved: %q", c.TokenPath())
	}
}

func TestSecrets(t *testing.T) {
	dir := t.TempDir()
	c := Default().WithPath(filepath.Join(dir, "hemb.json"))
	if p := c.SecretPath("duplicati", "web_password"); p != filepath.Join(dir, "secrets", "duplicati.web_password") {
		t.Errorf("SecretPath = %q", p)
	}
	if _, ok := c.Secret("duplicati", "web_password"); ok {
		t.Error("secret reported as set before it was saved")
	}
	if err := c.SetSecret("duplicati", "web_password", "not-a-real-password"); err != nil {
		t.Fatal(err)
	}
	if v, ok := c.Secret("duplicati", "web_password"); !ok || v != "not-a-real-password" {
		t.Errorf("Secret() = %q, %v", v, ok)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(c.SecretPath("duplicati", "web_password")); st.Mode().Perm() != 0o600 {
			t.Errorf("secret file mode %v, want 0600", st.Mode().Perm())
		}
		if st, _ := os.Stat(filepath.Join(dir, "secrets")); st.Mode().Perm() != 0o700 {
			t.Errorf("secrets folder mode %v, want 0700", st.Mode().Perm())
		}
	}
	for _, bad := range []string{"two\nlines", "carriage\rreturn"} {
		if err := c.SetSecret("duplicati", "web_password", bad); err == nil {
			t.Errorf("SetSecret accepted %q", bad)
		}
	}
	// an empty or blank file counts as not set
	if err := os.WriteFile(c.SecretPath("plex", "plex_claim"), []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Secret("plex", "plex_claim"); ok {
		t.Error("blank secret counted as set")
	}
	// secrets never end up in hemb.json
	if err := c.Save(c.Path()); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(c.Path())
	if strings.Contains(string(b), "not-a-real-password") {
		t.Error("a secret leaked into hemb.json")
	}
}

func TestInstanceURL(t *testing.T) {
	for url, ok := range map[string]bool{
		"https://nas.lan:8920/jellyfin": true,
		"http://192.168.1.20:8989":      true,
		"nas.lan:8989":                  false,
		"ftp://nas.lan":                 false,
		"https://user:pw@nas.lan":       false,
	} {
		c := Default()
		c.Components = []Instance{{ID: "x", URL: url}}
		if err := c.Validate(); (err == nil) != ok {
			t.Errorf("%s: valid=%v, err=%v", url, ok, err)
		}
	}
	c := Default()
	c.Components = []Instance{{ID: "x", URL: "http://nas.lan", Install: true}}
	if c.Validate() == nil {
		t.Error("install with a url should be refused")
	}
}
