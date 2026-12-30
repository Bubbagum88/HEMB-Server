package proxmox

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

// backupPVE is a Proxmox cluster that keeps its storage, pools and backup jobs, with the rights Proxmox checks: a
// PVEAdmin token may do everything here except change backup jobs.
type backupPVE struct {
	storage  map[string]map[string]string
	pools    map[string][]int
	job      map[string]string
	guests   []map[string]any
	files    map[string][]map[string]any // by node, on the storage
	offline  string
	admin    bool   // the token may change backup jobs too
	noPut    bool   // before 8.1: no PUT /pools
	pbsPass  string // what the backup server accepts
	writes   []string
	cut      int // fail the nth write after doing it (n > 0) or before (n < 0)
	taskErrs string
}

func newBackupPVE() *backupPVE {
	return &backupPVE{
		storage: map[string]map[string]string{"local": {"type": "dir", "content": "iso,vztmpl,backup"}, "local-lvm": {"type": "lvmthin", "content": "images,rootdir"},
			"nas": {"type": "cifs", "content": "backup"}, "hemb-media": {"type": "cifs", "content": "backup", "create-subdirs": "0"}},
		pools: map[string][]int{},
		files: map[string][]map[string]any{},
		guests: []map[string]any{{"vmid": 200, "name": "hemb", "node": "pve1", "type": "lxc", "status": "running", "uptime": 9000000},
			{"vmid": 201, "name": "hemb-media", "node": "pve1", "type": "lxc", "status": "running", "tags": "hemb", "uptime": 9000000},
			{"vmid": 202, "name": "haos", "node": "pve2", "type": "qemu", "status": "running", "tags": "hemb;x", "uptime": 9000000},
			{"vmid": 900, "name": "template", "node": "pve2", "type": "qemu", "status": "stopped", "tags": "hemb", "template": 1}},
	}
}

func (d *backupPVE) resources() []map[string]any {
	var out []map[string]any
	for _, n := range []string{"pve1", "pve2"} {
		st := "online"
		if n == d.offline {
			st = "offline"
		}
		out = append(out, map[string]any{"type": "node", "node": n, "status": st})
		for id, s := range d.storage {
			shared := 0
			if s["type"] == "cifs" || s["type"] == "pbs" {
				shared = 1
			}
			out = append(out, map[string]any{"type": "storage", "node": n, "storage": id, "content": s["content"], "plugintype": s["type"], "shared": shared, "maxdisk": 100 << 30, "disk": 40 << 30, "status": "available"})
		}
	}
	for _, g := range d.guests {
		g := g
		for p, ids := range d.pools {
			if slices.Contains(ids, g["vmid"].(int)) {
				g["pool"] = p
			}
		}
		out = append(out, g)
	}
	return out
}

