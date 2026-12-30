package main

import (
	"bufio"
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
)

func TestProxmoxBackupCommand(t *testing.T) {
	var writes []string
	job := `[]`
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/api2/json")
		if r.Method != http.MethodGet {
			_ = r.ParseForm()
			writes = append(writes, r.Method+" "+p+" "+r.PostForm.Encode())
			switch {
			case r.Method == http.MethodPost && p == "/cluster/backup":
				f := r.PostForm
				job = `[{"id":"hemb-guests","schedule":"` + f.Get("schedule") + `","storage":"nas","pool":"hemb","prune-backups":"` + f.Get("prune-backups") + `"}]`
			case r.Method == http.MethodDelete:
				job = `[]`
			}
			_, _ = w.Write([]byte(`{"data":null}`))
			return
		}
		data := map[string]string{
			"/cluster/resources": `[{"type":"node","node":"pve1","status":"online"},{"type":"storage","node":"pve1","storage":"nas","content":"backup","plugintype":"nfs","shared":1},
				{"type":"storage","node":"pve1","storage":"local","content":"backup,iso","plugintype":"dir"},{"type":"lxc","vmid":201,"name":"hemb-media","node":"pve1","tags":"hemb","pool":"hemb","uptime":60}]`,
			"/cluster/backup": job, "/pools": `[{"poolid":"hemb"}]`, "/storage/nas": `{"type":"nfs","content":"backup"}`, "/nodes/pve1/storage/nas/content": `[]`}[p]
		if data == "" {
			http.Error(w, "no such path", http.StatusNotImplemented)
			return
		}
		_, _ = w.Write([]byte(`{"data":` + data + `}`))
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "hemb.json")
	cfg := config.Default().WithPath(path)
	cfg.Proxmox = &config.Proxmox{URL: srv.URL, TokenID: "hemb@pve!hemb", Fingerprint: proxmox.Fingerprint(srv.Certificate().Raw)}
	if err := cfg.SetProxmoxSecret("placeholder"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		t.Helper()
		cfg, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = proxmoxBackup(cfg, args, backupServerFlags{}, bufio.NewReader(strings.NewReader("")), &out)
		return out.String(), err
	}
	if out, err := run(); err != nil || !strings.Contains(out, "nas ") || !strings.Contains(out, "lost with its disk") || len(writes) != 0 {
		t.Errorf("the choices: %v\n%s", err, out)
	}
	if _, err := run("now"); err == nil {
		t.Error("backed up to nowhere")
	}
	for _, bad := range [][]string{{"schedule=03:30"}, {"storage=nas", "schedule=noon"}, {"storage=nas", "keep=3"}, {"storage=nas", "colour=red"}} {
		if _, err := run(bad...); err == nil || len(writes) != 0 {
			t.Errorf("%v: %v %v", bad, err, writes)
		}
	}
	out, err := run("storage=nas", "schedule=02:00")
	if err != nil || !strings.Contains(out, "✓ hemb-media") || !strings.Contains(out, "no backup yet") {
		t.Errorf("%v\n%s", err, out)
	}
	cfg, _ = config.Load(path)
	if b := cfg.Proxmox.Backup; b == nil || b.Schedule != "02:00" || b.KeepDaily != 3 || b.Since.IsZero() || len(writes) != 1 {
		t.Errorf("%+v %v", b, writes)
	}
	if _, err := run("off"); err != nil || !strings.HasPrefix(writes[len(writes)-1], "DELETE /cluster/backup/hemb-guests") {
		t.Errorf("off: %v %v", err, writes)
	}
	if cfg, _ = config.Load(path); cfg.Proxmox.Backup != nil {
		t.Error("still in the config")
	}
}
