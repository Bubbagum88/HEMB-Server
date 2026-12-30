package proxmox

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

const skyPath = "/dev/serial/by-id/usb-Nabu_Casa_SkyConnect_v1.0_0123-if00-port0"

// usbPVE is a Proxmox with a Home Assistant OS VM (202 on pve2) and a container (201 on pve1), and the node's
// agent, which changes the container's settings in the same place.
type usbPVE struct {
	facts    map[string]json.RawMessage
	conf     map[string]map[string]string // guest settings by ID
	mappings map[string]string
	noRight  bool
	unplug   bool
	writes   []string
	cut      int // fail the nth write after doing it (n > 0) or before (n < 0)
}

func newUSBPVE(t *testing.T) *usbPVE {
	b, err := os.ReadFile("testdata/two-node.json")
	if err != nil {
		t.Fatal(err)
	}
	d := &usbPVE{conf: map[string]map[string]string{"201": {}, "202": {"usb0": "spice"}}, mappings: map[string]string{"mine": "node=pve1,id=1111:2222"}}
	if err := json.Unmarshal(b, &d.facts); err != nil {
		t.Fatal(err)
	}
	d.facts["/cluster/resources?type=vm"] = json.RawMessage(`[{"vmid":201,"name":"hemb-home","node":"pve1","type":"lxc","status":"running","tags":"hemb"},
		{"vmid":202,"name":"haos","node":"pve2","type":"qemu","status":"running","tags":"hemb"},
		{"vmid":300,"name":"theirs","node":"pve1","type":"qemu","status":"running"}]`)
	return d
}

func (d *usbPVE) write(what string) (before, after error) {
	d.writes = append(d.writes, what)
	switch d.cut {
	case -len(d.writes):
		return fmt.Errorf("power cut"), nil
	case len(d.writes):
		return nil, fmt.Errorf("power cut")
	}
	return nil, nil
}

func (d *usbPVE) start(t *testing.T) *Client {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.RequestURI(), "/api2/json")
		fail := func(code int, msg string) {
			w.WriteHeader(code)
			_, _ = fmt.Fprintf(w, `{"data":null,"message":%q}`, msg)
		}
		data := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"data": v}) }
		if strings.HasPrefix(p, "/cluster/mapping/usb") && d.noRight {
			fail(403, "Permission check failed (/mapping/usb, Mapping.Modify)")
			return
		}
		var after error
		if r.Method != http.MethodGet {
			_ = r.ParseForm()
			var before error
			if before, after = d.write(r.Method + " " + p + " " + r.PostForm.Encode()); before != nil {
				fail(500, before.Error())
				return
			}
		}
		id := strings.TrimPrefix(p, "/cluster/mapping/usb/")
		parts := strings.Split(p, "/")
		switch {
		case p == "/cluster/mapping/usb" && r.Method == http.MethodGet:
			out := []map[string]any{}
			for k, v := range d.mappings {
				out = append(out, map[string]any{"id": k, "map": []string{v}})
			}
			data(out)
			return
		case p == "/cluster/mapping/usb":
			d.mappings[r.PostForm.Get("id")] = r.PostForm.Get("map")
		case id != p && r.Method == http.MethodPut:
			d.mappings[id] = r.PostForm.Get("map")
		case id != p && r.Method == http.MethodDelete:
			delete(d.mappings, id)
		case strings.HasSuffix(p, "/config") && r.Method == http.MethodGet:
			data(d.conf[parts[4]])
			return
		case strings.HasSuffix(p, "/config"):
			for k := range r.PostForm {
				if k == "delete" {
					delete(d.conf[parts[4]], r.PostForm.Get(k))
				} else {
					d.conf[parts[4]][k] = r.PostForm.Get(k)
				}
			}
		default:
			if v, ok := d.facts[p]; ok {
				data(v)
			} else {
				fail(501, "no such path")
			}
			return
		}
		if after != nil {
			panic(http.ErrAbortHandler) // done, but the answer never arrives
		}
		data(nil)
	}))
	srv.Config.ErrorLog = nil
	t.Cleanup(srv.Close)
	fp, err := PeerFingerprint(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &Client{BaseURL: srv.URL, TokenID: testToken, Secret: testSecret, Fingerprint: fp}
}

type usbAgent struct {
	fakeNodeAgent
	d    *usbPVE
	gpus []agent.GPU
}

func (a *usbAgent) LXCDevice(_ context.Context, r agent.LXCDeviceRequest) (string, error) {
	if a.d.unplug {
		return "", fmt.Errorf("%s isn't plugged in on this node", r.Path)
	}
	before, after := a.d.write(fmt.Sprintf("agent %d %v", r.ID, r.Remove))
	if before != nil {
		return "", before
	}
	c := a.d.conf[fmt.Sprint(r.ID)]
	if r.Remove {
		delete(c, "dev0")
	} else {
		c["dev0"] = r.Path + ",mode=0660"
	}
	return "done", after
}

