package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/selfupdate"
)

func TestHEMBUpdateButton(t *testing.T) {
	dir := t.TempDir()
	srv := &Server{ConfigPath: filepath.Join(dir, "hemb.json"), Version: "v0.1", LockPath: filepath.Join(dir, "hemb.lock")}
	oldCan, oldRun, oldExe := canInstall, updateRun, exePath
	t.Cleanup(func() {
		canInstall, updateRun, exePath = oldCan, oldRun, oldExe
		hembUpdates.Running, hembUpdates.Done = false, false
	})
	canInstall = func() (bool, string) { return true, "" }
	exePath = func() (string, error) { return filepath.Join(dir, "hemb"), nil }
	t.Setenv("HEMB_SRC", "")

	get := func() map[string]any {
		rec := httptest.NewRecorder()
		srv.handleHEMBUpdate(rec, httptest.NewRequest(http.MethodGet, "/api/hemb/update", nil))
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	// no source code here (unless this machine happens to have /opt/hemb): no button
	if _, err := os.Stat(selfupdate.DefaultSource); err != nil {
		if m := get(); m["can"] != false || m["why"] == "" {
			t.Fatalf("without source: %v", m)
		}
	}

	src := filepath.Join(dir, "src")
	_ = os.MkdirAll(filepath.Join(src, ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(src, "go.mod"), []byte("module "+selfupdate.Module+"\n"), 0o644)
	t.Setenv("HEMB_SRC", src)
	if selfupdate.FindGo() == "" {
		t.Skip("go isn't on this machine")
	}
	got := make(chan selfupdate.Options, 1)
	updateRun = func(ctx context.Context, o selfupdate.Options, log func(string)) (selfupdate.Result, error) {
		log("building")
		got <- o
		return selfupdate.Result{Old: "v0.1", New: "v0.2", Changed: true, Restarted: true}, nil
	}
	rec := httptest.NewRecorder()
	srv.handleHEMBUpdate(rec, httptest.NewRequest(http.MethodPost, "/api/hemb/update", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST: %d %s", rec.Code, rec.Body)
	}
	o := <-got
	if o.Src != src || !o.Restart || !o.NoWait || o.Current != "v0.1" {
		t.Fatalf("options %+v", o)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		m := get()
		if m["done"] == true {
			if m["changed"] != true || m["new"] != "v0.2" || m["error"] != "" {
				t.Fatalf("done: %v", m)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the update never finished")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "state", "hemb-source")); err != nil || string(b) != src+"\n" {
		t.Fatalf("source not remembered: %q %v", b, err)
	}
}
