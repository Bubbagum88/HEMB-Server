package ops

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
)

// Listing backups can wake a NAS, so a good answer is kept for an hour and a bad one for minutes.
func TestGuestBackupsAreKept(t *testing.T) {
	asked, job := 0, `[]`
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := strings.TrimPrefix(r.URL.Path, "/api2/json"); {
		case p == "/cluster/backup":
			asked++
			_, _ = w.Write([]byte(`{"data":` + job + `}`))
		case p == "/cluster/resources":
			_, _ = w.Write([]byte(`{"data":[{"type":"node","node":"pve1","status":"online"},{"type":"storage","node":"pve1","storage":"nas","shared":1}]}`))
		default:
			_, _ = w.Write([]byte(`{"data":[]}`))
		}
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	ctx, now := context.Background(), time.Now()
	cfg := config.Default().WithPath(filepath.Join(t.TempDir(), "hemb.json"))
	if guestBackups(ctx, cfg, now) != nil {
		t.Error("nothing to look after")
	}
	cfg.Proxmox = &config.Proxmox{URL: srv.URL, TokenID: "hemb@pve!hemb", Fingerprint: proxmox.Fingerprint(srv.Certificate().Raw),
		Backup: &config.ProxmoxBackup{Storage: "nas", Schedule: "03:30", KeepDaily: 3}}
	if st := guestBackups(ctx, cfg, now); st == nil || st.OK || asked != 1 {
		t.Fatalf("%+v, asked %d", st, asked)
	}
	job = `[{"id":"hemb-guests","schedule":"03:30","storage":"nas","pool":"hemb","prune-backups":{"keep-daily":"3"}}]`
	if guestBackups(ctx, cfg, now.Add(time.Minute)); asked != 1 {
		t.Errorf("asked again within a minute")
	}
	if st := guestBackups(ctx, cfg, now.Add(6*time.Minute)); !st.OK || asked != 2 {
		t.Errorf("fixed: %+v, asked %d", st, asked)
	}
	if guestBackups(ctx, cfg, now.Add(50*time.Minute)); asked != 2 {
		t.Errorf("a good answer wasn't kept")
	}
	cfg.Proxmox.Backup.Schedule = "04:00"
	if st := guestBackups(ctx, cfg, now.Add(51*time.Minute)); st.OK || asked != 3 {
		t.Errorf("new settings are looked at at once: %+v, asked %d", st, asked)
	}
}
