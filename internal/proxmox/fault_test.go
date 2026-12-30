package proxmox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/faulttest"
)

// Power cuts while HEMB makes a guest: the Proxmox cluster and the guest are fakes whose state is on the disk (the
// cluster doesn't lose its containers when HEMB's machine loses power). After a cut at any write, API call or SSH
// command, the next run must end with exactly one container, paired, its apps moved, and no setup key left.

type pveState struct {
	CTs map[int]*pveCT `json:"cts"`
}

type pveCT struct {
	Name    string `json:"name"`
	Node    string `json:"node"`
	Status  string `json:"status"`
	Tags    string `json:"tags"`
	SSHKey  string `json:"ssh_key"`
	KeyGone bool   `json:"key_gone"` // the one-time key was taken out of authorized_keys
	Agent   bool   `json:"agent"`    // HEMB's agent is set up in it
	Paired  int    `json:"paired"`   // how many times a controller paired
}

type diskPVE struct {
	mu   sync.Mutex
	path string
}

func (d *diskPVE) load() pveState {
	st := pveState{CTs: map[int]*pveCT{}}
	if b, err := os.ReadFile(d.path); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

func (d *diskPVE) save(st pveState) {
	b, _ := json.MarshalIndent(st, "", "  ")
	h := atomicfile.Hook // the cluster's own disk: no crash points inside
	atomicfile.Hook = nil
	defer func() { atomicfile.Hook = h }()
	if err := atomicfile.Write(d.path, b, 0o644); err != nil {
		panic(err)
	}
}

func (d *diskPVE) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := strings.TrimPrefix(r.URL.RequestURI(), "/api2/json")
	data := func(v any) { b, _ := json.Marshal(map[string]any{"data": v}); _, _ = rw.Write(b) }
	st := d.load()
	if r.Method == http.MethodPost {
		if faulttest.Point("before POST " + p) {
			rw.WriteHeader(596)
			return
		}
		_ = r.ParseForm()
		switch {
		case p == "/nodes/pve2/lxc":
			id, _ := strconv.Atoi(r.PostForm.Get("vmid"))
			if _, taken := st.CTs[id]; taken {
				rw.WriteHeader(500)
				_, _ = rw.Write([]byte(`{"data":null,"message":"CT ` + strconv.Itoa(id) + ` already exists"}`))
				return
			}
			st.CTs[id] = &pveCT{Name: r.PostForm.Get("hostname"), Node: "pve2", Status: "running", Tags: r.PostForm.Get("tags"), SSHKey: r.PostForm.Get("ssh-public-keys")}
		case strings.HasSuffix(p, "/status/start"):
			id, _ := strconv.Atoi(strings.Split(p, "/")[4])
			st.CTs[id].Status = "running"
		}
		d.save(st)
		faulttest.Point("after POST " + p)
		data("")
		return
	}
	var id int
	if parts := strings.Split(p, "/"); len(parts) > 4 && parts[3] == "lxc" {
		id, _ = strconv.Atoi(parts[4])
	}
	ct := st.CTs[id]
	switch {
	case strings.HasPrefix(p, "/nodes/pve2/storage/local/content"):
		data([]map[string]string{{"volid": "local:vztmpl/debian-13-standard_13.1-2_amd64.tar.zst"}})
	case p == "/nodes/pve2/aplinfo":
		data([]map[string]string{{"template": "debian-13-standard_13.1-2_amd64.tar.zst", "section": "system"}})
	case p == "/cluster/nextid":
		n := 100
		for st.CTs[n] != nil {
			n++
		}
		data(n)
	case ct == nil:
		rw.WriteHeader(500)
		_, _ = rw.Write([]byte(`{"data":null,"message":"CT does not exist"}`))
	case strings.HasSuffix(p, "/interfaces"):
		data([]map[string]string{{"name": "eth0", "inet": "127.0.0.1/8"}})
	case strings.HasSuffix(p, "/config"):
		data(map[string]any{"cores": 2, "memory": 1024, "onboot": 1, "tags": ct.Tags})
	case strings.HasSuffix(p, "/status/current"):
		data(map[string]string{"status": ct.Status})
	default:
		http.Error(rw, "no such path "+p, http.StatusNotImplemented)
	}
}