func (d *backupPVE) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/api2/json")
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		_, _ = fmt.Fprintf(w, `{"data":null,"message":%q}`, msg)
	}
	data := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"data": v}) }
	if r.Header.Get("Authorization") != "PVEAPIToken="+testToken+"="+testSecret {
		fail(401, "authentication failure")
		return
	}
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	f := map[string]string{}
	if r.Method != http.MethodGet {
		_ = r.ParseForm()
		for k := range r.PostForm {
			f[k] = r.PostForm.Get(k)
		}
		d.writes = append(d.writes, r.Method+" "+p+" "+r.PostForm.Encode())
		if d.cut == -len(d.writes) {
			fail(500, "power cut")
			return
		}
		if d.cut == len(d.writes) {
			w = httptest.NewRecorder() // done, but the answer never arrives
			defer panic(http.ErrAbortHandler)
		}
	}
	id := strings.TrimPrefix(p, "/storage/")
	switch key := r.Method + " " + p; {
	case key == "GET /cluster/resources":
		data(d.resources())
	case key == "GET /cluster/backup":
		out := []map[string]any{{"id": "mine", "schedule": "sun 01:00", "storage": "local", "all": 1}}
		if d.job != nil {
			j := map[string]any{}
			for k, v := range d.job {
				j[k] = v
			}
			keep := map[string]string{}
			for _, x := range strings.Split(d.job["prune-backups"], ",") {
				k, v, _ := strings.Cut(x, "=")
				keep[k] = v
			}
			j["prune-backups"] = keep
			out = append(out, j)
		}
		data(out)
	case strings.HasPrefix(p, "/cluster/backup") && r.Method != http.MethodGet:
		if !d.admin {
			fail(403, "Permission check failed (/, Sys.Modify)")
			return
		}
		if e := d.setJob(r.Method, f); e != "" {
			fail(500, e)
			return
		}
		data(nil)
	case key == "GET /pools":
		out := []map[string]any{}
		for id := range d.pools {
			out = append(out, map[string]any{"poolid": id})
		}
		data(out)
	case key == "POST /pools":
		if d.pools[f["poolid"]] != nil {
			fail(500, "create pool failed: pool '"+f["poolid"]+"' already exists")
			return
		}
		d.pools[f["poolid"]] = []int{}
		data(nil)
	case r.Method == http.MethodPut && strings.HasPrefix(p, "/pools"):
		pool := f["poolid"]
		if p == "/pools" && d.noPut {
			fail(501, "Method 'PUT /pools' not implemented")
			return
		} else if p != "/pools" {
			pool = strings.TrimPrefix(p, "/pools/")
		}
		n, _ := strconv.Atoi(f["vms"])
		for _, ids := range d.pools {
			if slices.Contains(ids, n) {
				fail(500, "VM is already a pool member")
				return
			}
		}
		d.pools[pool] = append(d.pools[pool], n)
		data(nil)
	case key == "POST /storage":
		if d.storage[f["storage"]] != nil {
			fail(500, "storage ID already defined")
			return
		}
		d.storage[f["storage"]] = f
		data(nil)
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/storage/"):
		s := d.storage[id]
		if s == nil {
			fail(500, "storage '"+id+"' does not exist")
			return
		}
		out := map[string]string{}
		for k, v := range s {
			if k != "password" {
				out[k] = v
			}
		}
		data(out)
	case r.Method == http.MethodPut && strings.HasPrefix(p, "/storage/"):
		for k, v := range f {
			d.storage[id][k] = v
		}
		data(nil)
	case strings.HasSuffix(p, "/status") && strings.Contains(p, "/storage/"):
		s, active := d.storage[strings.Split(p, "/")[4]], 1
		if s["type"] == "pbs" && s["password"] != d.pbsPass {
			active = 0
		}
		data(map[string]any{"active": active})
	case strings.HasSuffix(p, "/content"):
		data(d.files[strings.Split(p, "/")[2]])
	case strings.HasSuffix(p, "/vzdump"):
		data("UPID:" + strings.Split(p, "/")[2] + ":vzdump")
	case strings.HasSuffix(p, "/tasks"):
		data([]map[string]any{{"status": d.taskErrs, "endtime": 5}})
	case strings.Contains(p, "/tasks/"):
		data(map[string]string{"status": "stopped", "exitstatus": "OK"})
	default:
		fail(501, "no such path "+key)
	}
}

func (d *backupPVE) setJob(method string, f map[string]string) string {
	switch method {
	case http.MethodPost:
		if d.job != nil {
			return "Job already exists"
		}
		if f["pool"] != "" && d.pools[f["pool"]] == nil {
			return "pool does not exist"
		}
		d.job = f
	case http.MethodPut:
		for k, v := range f {
			d.job[k] = v
		}
		if f["all"] == "1" {
			delete(d.job, "pool")
		} else if d.job["pool"] != "" {
			delete(d.job, "all")
		}
	case http.MethodDelete:
		d.job = nil
	}
	return ""
}