func (a *usbAgent) GPUs(context.Context) ([]agent.GPU, error) { return a.gpus, nil }

func usbSetup(t *testing.T, d *usbPVE, agents bool, sticks ...config.ProxmoxUSB) (Maker, config.Config, *catalog.Catalog) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default().WithPath(filepath.Join(t.TempDir(), "hemb.json"))
	cfg.Proxmox = &config.Proxmox{USB: sticks}
	cfg.Machines = map[string]config.Machine{"192.0.2.61": {ProxmoxGuest: "hemb-home"}}
	if agents {
		cfg.Machines["192.0.2.50"] = config.Machine{ProxmoxNode: "pve1", Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:00"}}
	}
	cfg.Components = []config.Instance{{ID: "home-assistant", Host: "192.0.2.61", Install: true}, {ID: "mealie", Host: "192.0.2.61", Install: true}}
	return Maker{Client: d.start(t), AgentFor: func(config.Config, string) (NodeAgent, error) { return &usbAgent{d: d}, nil }}, cfg, cat
}

var (
	skyVM  = config.ProxmoxUSB{Node: "pve2", Guest: "haos", ID: "10c4:ea60", Name: "SkyConnect", Path: skyPath}
	skyLXC = config.ProxmoxUSB{Node: "pve1", Guest: "hemb-home", ID: "10c4:ea60", Name: "SkyConnect", Path: skyPath}
)

func taken(u config.ProxmoxUSB) config.ProxmoxUSB { u.Remove = true; return u }

func TestUSBForVM(t *testing.T) {
	d := newUSBPVE(t)
	mk, cfg, cat := usbSetup(t, d, false, skyVM)
	var asks []string
	mk.NeedsYou = func(g, m string) { asks = append(asks, g+": "+m) }
	ctx := context.Background()
	for i := range 2 { // the second time changes nothing
		if m, err := mk.USB(ctx, &cfg, cat); err != nil || len(m) != 0 || len(d.writes) != 2 || len(asks) != 1 {
			t.Fatalf("run %d: %v %v\n%v\n%v", i, m, err, d.writes, asks)
		}
	}
	if d.mappings["hemb-10c4-ea60"] != "node=pve2,id=10c4:ea60" || d.conf["202"]["usb1"] != "mapping=hemb-10c4-ea60" || d.conf["202"]["usb0"] != "spice" {
		t.Errorf("%v %v", d.mappings, d.conf)
	}
	d.mappings["hemb-10c4-ea60"] = "node=pve1,id=10c4:ea60" // points at the wrong node
	if _, err := mk.USB(ctx, &cfg, cat); err != nil || d.mappings["hemb-10c4-ea60"] != "node=pve2,id=10c4:ea60" {
		t.Errorf("%v %v", d.mappings, err)
	}
	cfg.Proxmox.USB = []config.ProxmoxUSB{taken(skyVM)}
	if m, err := mk.USB(ctx, &cfg, cat); err != nil || len(m) != 0 || len(cfg.Proxmox.USB) != 0 {
		t.Errorf("%v %v %v", m, err, cfg.Proxmox.USB)
	}
	if len(d.mappings) != 1 || d.mappings["mine"] == "" || len(d.conf["202"]) != 1 {
		t.Errorf("only HEMB's own goes: %v %v", d.mappings, d.conf)
	}
}

func TestUSBForVMByHand(t *testing.T) {
	d := newUSBPVE(t)
	d.noRight = true
	mk, cfg, cat := usbSetup(t, d, false, skyVM)
	m, err := mk.USB(context.Background(), &cfg, cat)
	if err != nil || len(m) != 1 || !strings.Contains(m[0], "Shell of pve2: qm set 202 -usb1 host=10c4:ea60") || len(d.writes) != 0 {
		t.Fatalf("%v %v %v", m, err, d.writes)
	}
	d.conf["202"]["usb1"] = "host=10c4:ea60" // they ran it
	if m, err := mk.USB(context.Background(), &cfg, cat); err != nil || len(m) != 0 || len(d.writes) != 0 {
		t.Errorf("%v %v %v", m, err, d.writes)
	}
}