// ssh is the guest's SSH server and shell: it answers only to the key the container was made with.
func (d *diskPVE) ssh(_ context.Context, stdin io.Reader, pub string, args ...string) (string, error) {
	cmd := args[len(args)-1]
	if faulttest.Point("before ssh " + strings.Fields(cmd)[0]) {
		return "", errors.New("ssh: connect to host: Connection timed out")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.load()
	var ct *pveCT
	for _, c := range st.CTs {
		ct = c
	}
	key := ""
	for i, a := range args {
		if a == "-i" {
			key = args[i+1]
		}
	}
	_, err := os.Stat(key)
	if ct == nil || err != nil || ct.KeyGone || pub != ct.SSHKey {
		return "", errors.New("ssh: exit status 255: root@127.0.0.1: Permission denied (publickey).")
	}
	out := ""
	switch {
	case cmd == "sh -s":
		ct.Agent = true
		out = "Pairing code: K7QM-2XRA-PDNE\n"
	case strings.Contains(cmd, "authorized_keys"):
		ct.KeyGone = true
	}
	if stdin != nil {
		_, _ = io.Copy(io.Discard, stdin)
	}
	d.save(st)
	faulttest.Point("after ssh " + strings.Fields(cmd)[0])
	return out, nil
}

func (d *diskPVE) pair(context.Context, string, string, string) (string, string, agent.Facts, error) {
	if faulttest.Point("before pairing") {
		return "", "", agent.Facts{}, errors.New("dial tcp 127.0.0.1:8781: connect: connection refused")
	}
	d.mu.Lock()
	st := d.load()
	for _, c := range st.CTs {
		if !c.Agent {
			d.mu.Unlock()
			return "", "", agent.Facts{}, errors.New("no agent answers")
		}
		c.Paired++
	}
	d.save(st)
	d.mu.Unlock()
	faulttest.Point("after pairing")
	return "sha256:" + strings.Repeat("ab", 32), "token-placeholder", agent.Facts{Version: "dev"}, nil
}

var faultScenarios = map[string]faulttest.Scenario{"make": faultMake, "make-vm": faultMakeVM}

func TestFaultChild(t *testing.T) { faulttest.Child(t, faultScenarios) }

func faultSetup(t *testing.T, dir string) {
	cfg := config.Default().WithPath(filepath.Join(dir, "etc", "hemb.json"))
	cfg.Components = []config.Instance{{ID: "jellyfin", Install: true}}
	if err := cfg.Save(cfg.Path()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
}

// faultMake is what the web page's cluster install and hemb proxmox apply do for one guest: plan it (finding
// one that exists by name), make it, save the config.
func faultMake(t *testing.T, dir string) {
	d := &diskPVE{path: filepath.Join(dir, "pve.json")}
	srv := httptest.NewUnstartedServer(d)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	PollEvery, RetryWait = time.Millisecond, time.Millisecond
	c := &Client{BaseURL: srv.URL, TokenID: testToken, Secret: testSecret, Fingerprint: Fingerprint(srv.Certificate().Raw)}
	cfg, err := config.Load(filepath.Join(dir, "etc", "hemb.json"))
	if err != nil {
		t.Fatal(err)
	}
	g := GuestPlan{Name: "hemb-media", Kind: "lxc", Node: "pve2", Apps: []string{"jellyfin"}, Cores: 2, RAMMB: 1024,
		DiskGB: 8, Storage: "local-lvm", Templates: "local", Bridge: "vmbr0", Address: "dhcp"}
	for id, ct := range d.load().CTs {
		if ct.Name == g.Name {
			g.Exists = &Guest{ID: id, Name: ct.Name, Node: ct.Node, Kind: "lxc", Status: ct.Status, Tags: []string{"hemb"}}
		}
	}
	state := filepath.Join(dir, "state")
	mk := Maker{Client: c, Run: func(ctx context.Context, in io.Reader, args ...string) (string, error) {
		// the guest knows the public half; HEMB signs in with the private file named by -i
		pub := ""
		if rec, ok := ReadRecord(state, g.Name); ok {
			pub = rec.Public
		}
		return d.ssh(ctx, in, pub, args...)
	}, Binary: os.Args[0], Pair: d.pair, SSHPort: listenOnce(t), SSHWait: 200 * time.Millisecond}
	if err := mk.Make(context.Background(), &cfg, g, state); err != nil {
		t.Logf("make: %v", err) // a failed step; the next run goes on
	}
}

func TestPowerCutWhileMakingAGuest(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process per crash point")
	}
	same := func(t *testing.T, point, _, got, _ string) {
		t.Helper()
		st := (&diskPVE{path: filepath.Join(got, "pve.json")}).load()
		if len(st.CTs) != 1 {
			t.Fatalf("cut at %q: %d containers, want exactly 1", point, len(st.CTs))
		}
		var id int
		var ct *pveCT
		for i, c := range st.CTs {
			id, ct = i, c
		}
		if !ct.Agent || ct.Paired == 0 || !ct.KeyGone {
			t.Errorf("cut at %q: CT %d %+v: want its agent set up, paired, and the one-time key out", point, id, ct)
		}
		cfg, err := config.Load(filepath.Join(got, "etc", "hemb.json"))
		if err != nil {
			t.Fatal(err)
		}
		host := PairedGuest(cfg, "hemb-media")
		if host == "" || cfg.Components[0].Host != host {
			t.Errorf("cut at %q: paired %q, jellyfin on %q", point, host, cfg.Components[0].Host)
		}
		left, _ := filepath.Glob(filepath.Join(got, "state", "proxmox-*"))
		recs, _ := filepath.Glob(filepath.Join(got, "state", "proxmox-guests", "*"))
		var keys []string
		for _, f := range left {
			if !strings.HasSuffix(f, "known_hosts") && !strings.HasSuffix(f, "proxmox-guests") {
				keys = append(keys, filepath.Base(f))
			}
		}
		recs = slices.DeleteFunc(recs, func(f string) bool { return strings.Contains(f, ".hemb-tmp-") }) // never read
		if len(keys)+len(recs) > 0 {
			t.Errorf("cut at %q: left behind %v %v", point, keys, recs)
		}
	}
	n := faulttest.Walk(t, "make", faultSetup, same)
	t.Logf("make a guest: %d crash points", n)
	f := faulttest.WalkFailures(t, "make", faultSetup, same)
	t.Logf("make a guest: %d calls failed once", f)
}