func (d *backupPVE) start(t *testing.T) *Client {
	t.Helper()
	srv := httptest.NewUnstartedServer(d)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	PollEvery, RetryWait = time.Millisecond, time.Millisecond
	return &Client{BaseURL: srv.URL, TokenID: testToken, Secret: testSecret, Fingerprint: Fingerprint(srv.Certificate().Raw)}
}

func backupConfig(t *testing.T, storage string) config.Config {
	cfg := config.Default().WithPath(filepath.Join(t.TempDir(), "hemb.json"))
	cfg.Proxmox = &config.Proxmox{URL: "https://192.0.2.50:8006", Backup: &config.ProxmoxBackup{Storage: storage, Schedule: "03:30", KeepDaily: 3, KeepWeekly: 2, KeepMonthly: 1}}
	return cfg
}

func TestBackupsJob(t *testing.T) {
	ctx := context.Background()
	d := newBackupPVE()
	d.admin = true
	mk := Maker{Client: d.start(t)}
	cfg := backupConfig(t, "nas")
	if m, err := mk.Backups(ctx, cfg); err != nil || len(m) != 0 {
		t.Fatalf("%v %v", m, err)
	}
	if got := d.pools["hemb"]; !slices.Equal(got, []int{201, 202}) {
		t.Errorf("only HEMB's guests go in its pool: %v", got)
	}
	for k, v := range map[string]string{"id": "hemb-guests", "pool": "hemb", "storage": "nas", "schedule": "03:30", "mode": "snapshot", "prune-backups": "keep-daily=3,keep-weekly=2,keep-monthly=1", "repeat-missed": "1", "all": ""} {
		if d.job[k] != v {
			t.Errorf("%s: %q, want %q", k, d.job[k], v)
		}
	}
	// again: nothing to change
	d.writes = nil
	if _, err := mk.Backups(ctx, cfg); err != nil || len(d.writes) != 0 {
		t.Errorf("a second run wrote: %v %v", d.writes, err)
	}
	// a new guest only joins the pool; what the person changed in Proxmox (the mode) stays
	d.job["mode"] = "stop"
	d.guests = append(d.guests, map[string]any{"vmid": 203, "name": "hemb-home", "node": "pve2", "type": "lxc", "status": "running", "tags": "hemb"})
	if _, err := mk.Backups(ctx, cfg); err != nil || len(d.writes) != 1 || !strings.HasPrefix(d.writes[0], "PUT /pools ") {
		t.Errorf("new guest: %v %v", d.writes, err)
	}
	cfg.Proxmox.Backup.Schedule, cfg.Proxmox.Backup.All = "sat 02:00", true
	if _, err := mk.Backups(ctx, cfg); err != nil || d.job["schedule"] != "sat 02:00" || d.job["all"] != "1" || d.job["pool"] != "" || d.job["mode"] != "stop" {
		t.Errorf("changed: %v %v", d.job, err)
	}
	// turned off by the person: left off, and said
	d.job["enabled"], d.writes = "0", nil
	if m, err := mk.Backups(ctx, cfg); err != nil || len(m) != 1 || !strings.Contains(m[0], "turned off") || len(d.writes) != 0 {
		t.Errorf("off: %v %v %v", m, err, d.writes)
	}
	if step, err := mk.StopBackups(ctx, cfg); err != nil || step != "" || d.job != nil {
		t.Errorf("stop: %q %v %v", step, err, d.job)
	}
	d.writes = nil
	if _, err := mk.StopBackups(ctx, cfg); err != nil || len(d.writes) != 0 {
		t.Errorf("stopping twice: %v %v", err, d.writes)
	}
}