func TestUSBForContainer(t *testing.T) {
	ctx := context.Background()
	d := newUSBPVE(t)
	mk, cfg, cat := usbSetup(t, d, false, skyLXC)
	m, err := mk.USB(ctx, &cfg, cat) // no agent on the node
	if err != nil || len(m) != 1 || !strings.Contains(m[0], "Shell of pve1: pct set 201 -dev0 "+skyPath+",mode=0660 && pct reboot 201") || cfg.Components[0].Vars["usb_stick"] != "" {
		t.Fatalf("%v %v %v", m, err, cfg.Components[0].Vars)
	}
	mk, cfg, cat = usbSetup(t, d, true, skyLXC)
	d.unplug = true
	if m, err := mk.USB(ctx, &cfg, cat); err != nil || len(m) != 1 || !strings.Contains(m[0], "isn't plugged in") || cfg.Components[0].Vars["usb_stick"] != "" {
		t.Errorf("a missing stick must not reach the app: %v %v", m, err)
	}
	d.unplug = false
	for range 2 {
		if m, err := mk.USB(ctx, &cfg, cat); err != nil || len(m) != 0 || len(d.writes) != 1 {
			t.Fatalf("%v %v %v", m, err, d.writes)
		}
	}
	if v := cfg.Components[0].Vars; v["usb_stick"] != "yes" || v["usb_path"] != skyPath || cfg.Components[1].Vars != nil {
		t.Errorf("%+v", cfg.Components)
	}
	second := skyLXC
	second.ID, second.Name, second.Path = "0658:0200", "Z-Stick", "/dev/serial/by-id/usb-0658_0200-if00"
	cfg.Proxmox.USB = []config.ProxmoxUSB{skyLXC, second}
	if m, err := mk.USB(ctx, &cfg, cat); err != nil || len(m) != 1 || !strings.Contains(m[0], "takes one stick, and it has SkyConnect") || len(d.writes) != 1 {
		t.Errorf("%v %v", m, err)
	}
	cfg.Proxmox.USB = []config.ProxmoxUSB{taken(skyLXC)}
	if m, err := mk.USB(ctx, &cfg, cat); err != nil || len(m) != 0 || cfg.Components[0].Vars["usb_stick"] != "" || len(d.conf["201"]) != 0 || len(cfg.Proxmox.USB) != 0 {
		t.Errorf("%v %v %+v", m, err, cfg.Components[0])
	}
}

func TestUSBLeavesAlone(t *testing.T) {
	d := newUSBPVE(t)
	theirs, later, away := skyLXC, skyLXC, skyLXC
	theirs.Guest, later.Guest, away.Node = "theirs", "hemb-new", "pve2"
	mk, cfg, cat := usbSetup(t, d, true, theirs, later, away)
	m, err := mk.USB(context.Background(), &cfg, cat)
	if err != nil || len(m) != 1 || !strings.Contains(m[0], "it is on pve1 and the stick SkyConnect is plugged into pve2") || len(d.writes) != 0 || len(cfg.Proxmox.USB) != 3 {
		t.Errorf("%v %v %v", m, err, d.writes)
	}
}

// A cut at any write while a stick moves from the VM to the container and another goes into the VM: running it
// again ends where an uninterrupted run does.
func TestPowerCutWhileHandingOutUSB(t *testing.T) {
	bt := config.ProxmoxUSB{Node: "pve2", Guest: "haos", ID: "8087:0a2b", Name: "Bluetooth"}
	run := func(cut int) (string, int) {
		d := newUSBPVE(t)
		d.mappings["hemb-10c4-ea60"], d.conf["202"]["usb1"] = "node=pve2,id=10c4:ea60", "mapping=hemb-10c4-ea60"
		d.cut = cut
		mk, cfg, cat := usbSetup(t, d, true, skyLXC, bt, taken(skyVM))
		m, err := mk.USB(context.Background(), &cfg, cat)
		if cut == 0 && (err != nil || len(m) != 0) || cut != 0 && err == nil && len(m) == 0 {
			t.Fatalf("cut %d: %v %v", cut, m, err)
		}
		n := len(d.writes)
		if cut != 0 {
			d.cut = 0
			if m, err := mk.USB(context.Background(), &cfg, cat); err != nil || len(m) != 0 {
				t.Errorf("cut %d, again: %v %v", cut, m, err)
			}
		}
		b, _ := json.Marshal([]any{d.mappings, d.conf, cfg.Proxmox.USB, cfg.Components})
		return string(b), n
	}
	want, writes := run(0)
	if writes != 5 {
		t.Fatalf("%d writes", writes)
	}
	for n := 1; n <= writes; n++ {
		for _, cut := range []int{n, -n} {
			if got, _ := run(cut); got != want {
				t.Errorf("cut %d:\n%s\nwant\n%s", cut, got, want)
			}
		}
	}
}

func TestStickFor(t *testing.T) {
	a := agent.USBDevice{ID: "10c4:ea60", Name: "A", Port: "1-1", Path: skyPath}
	b := agent.USBDevice{ID: "10c4:ea60", Name: "B", Port: "1-2"}
	if u := StickFor("pve1", "haos", a, []agent.USBDevice{a}); u.Port != "" || u.Path != skyPath || u.Guest != "haos" {
		t.Errorf("the only one may move to another port: %+v", u)
	}
	if u := StickFor("pve1", "haos", a, []agent.USBDevice{a, b}); u.Port != "1-1" {
		t.Errorf("two alike are told apart by port: %+v", u)
	}
}
