package hapkg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A folder without configuration.yaml is refused, names can't leave the packages folder, and nil removes a file.
func TestDir(t *testing.T) {
	ctx := context.Background()
	d := Dir(t.TempDir())
	if _, _, err := d.Read(ctx, nil); !errors.Is(err, ErrNotConfig) {
		t.Errorf("read without configuration.yaml: %v", err)
	}
	if err := d.Write(ctx, map[string][]byte{"a": []byte("x")}); !errors.Is(err, ErrNotConfig) {
		t.Errorf("write without configuration.yaml: %v", err)
	}
	conf := filepath.Join(string(d), "configuration.yaml")
	if err := os.WriteFile(conf, []byte("homeassistant:\n  packages: !include_dir_named packages\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"../configuration", "a/b", "", ".x", "A"} {
		if err := d.Write(ctx, map[string][]byte{n: nil}); err == nil {
			t.Errorf("name %q must be refused", n)
		}
	}
	if err := d.Write(ctx, map[string][]byte{"a": []byte("one"), "b": {}}); err != nil {
		t.Fatal(err)
	}
	inc, have, err := d.Read(ctx, []string{"a", "b", "c"})
	if err != nil || inc != Included || string(have["a"]) != "one" || have["b"] == nil || have["c"] != nil {
		t.Fatalf("%s %q %v", inc, have, err)
	}
	if err := d.Write(ctx, map[string][]byte{"a": nil, "c": nil}); err != nil {
		t.Fatal(err)
	}
	if _, have, _ := d.Read(ctx, []string{"a"}); len(have) != 0 {
		t.Errorf("not removed: %q", have)
	}
}

func TestReadInclude(t *testing.T) {
	for _, c := range []struct {
		name, conf string
		want       Include
	}{
		{"empty", "", Missing},
		{"none", "default_config:\nhttp:\n  server_port: 8123\n", Missing},
		{"bare homeassistant", "homeassistant:\n", Missing},
		{"named", "default_config:\nhomeassistant:\n  name: Home\n  packages: !include_dir_named packages\n", Included},
		{"merge named, slash", "homeassistant:\n  packages: !include_dir_merge_named packages/\n", Included},
		{"flow style", "homeassistant: {packages: !include_dir_named packages}\n", Included},
		{"other folder", "homeassistant:\n  packages: !include_dir_named my_packages\n", Other},
		{"inline packages", "homeassistant:\n  packages:\n    pack_1:\n      sensor: []\n", Other},
		{"homeassistant included", "homeassistant: !include ha.yaml\n", Other},
		{"packages under another key", "frontend:\n  themes: !include_dir_merge_named themes\nautomation: !include automations.yaml\nlogger:\n  packages: x\n", Missing},
		{"secrets and comments", "# managed by hand\nhomeassistant:\n  latitude: !secret lat\n  packages: !include_dir_named packages # HEMB\n", Included},
	} {
		got, err := ReadInclude([]byte(c.conf))
		if err != nil || got != c.want {
			t.Errorf("%s: got %s, %v; want %s", c.name, got, err, c.want)
		}
	}
	if _, err := ReadInclude([]byte("homeassistant:\n  packages: [\n")); err == nil {
		t.Error("broken YAML: want an error")
	}
}
