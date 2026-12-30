package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeUSB lays out /sys/bus/usb/devices and /dev/serial/by-id the way the kernel and udev do.
func fakeUSB(t *testing.T, y *System) {
	t.Helper()
	d := t.TempDir()
	y.USBDir, y.SerialDir = filepath.Join(d, "devices"), filepath.Join(d, "by-id")
	put := func(name, val string) {
		p := filepath.Join(y.USBDir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(val+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dev := func(port, id, name, class string, ifaces ...string) {
		v, p, _ := strings.Cut(id, ":")
		put(port+"/idVendor", v)
		put(port+"/idProduct", p)
		put(port+"/product", name)
		put(port+"/bDeviceClass", class)
		for i, c := range ifaces {
			put(port+":1."+string(rune('0'+i))+"/bInterfaceClass", c)
		}
	}
	dev("usb1", "1d6b:0002", "root hub", "09", "09")
	dev("1-1", "05e3:0608", "Hub", "09", "09")
	dev("1-1.2", "10c4:ea60", "SkyConnect v1.0", "00", "ff")
	put("1-1.2/manufacturer", "Nabu Casa")
	put("1-1.2/serial", "0123")
	put("1-1.2:1.0/ttyUSB0/x", "")
	dev("1-1.3", "0658:0200", "", "02", "02", "0a")
	put("1-1.3:1.0/tty/ttyACM0/x", "")
	dev("1-2", "0781:5567", "Cruzer", "00", "08")
	dev("1-3", "046d:c31c", "Keyboard", "00", "03", "03")
	dev("1-4", "0bda:8152", "USB 10/100 LAN", "00", "ff")
	put("1-4:1.0/net/enx00/x", "")
	dev("1-5", "8087:0a2b", "Bluetooth", "e0", "e0")
	if err := os.MkdirAll(y.SerialDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for l, to := range map[string]string{"usb-Nabu_Casa_SkyConnect_v1.0_0123-if00-port0": "../../ttyUSB0", "usb-0658_0200-if00": "../../ttyACM0", "odd,name": "../../ttyUSB0"} {
		if err := os.Symlink(to, filepath.Join(y.SerialDir, l)); err != nil {
			t.Skip("no symlinks here:", err)
		}
	}
}

const skyPath = "/dev/serial/by-id/usb-Nabu_Casa_SkyConnect_v1.0_0123-if00-port0"

func TestListUSB(t *testing.T) {
	var y System
	fakeUSB(t, &y)
	got, err := y.ListUSB()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	want := `[{"id":"10c4:ea60","name":"Nabu Casa SkyConnect v1.0","serial":"0123","port":"1-1.2","path":"` + skyPath + `"},` +
		`{"id":"0658:0200","name":"USB device 0658:0200","port":"1-1.3","path":"/dev/serial/by-id/usb-0658_0200-if00"},` +
		`{"id":"8087:0a2b","name":"Bluetooth","port":"1-5"}]`
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
	y.USBDir = filepath.Join(t.TempDir(), "none")
	if got, err := y.ListUSB(); err != nil || got == nil || len(got) != 0 {
		t.Errorf("a machine without USB: %v %v", got, err)
	}
}

func TestLXCDevice(t *testing.T) {
	ctx := context.Background()
	f := &fakeSystem{pctConf: "arch: amd64\ndev0: /dev/dri/renderD128,gid=104\n", running: true}
	y := f.system(t)
	exec, plugged := y.Exec, true
	y.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "stat" {
			if !plugged {
				return []byte("No such file"), os.ErrNotExist
			}
			return []byte("character special file\n"), nil
		}
		return exec(ctx, name, args...)
	}
	req := LXCDeviceRequest{ID: 201, Path: skyPath}
	msg, err := y.LXCDevice(ctx, req)
	got := strings.Join(f.cmds, "\n")
	if err != nil || !strings.Contains(msg, "restarted") || !strings.Contains(got, "pct set 201 -dev1 "+skyPath+",mode=0660\n") || !strings.Contains(got, "pct reboot 201") {
		t.Fatalf("%q %v\n%s", msg, err, got)
	}
	f.pctConf += "dev1: " + skyPath + ",mode=0660\n"
	f.cmds, plugged = nil, false // there already: nothing changes, plugged in or not
	if msg, err := y.LXCDevice(ctx, req); err != nil || !strings.Contains(msg, "already") || len(f.cmds) != 1 {
		t.Errorf("%q %v %v", msg, err, f.cmds)
	}
	req.Remove = true
	if _, err := y.LXCDevice(ctx, req); err != nil || !strings.Contains(strings.Join(f.cmds, "\n"), "pct set 201 --delete dev1\n") {
		t.Errorf("%v %v", err, f.cmds)
	}
	f.pctConf, f.cmds = "arch: amd64\n", nil
	if _, err := y.LXCDevice(ctx, req); err != nil || len(f.cmds) != 1 {
		t.Errorf("gone already: %v %v", err, f.cmds)
	}
	req.Remove = false
	if _, err := y.LXCDevice(ctx, req); err == nil || !strings.Contains(err.Error(), "isn't there") || strings.Contains(strings.Join(f.cmds, " "), "pct set") {
		t.Errorf("a container given a missing device doesn't start: %v %v", err, f.cmds)
	}
	f.pctConf, f.cmds, plugged = "dev0: /dev/x\n", nil, true
	if _, err := y.LXCDevice(ctx, LXCDeviceRequest{ID: 201, Path: "/dev/dri/renderD128"}); err != nil || !strings.Contains(strings.Join(f.cmds, "\n"), "pct set 201 -dev1 /dev/dri/renderD128,gid=44,mode=0660\n") {
		t.Errorf("a render node belongs to the video group: %v %v", err, f.cmds)
	}
	for _, p := range []string{"", "/dev/dri/card0", "/dev/dri/renderD128/../../sda", "/dev/sda", "/dev/serial/by-id/../../sda", "/dev/serial/by-id/a,mode=0777", "/dev/serial/by-id/a b", skyPath + "\n"} {
		if _, err := y.LXCDevice(ctx, LXCDeviceRequest{ID: 201, Path: p}); err == nil {
			t.Errorf("%q: allowed", p)
		}
	}
	if _, err := y.LXCDevice(ctx, LXCDeviceRequest{ID: 1, Path: skyPath}); err == nil {
		t.Error("no container ID")
	}
}
