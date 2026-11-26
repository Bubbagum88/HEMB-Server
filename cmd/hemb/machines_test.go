package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

func TestMachineSet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hemb.json")
	cfg := config.Default()
	cfg.Machines = map[string]config.Machine{"NAS.lan": {Name: "NAS"}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	devnull, _ := os.Open(os.DevNull)
	stdout := os.Stdout
	os.Stdout = devnull
	defer func() { os.Stdout = stdout }()

	if err := machineSet(path, "nas.lan", []string{"platform=synology", "puid=1026", "media_dir=/volume1/media"}); err != nil {
		t.Fatal(err)
	}
	if err := machineSet(path, "192.168.1.20", []string{"power_on=press the button"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"arch=sparc"}, {"cores=four"}, {"color=red"}, {"novalue"}} {
		if err := machineSet(path, "nas.lan", bad); err == nil {
			t.Errorf("%v: no error", bad)
		}
	}
	if err := machineSet(path, "local", []string{"name=x"}); err == nil {
		t.Error("this machine has no entry")
	}
	got, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if m := got.Machines["NAS.lan"]; m.Name != "NAS" || m.Platform != "synology" || m.PUID != 1026 || m.MediaDir != "/volume1/media" {
		t.Errorf("NAS.lan = %+v (the existing key is kept, whatever case it was typed in)", m)
	}
	if got.Machines["192.168.1.20"].PowerOn != "press the button" {
		t.Errorf("machines = %+v", got.Machines)
	}
	// clearing every value removes the entry
	if err := machineSet(path, "192.168.1.20", []string{"power_on="}); err != nil {
		t.Fatal(err)
	}
	got, _ = config.Load(path)
	if _, ok := got.Machines["192.168.1.20"]; ok {
		t.Error("an empty entry should be removed")
	}
}