// The token may not change jobs: HEMB's agent on a node does it, and without one the person gets the command.
func TestBackupsNeedAdministrator(t *testing.T) {
	ctx := context.Background()
	d := newBackupPVE()
	mk := Maker{Client: d.start(t)}
	cfg := backupConfig(t, "nas")
	m, err := mk.Backups(ctx, cfg)
	if err != nil || len(m) != 1 || !strings.Contains(m[0], "pvesh create /cluster/backup --schedule 03:30 --storage nas --prune-backups keep-daily=3,keep-weekly=2,keep-monthly=1 --pool hemb --id hemb-guests") ||
		!strings.Contains(m[0], "'{{guestname}}'") || strings.Contains(m[0], testSecret) {
		t.Fatalf("%v %v", m, err)
	}
	cfg.Machines = map[string]config.Machine{"192.0.2.51": {ProxmoxNode: "pve2", Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:00"}}}
	ag := &fakeNodeAgent{}
	mk.AgentFor = func(config.Config, string) (NodeAgent, error) { return ag, nil }
	if m, err := mk.Backups(ctx, cfg); err != nil || len(m) != 0 || len(ag.calls) != 1 || !strings.HasPrefix(ag.calls[0], "pvesh create") {
		t.Errorf("%v %v %v", m, err, ag.calls)
	}
	// an older agent that doesn't know how: the command, with why
	mk.AgentFor = func(config.Config, string) (NodeAgent, error) { return nil, fmt.Errorf("it runs an older HEMB") }
	if m, _ := mk.Backups(ctx, cfg); len(m) != 1 || !strings.Contains(m[0], "older HEMB") || !strings.Contains(m[0], "pvesh create") {
		t.Errorf("%v", m)
	}
	d.offline = "pve2"
	mk.AgentFor = func(config.Config, string) (NodeAgent, error) { t.Error("asked an offline node"); return ag, nil }
	if m, err := mk.Backups(ctx, cfg); err != nil || len(m) != 1 {
		t.Errorf("%v %v", m, err)
	}
}

func TestBackupStorageIsChecked(t *testing.T) {
	ctx := context.Background()
	d := newBackupPVE()
	d.admin = true
	d.storage["off"] = map[string]string{"type": "dir", "content": "backup", "disable": "1"}
	d.storage["ro"] = map[string]string{"type": "nfs", "content": "backup", "options": "vers=4,ro"}
	mk := Maker{Client: d.start(t)}
	for id, want := range map[string]string{"nope": "no storage called nope", "local-lvm": "isn't set up for backups", "off": "turned off", "ro": "read-only"} {
		if _, err := mk.Backups(ctx, backupConfig(t, id)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", id, err)
		}
	}
	if len(d.writes) != 0 {
		t.Errorf("wrote: %v", d.writes)
	}
	// HEMB's own share: Proxmox may make its backup folder there from now on
	cfg := backupConfig(t, "hemb-media")
	cfg.Proxmox.Shares = []config.ProxmoxShare{{Share: config.Share{Source: "//192.0.2.9/usb", At: "/mnt/media"}}}
	if _, err := mk.Backups(ctx, cfg); err != nil || d.storage["hemb-media"]["create-subdirs"] != "1" {
		t.Errorf("%v %v", err, d.storage["hemb-media"])
	}
}

func TestBackupServer(t *testing.T) {
	ctx := context.Background()
	d := newBackupPVE()
	d.admin, d.pbsPass, d.noPut = true, "pw-1", true
	mk := Maker{Client: d.start(t)}
	cfg := backupConfig(t, "hemb-pbs")
	cfg.Proxmox.Backup.Server = &config.ProxmoxBackupServer{Address: "192.0.2.60", Datastore: "main", Username: "hemb@pbs", Fingerprint: "sha256:" + strings.Repeat("ab", 32)}
	if _, err := mk.Backups(ctx, cfg); err == nil || !strings.Contains(err.Error(), "password is missing") {
		t.Errorf("no password: %v", err)
	}
	pass := func(p string) {
		if err := cfg.SetSecret(config.BackupServerSecret, "password", p); err != nil {
			t.Fatal(err)
		}
	}
	pass("pw-1")
	if m, err := mk.Backups(ctx, cfg); err != nil || len(m) != 0 {
		t.Fatalf("%v %v", m, err)
	}
	if s := d.storage["hemb-pbs"]; s["type"] != "pbs" || s["server"] != "192.0.2.60" || s["fingerprint"] != strings.TrimSuffix(strings.Repeat("ab:", 32), ":") {
		t.Errorf("storage: %v", s)
	}
	if len(d.pools["hemb"]) != 2 {
		t.Errorf("before Proxmox 8.1 the pool is filled the old way: %v", d.pools)
	}
	d.writes = nil
	if _, err := mk.Backups(ctx, cfg); err != nil || len(d.writes) != 0 {
		t.Errorf("a second run wrote: %v %v", d.writes, err)
	}
	// the password changed on the backup server
	d.pbsPass = "pw-2"
	if _, err := mk.Backups(ctx, cfg); err == nil || !strings.Contains(err.Error(), "can't use the backup server") || strings.Contains(err.Error(), "pw-") {
		t.Errorf("old password: %v", err)
	}
	pass("pw-2")
	if _, err := mk.Backups(ctx, cfg); err != nil {
		t.Errorf("new password: %v", err)
	}
	cfg.Proxmox.Backup.Storage = "nas"
	if _, err := mk.Backups(ctx, cfg); err == nil || !strings.Contains(err.Error(), "something else") {
		t.Errorf("a storage of the person's is left alone: %v", err)
	}
}

// A guest in a pool of the person's own stays there, and HEMB says that it isn't covered.
func TestBackupsLeaveOtherPoolsAlone(t *testing.T) {
	d := newBackupPVE()
	d.admin = true
	d.pools["family"] = []int{201}
	mk := Maker{Client: d.start(t)}
	cfg := backupConfig(t, "nas")
	m, err := mk.Backups(context.Background(), cfg)
	if err != nil || len(m) != 1 || !strings.Contains(m[0], "hemb-media: it is in your pool family") || !slices.Equal(d.pools["hemb"], []int{202}) {
		t.Errorf("%v %v %v", m, err, d.pools)
	}
}

// A cut at any write, before or after Proxmox did it: running again ends where an uninterrupted run does.
func TestPowerCutWhileSettingUpBackups(t *testing.T) {
	run := func(cut int) (string, int) {
		d := newBackupPVE()
		d.admin, d.pbsPass, d.cut = true, "pw-1", cut
		mk := Maker{Client: d.start(t)}
		cfg := backupConfig(t, "hemb-pbs")
		cfg.Proxmox.Backup.Server = &config.ProxmoxBackupServer{Address: "192.0.2.60", Datastore: "main", Username: "hemb@pbs", Fingerprint: "sha256:" + strings.Repeat("ab", 32)}
		if err := cfg.SetSecret(config.BackupServerSecret, "password", "pw-1"); err != nil {
			t.Fatal(err)
		}
		_, err := mk.Backups(context.Background(), cfg)
		if (err != nil) != (cut != 0) {
			t.Fatalf("cut %d: %v", cut, err)
		}
		n := len(d.writes)
		if cut != 0 {
			d.cut = 0
			if m, err := mk.Backups(context.Background(), cfg); err != nil || len(m) != 0 {
				t.Errorf("cut %d, again: %v %v", cut, m, err)
			}
		}
		b, _ := json.Marshal([]any{d.storage, d.pools, d.job})
		return string(b), n
	}
	want, writes := run(0)
	if writes != 5 { // the storage, the pool, two guests, the job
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

func TestReadBackups(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	d := newBackupPVE()
	d.admin = true
	c := d.start(t)
	cfg := backupConfig(t, "nas")
	b := *cfg.Proxmox.Backup
	b.Since = now.Add(-30 * 24 * time.Hour)
	st, err := ReadBackups(ctx, c, b, now)
	if err != nil || st.OK || !strings.Contains(st.Detail, "isn't in Proxmox yet") {
		t.Errorf("no job: %+v %v", st, err)
	}
	if _, err := (Maker{Client: c}).Backups(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	file := func(id int, age time.Duration) map[string]any {
		return map[string]any{"vmid": id, "ctime": now.Add(-age).Unix(), "size": 5 << 30, "volid": "x"}
	}
	read := func() map[string]GuestBackup {
		t.Helper()
		if st, err = ReadBackups(ctx, c, b, now); err != nil {
			t.Fatal(err)
		}
		m := map[string]GuestBackup{}
		for _, g := range st.Guests {
			m[g.Name] = g
		}
		return m
	}
	// a NAS shows the same files on every node: counted once
	d.files["pve1"] = []map[string]any{file(201, 30*time.Hour), file(201, 6*time.Hour), file(202, 80*time.Hour)}
	d.files["pve2"] = d.files["pve1"]
	d.taskErrs = "job errors"
	g := read()
	if m := g["hemb-media"]; !m.OK || m.Count != 2 || m.SizeMB != 5<<10 || m.Detail != "last backup 6 hours ago" {
		t.Errorf("media: %+v", m)
	}
	if m := g["haos"]; m.OK || st.OK || !strings.Contains(m.Detail, "3 days ago; the last run said: job errors") || m.Fix == "" {
		t.Errorf("haos: %+v", m)
	}
	if len(g) != 2 {
		t.Errorf("a template or the person's own guest is listed: %v", g)
	}
	d.offline = "pve2"
	if m := read()["haos"]; !strings.Contains(m.Fix, "pve2 is offline") {
		t.Errorf("offline: %+v", m)
	}
	d.offline = ""
	// never backed up: fine just after setting it up, or for a guest that just started, wrong later
	d.files["pve1"], d.files["pve2"] = nil, nil
	if m := read()["haos"]; m.OK {
		t.Errorf("no backup for a month: %+v", m)
	}
	d.guests[2]["uptime"] = 600
	if m := read()["haos"]; !m.OK {
		t.Errorf("a new guest: %+v", m)
	}
	b.Since = now.Add(-time.Hour)
	if m := read()["hemb-media"]; !m.OK || !st.OK {
		t.Errorf("just set up: %+v", m)
	}
	d.job["prune-backups"] = "keep-all=1"
	if read(); st.OK || !strings.Contains(st.Detail, "differs") {
		t.Errorf("the job was changed: %+v", st)
	}
	// each node keeps its own backups
	b.Storage, d.job["storage"], d.job["prune-backups"] = "local", "local", Prune(b)
	b.Since = now.Add(-30 * 24 * time.Hour)
	d.files["pve2"] = []map[string]any{file(202, time.Hour)}
	if g := read(); !g["haos"].OK || g["hemb-media"].OK {
		t.Errorf("local: %+v", g)
	}
}

func TestBackUpNow(t *testing.T) {
	d := newBackupPVE()
	mk := Maker{Client: d.start(t)}
	b := *backupConfig(t, "nas").Proxmox.Backup
	if err := mk.BackUpNow(context.Background(), b, nil); err != nil || len(d.writes) != 2 || !strings.Contains(d.writes[0], "POST /nodes/pve1/vzdump") || !strings.Contains(d.writes[0], "vmid=201") {
		t.Errorf("%v %v", err, d.writes)
	}
	if err := mk.BackUpNow(context.Background(), b, []string{"nope"}); err == nil || !strings.Contains(err.Error(), "no guest called nope") {
		t.Errorf("%v", err)
	}
	d.offline, d.writes = "pve2", nil
	if err := mk.BackUpNow(context.Background(), b, nil); err == nil || !strings.Contains(err.Error(), "haos: pve2 is offline") || len(d.writes) != 1 {
		t.Errorf("the others are backed up: %v %v", err, d.writes)
	}
}

func TestBackupTargets(t *testing.T) {
	d := newBackupPVE()
	got, err := BackupTargets(context.Background(), d.start(t))
	if err != nil || len(got) != 3 || got[0].ID != "hemb-media" || got[1].ID != "nas" || got[2].ID != "local" || got[2].Shared || got[1].FreeGB != 60 || len(got[1].Nodes) != 2 {
		t.Errorf("%+v %v", got, err)
	}
}
