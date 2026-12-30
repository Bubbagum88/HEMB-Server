package proxmox

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/faulttest"
)

const testMAC = "BC:24:11:0A:0B:0C"

var testDisk = bytes.Repeat([]byte("home assistant os disk "), 4000)

// testOVA is an .ova like the real one: a description, the disk, a manifest.
func testOVA() []byte {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, f := range []struct {
		name string
		data []byte
	}{{"home-assistant.ovf", []byte("<Envelope/>")}, {"home-assistant.vmdk", testDisk}, {"home-assistant.mf", []byte("SHA256(...)")}} {
		_ = tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.data)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(f.data)
	}
	_ = tw.Close()
	return b.Bytes()
}

// fakeGitHub publishes the .ova; sum is the checksum it claims ("" for the right one).
func fakeGitHub(t *testing.T, sum string) string {
	t.Helper()
	ova := testOVA()
	if sum == "" {
		s := sha256.Sum256(ova)
		sum = "sha256:" + hex.EncodeToString(s[:])
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest" {
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "18.4", "assets": []map[string]any{
				{"name": "haos_ova-18.4.qcow2.xz", "size": 1, "digest": "sha256:00", "browser_download_url": srv.URL + "/no"},
				{"name": "haos_ova-18.4.ova", "size": len(ova), "digest": sum, "browser_download_url": srv.URL + "/ova"}}})
			return
		}
		if r.URL.Path == "/ova" {
			_, _ = w.Write(ova)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/latest"
}

// testImage is Home Assistant OS as the catalog describes it, published at releases.
func testImage(t *testing.T, releases string) *catalog.VMImage {
	t.Helper()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	ha, _ := cat.Get("home-assistant")
	img := *ha.Guest.VMImage
	if releases != "" {
		img.Releases = releases
	}
	return &img
}

type vmState struct {
	Content string           `json:"content"` // of storage local
	Files   map[string]bool  `json:"files"`   // import files: is the content right
	VMs     map[int]*pveVM   `json:"vms"`
	Log     []string         `json:"log"`
	Forms   []map[string]any `json:"forms"`
}

type pveVM struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	SizeGB int    `json:"size_gb"`
}

// vmPVE is a Proxmox node that takes uploads and makes VMs; its state is on the disk, like diskPVE's.
type vmPVE struct {
	mu   sync.Mutex
	path string
}

func (d *vmPVE) load() vmState {
	st := vmState{Content: "backup,iso,vztmpl", Files: map[string]bool{}, VMs: map[int]*pveVM{}}
	if b, err := os.ReadFile(d.path); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

func (d *vmPVE) save(st vmState) {
	b, _ := json.Marshal(st)
	h := atomicfile.Hook
	atomicfile.Hook = nil
	defer func() { atomicfile.Hook = h }()
	if err := atomicfile.Write(d.path, b, 0o644); err != nil {
		panic(err)
	}
}

func (d *vmPVE) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/api2/json")
	data := func(v any) { b, _ := json.Marshal(map[string]any{"data": v}); _, _ = rw.Write(b) }
	fail := func(msg string) {
		rw.WriteHeader(500)
		_, _ = rw.Write([]byte(`{"data":null,"message":"` + msg + `"}`))
	}
	if r.Header.Get("Authorization") != "PVEAPIToken="+testToken+"="+testSecret {
		rw.WriteHeader(401)
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.load()
	parts := strings.Split(p, "/")
	var id int
	if len(parts) > 4 && parts[3] == "qemu" {
		id, _ = strconv.Atoi(parts[4])
	}
	vm := st.VMs[id]
	if r.Method != http.MethodGet {
		if faulttest.Point("before " + r.Method + " " + p) {
			_, _ = io.Copy(io.Discard, r.Body)
			rw.WriteHeader(596)
			return
		}
		st.Log = append(st.Log, r.Method+" "+p)
		switch {
		case p == "/storage/local" && r.Method == http.MethodPut:
			_ = r.ParseForm()
			st.Content = r.PostForm.Get("content")
		case p == "/nodes/pve2/storage/local/upload":
			if !strings.Contains(st.Content, "import") {
				fail("storage 'local' is not configured for content-type 'import'")
				return
			}
			if r.ContentLength <= 0 {
				rw.WriteHeader(501) // pveproxy refuses chunked bodies
				return
			}
			if err := r.ParseMultipartForm(1 << 20); err != nil || r.FormValue("content") != "import" {
				fail("bad upload")
				return
			}
			f, fh, err := r.FormFile("filename")
			if err != nil {
				fail("no file")
				return
			}
			b, _ := io.ReadAll(f)
			st.Files["local:import/"+fh.Filename] = bytes.Equal(b, testDisk)
		case strings.HasPrefix(p, "/nodes/pve2/storage/local/content/") && r.Method == http.MethodDelete:
			vol := strings.TrimPrefix(p, "/nodes/pve2/storage/local/content/")
			if _, ok := st.Files[vol]; !ok {
				fail("no such volume " + vol)
				return
			}
			delete(st.Files, vol)
		case p == "/nodes/pve2/qemu":
			_ = r.ParseForm()
			form := map[string]any{}
			for k := range r.PostForm {
				form[k] = r.PostForm.Get(k)
			}
			_, vol, _ := strings.Cut(r.PostForm.Get("scsi0"), "import-from=")
			vol, _, _ = strings.Cut(vol, ",")
			if !st.Files[vol] {
				fail("import source " + vol + " is missing or damaged")
				return
			}
			n, _ := strconv.Atoi(r.PostForm.Get("vmid"))
			st.VMs[n] = &pveVM{Name: r.PostForm.Get("name"), Status: "stopped", SizeGB: 32}
			st.Forms = append(st.Forms, form)
		case vm == nil:
			fail("VM does not exist")
			return
		case strings.HasSuffix(p, "/resize"):
			_ = r.ParseForm()
			vm.SizeGB, _ = strconv.Atoi(strings.TrimSuffix(r.PostForm.Get("size"), "G"))
		case strings.HasSuffix(p, "/status/start"):
			vm.Status = "running"
		case strings.HasSuffix(p, "/status/stop"):
			vm.Status = "stopped"
		case r.Method == http.MethodDelete:
			delete(st.VMs, id)
		default:
			fail("no such call " + p)
			return
		}
		d.save(st)
		faulttest.Point("after " + r.Method + " " + p)
		data("")
		return
	}
	switch {
	case p == "/storage/local":
		data(map[string]string{"content": st.Content})
	case p == "/nodes/pve2/storage/local/content":
		vols := []map[string]string{}
		for v := range st.Files {
			vols = append(vols, map[string]string{"volid": v})
		}
		data(vols)
	case p == "/cluster/nextid":
		n := 100
		for st.VMs[n] != nil {
			n++
		}
		data(n)
	case vm == nil:
		fail("VM does not exist")
	case strings.HasSuffix(p, "/config"):
		data(map[string]any{"scsi0": fmt.Sprintf("local-lvm:vm-%d-disk-1,discard=on,size=%dG", id, vm.SizeGB), "net0": "virtio=" + testMAC + ",bridge=vmbr0"})
	case strings.HasSuffix(p, "/status/current"):
		data(map[string]string{"status": vm.Status})
	case strings.HasSuffix(p, "/agent/network-get-interfaces"):
		if vm.Status != "running" {
			fail("QEMU guest agent is not running")
			return
		}
		ip := func(a, typ string) map[string]string {
			return map[string]string{"ip-address": a, "ip-address-type": typ}
		}
		data(map[string]any{"result": []map[string]any{
			{"name": "lo", "hardware-address": "00:00:00:00:00:00", "ip-addresses": []any{ip("127.0.0.1", "ipv4")}},
			{"name": "hassio", "hardware-address": "02:42:00:00:00:01", "ip-addresses": []any{ip("172.30.32.1", "ipv4")}},
			{"name": "enp6s18", "hardware-address": strings.ToLower(testMAC), "ip-addresses": []any{ip("fe80::1", "ipv6"), ip("127.0.0.1", "ipv4")}}}})
	default:
		fail("no such path " + p)
	}
}

// vmRig is a node, the makers' site and a web page standing in for the VM's, with a plan for the VM.
func vmRig(t *testing.T, d *vmPVE, sum string) (*Client, GuestPlan) {
	t.Helper()
	srv := httptest.NewUnstartedServer(d)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	PollEvery, RetryWait, WebWait = time.Millisecond, time.Millisecond, 200*time.Millisecond
	web := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(web.Close)
	img := testImage(t, fakeGitHub(t, sum))
	img.Port = web.Listener.Addr().(*net.TCPAddr).Port
	g := GuestPlan{Name: "haos", Kind: "vm", Node: "pve2", Apps: []string{"home-assistant"}, Cores: 2, RAMMB: 2048, DiskGB: 40,
		Storage: "local-lvm", Templates: "local", Bridge: "vmbr0", Address: "dhcp", CPUType: "x86-64-v2", Image: img}
	for id, vm := range d.load().VMs {
		if vm.Name == g.Name {
			g.Exists = &Guest{ID: id, Name: vm.Name, Node: "pve2", Kind: "qemu", Status: vm.Status, Tags: []string{"hemb"}}
		}
	}
	return &Client{BaseURL: srv.URL, TokenID: testToken, Secret: testSecret, Fingerprint: Fingerprint(srv.Certificate().Raw)}, g
}

func vmConfig(t *testing.T, dir string) config.Config {
	t.Helper()
	cfg := config.Default().WithPath(filepath.Join(dir, "etc", "hemb.json"))
	cfg.Components = []config.Instance{{ID: "home-assistant", Install: true}, {ID: "jellyfin", Install: true}}
	cfg.HA.Later = true
	if err := cfg.Save(cfg.Path()); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestMakeVM(t *testing.T) {
	dir := t.TempDir()
	d := &vmPVE{path: filepath.Join(dir, "pve.json")}
	c, g := vmRig(t, d, "")
	cfg := vmConfig(t, dir)
	var you []string
	mk := Maker{Client: c, Log: func(_, m string) { t.Log(m) }, NeedsYou: func(_, m string) { you = append(you, m) }}
	state := filepath.Join(dir, "state")
	if err := mk.Make(context.Background(), &cfg, g, state); err != nil {
		t.Fatal(err)
	}
	st := d.load()
	if len(st.VMs) != 1 || st.VMs[100] == nil || st.VMs[100].Status != "running" || st.VMs[100].SizeGB != 40 || len(st.Files) != 0 {
		t.Errorf("node: %+v %+v", st.VMs[100], st.Files)
	}
	if st.Content != "backup,iso,vztmpl,import" {
		t.Errorf("storage content: %s", st.Content)
	}
	for k, want := range map[string]string{"bios": "ovmf", "machine": "q35", "cpu": "x86-64-v2", "agent": "1", "onboot": "1", "tags": "hemb", "memory": "2048",
		"efidisk0": "local-lvm:1,efitype=4m,pre-enrolled-keys=0", "scsi0": "local-lvm:0,import-from=local:import/hemb-haos-18.4.vmdk,discard=on"} {
		if st.Forms[0][k] != want {
			t.Errorf("%s = %v, want %s", k, st.Forms[0][k], want)
		}
	}
	saved, err := config.Load(cfg.Path())
	if err != nil {
		t.Fatal(err)
	}
	ha := saved.Components[0]
	if ha.Install || ha.Host != "127.0.0.1" || saved.HA.Later || !strings.HasPrefix(saved.HA.URL, "http://127.0.0.1:") || PairedGuest(saved, "haos") != "127.0.0.1" {
		t.Errorf("config: %+v %+v %+v", ha, saved.HA, saved.Machines)
	}
	if !saved.Components[1].Install || saved.Components[1].Host != "" {
		t.Errorf("another app moved: %+v", saved.Components[1])
	}
	if len(you) != 2 || !strings.Contains(you[0], testMAC) || !strings.Contains(you[1], saved.HA.URL) {
		t.Errorf("what's left for the person: %q", you)
	}
	if Unfinished(state, "haos") {
		t.Error("the record is still there")
	}
	// again: nothing is made or changed
	n := len(st.Log)
	g.Exists = &Guest{ID: 100, Name: "haos", Node: "pve2", Kind: "qemu", Tags: []string{"hemb"}}
	if err := mk.Make(context.Background(), &cfg, g, state); err != nil || len(d.load().Log) != n {
		t.Errorf("second run: %v %v", err, d.load().Log[n:])
	}
	// it still counts in the plan, though HEMB only connects to it now
	cat, _ := catalog.Load()
	apps, err := ConfigApps(saved, cat)
	if err != nil || len(apps) != 2 {
		t.Errorf("planned apps: %v %v", apps, err)
	}
	// a VM with the app's data is never undone
	f := Facts{Guests: []Guest{*g.Exists}}
	if err := mk.Undo(context.Background(), cfg, f, "haos", state, true); err == nil || len(d.load().VMs) != 1 {
		t.Errorf("undo of a finished VM: %v", err)
	}
}

func TestDamagedDownloadIsNotUsed(t *testing.T) {
	dir := t.TempDir()
	d := &vmPVE{path: filepath.Join(dir, "pve.json")}
	c, g := vmRig(t, d, "sha256:"+strings.Repeat("ab", 32))
	cfg := vmConfig(t, dir)
	err := Maker{Client: c}.Make(context.Background(), &cfg, g, filepath.Join(dir, "state"))
	if st := d.load(); err == nil || !strings.Contains(err.Error(), "SHA-256") || len(st.VMs) != 0 || len(st.Files) != 0 {
		t.Errorf("%v %+v", err, st)
	}
	g.Image.Releases = fakeGitHub(t, "md5:1")
	if err := (Maker{Client: c}).Make(context.Background(), &cfg, g, filepath.Join(dir, "state")); err == nil || !strings.Contains(err.Error(), "no SHA-256") {
		t.Errorf("no checksum: %v", err)
	}
}

func TestVMNotMadeByHEMBIsLeftAlone(t *testing.T) {
	dir := t.TempDir()
	d := &vmPVE{path: filepath.Join(dir, "pve.json")}
	d.save(vmState{Content: "import", Files: map[string]bool{}, VMs: map[int]*pveVM{100: {Name: "haos", Status: "running", SizeGB: 32}}})
	c, g := vmRig(t, d, "")
	cfg := vmConfig(t, dir)
	mk := Maker{Client: c}
	if err := mk.Make(context.Background(), &cfg, g, filepath.Join(dir, "state")); err == nil || !strings.Contains(err.Error(), "no record") || len(d.load().Log) != 0 {
		t.Errorf("%v %v", err, d.load().Log)
	}
	f := Facts{Guests: []Guest{*g.Exists}}
	if err := mk.Undo(context.Background(), cfg, f, "haos", filepath.Join(dir, "state"), false); err == nil {
		t.Error("undone without a record")
	}
	if err := mk.Undo(context.Background(), cfg, f, "haos", filepath.Join(dir, "state"), true); err != nil || len(d.load().VMs) != 0 {
		t.Errorf("undo --force: %v", err)
	}
}

func faultVMSetup(t *testing.T, dir string) { vmConfig(t, dir) }

func faultMakeVM(t *testing.T, dir string) {
	d := &vmPVE{path: filepath.Join(dir, "pve.json")}
	c, g := vmRig(t, d, "")
	cfg, err := config.Load(filepath.Join(dir, "etc", "hemb.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := (Maker{Client: c}).Make(context.Background(), &cfg, g, filepath.Join(dir, "state")); err != nil {
		t.Logf("make: %v", err)
	}
}

func TestPowerCutWhileMakingAVM(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process per crash point")
	}
	same := func(t *testing.T, point, _, got, _ string) {
		t.Helper()
		st := (&vmPVE{path: filepath.Join(got, "pve.json")}).load()
		if len(st.VMs) != 1 {
			t.Fatalf("cut at %q: %d VMs, want exactly 1", point, len(st.VMs))
		}
		for id, vm := range st.VMs {
			if vm.Status != "running" || vm.SizeGB != 40 {
				t.Errorf("cut at %q: VM %d %+v", point, id, vm)
			}
		}
		if len(st.Files) != 0 {
			t.Errorf("cut at %q: uploaded disk left on the node: %v", point, st.Files)
		}
		cfg, err := config.Load(filepath.Join(got, "etc", "hemb.json"))
		if err != nil {
			t.Fatal(err)
		}
		if host := PairedGuest(cfg, "haos"); host == "" || cfg.Components[0].Host != host || cfg.Components[0].Install {
			t.Errorf("cut at %q: linked %q, %+v", point, host, cfg.Components[0])
		}
		if Unfinished(filepath.Join(got, "state"), "haos") {
			t.Errorf("cut at %q: the record is left", point)
		}
	}
	n := faulttest.Walk(t, "make-vm", faultVMSetup, same)
	t.Logf("make a VM: %d crash points", n)
	f := faulttest.WalkFailures(t, "make-vm", faultVMSetup, same)
	t.Logf("make a VM: %d calls failed once", f)
}

func haosPlan(t *testing.T, f Facts, over config.ProxmoxGuest) GuestPlan {
	t.Helper()
	over.Kind, over.Apps = "vm", append([]string{"home-assistant"}, over.Apps...)
	apps := append([]App{{ID: "home-assistant", Category: "hub", Req: catalog.Requires{RAMMB: 450, RAMPeakMB: 800}, Guest: &catalog.Guest{Kind: "either", Important: true, VMImage: testImage(t, "")}}}, testApps...)
	p := MakePlan(Input{Facts: f, Answers: twoNodeAnswers, Apps: apps, Overrides: map[string]config.ProxmoxGuest{"haos": over}})
	g, ok := p.Guest("haos")
	if !ok {
		t.Fatal(dump(p))
	}
	return g
}

func TestPlanHomeAssistantOS(t *testing.T) {
	f := twoNode(t)
	for i := range f.Nodes { // room on both, so only the processor decides
		f.Nodes[i].UsedMB = 0
		f.Nodes[i].MemMB = 8192
		f.Nodes[i].CPU.HVM = true
	}
	g := haosPlan(t, f, config.ProxmoxGuest{})
	if g.Blocked() || g.Node != "pve2" || g.Image == nil || g.RAMMB != 2048 || g.DiskGB != 32 || g.Address != "dhcp" || g.Templates == "" {
		t.Fatalf("%+v", g)
	}
	// pve1 has an old processor: it can't run it, and doesn't hold the CPU type back either
	if g.CPUType == "kvm64" || !hasText(g.Why, "not pve1: its processor is older") {
		t.Errorf("cpu %s\n%s", g.CPUType, strings.Join(g.Why, "\n"))
	}
	for name, c := range map[string]struct {
		over config.ProxmoxGuest
		want string
	}{
		"address":    {config.ProxmoxGuest{Address: "192.0.2.60/24"}, "takes its address from your router"},
		"small disk": {config.ProxmoxGuest{DiskGB: 16}, "bigger but not smaller"},
		"company":    {config.ProxmoxGuest{Apps: []string{"mosquitto"}}, "takes a whole VM"},
		"old node":   {config.ProxmoxGuest{Node: "pve1"}, "older than x86-64-v2"},
	} {
		if g := haosPlan(t, f, c.over); !g.Blocked() || !hasProblem(g, Block, c.want) {
			t.Errorf("%s: %+v", name, g.Problems)
		}
	}
	f.Version = "8.2.4"
	if g := haosPlan(t, f, config.ProxmoxGuest{}); !hasProblem(g, Block, "8.4 or later") {
		t.Errorf("old Proxmox: %+v", g.Problems)
	}
	f.Version = "9.3.1"
	f.Guests = append(f.Guests, Guest{ID: 210, Name: "haos", Node: "pve2", Kind: "lxc", Tags: []string{"hemb"}})
	if g := haosPlan(t, f, config.ProxmoxGuest{}); !hasProblem(g, Block, "already made as a CT") {
		t.Errorf("a container of that name: %+v", g.Problems)
	}
}

func TestConflicts(t *testing.T) {
	p := Plan{Guests: []GuestPlan{{Name: "haos", Kind: "vm", Node: "pve2", Apps: []string{"home-assistant"}, Image: &catalog.VMImage{}}}}
	cfg := config.Config{Components: []config.Instance{{ID: "home-assistant", Install: true, Host: "192.0.2.57"}}}
	Conflicts(cfg, &p)
	if !hasProblem(p.Guests[0], Block, "already runs at 192.0.2.57") {
		t.Errorf("%+v", p.Guests[0].Problems)
	}
}

func TestImportStorage(t *testing.T) {
	dir := Storage{ID: "local", Type: "dir", Active: true, FreeGB: 50, Content: map[string]bool{"iso": true}}
	share := Storage{ID: "hemb-media", Type: "cifs", Active: true, FreeGB: 900, Content: map[string]bool{"backup": true}}
	nas := Storage{ID: "nas", Type: "nfs", Active: true, FreeGB: 900, Content: map[string]bool{"import": true}}
	for _, c := range []struct {
		have []Storage
		id   string
		on   bool
	}{{[]Storage{share, dir}, "local", true}, {[]Storage{dir, nas}, "nas", false}, {[]Storage{share}, "", false}} {
		if id, on := importStorage(Node{Storage: c.have}); id != c.id || on != c.on {
			t.Errorf("%v: %s %v", c.have, id, on)
		}
	}
}
