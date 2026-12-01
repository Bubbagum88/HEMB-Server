package proxmox

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// writeFake is a Proxmox API that also takes POSTs: tasks finish at once, and every POST is recorded.
type writeFake struct {
	mu    sync.Mutex
	get   map[string]string
	posts []string // "path form"
	// errs answers "METHOD path" with an error: "403 message" or "500 message"
	errs map[string]string
}

func (w *writeFake) start(t *testing.T) *Client {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PVEAPIToken="+testToken+"="+testSecret {
			http.Error(rw, "authentication failure", http.StatusUnauthorized)
			return
		}
		p := strings.TrimPrefix(r.URL.RequestURI(), "/api2/json")
		w.mu.Lock()
		defer w.mu.Unlock()
		if e, ok := w.errs[r.Method+" "+p]; ok {
			code, msg, _ := strings.Cut(e, " ")
			c, _ := strconv.Atoi(code)
			rw.WriteHeader(c)
			_, _ = rw.Write([]byte(`{"data":null,"message":"` + msg + `"}`))
			return
		}
		if r.Method != http.MethodGet {
			_ = r.ParseForm()
			w.posts = append(w.posts, r.Method+" "+p+" "+r.PostForm.Encode())
			_, _ = rw.Write([]byte(`{"data":"UPID:pve2:0001:task:` + strings.ReplaceAll(p, "/", "_") + `:root@pam:"}`))
			return
		}
		if strings.Contains(p, "/tasks/") {
			_, _ = rw.Write([]byte(`{"data":{"status":"stopped","exitstatus":"OK"}}`))
			return
		}
		d, ok := w.get[p]
		if !ok {
			http.Error(rw, "no such path", http.StatusNotImplemented)
			return
		}
		_, _ = rw.Write([]byte(`{"data":` + d + `}`))
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	PollEvery, RetryWait = time.Millisecond, time.Millisecond
	return &Client{BaseURL: srv.URL, TokenID: testToken, Secret: testSecret, Fingerprint: Fingerprint(srv.Certificate().Raw)}
}

func TestEnsureTemplate(t *testing.T) {
	w := &writeFake{get: map[string]string{
		"/nodes/pve2/storage/local/content?content=vztmpl": `[{"volid":"local:vztmpl/debian-12-standard_12.7-1_amd64.tar.zst"}]`,
		"/nodes/pve2/aplinfo": `[{"template":"debian-12-standard_12.7-1_amd64.tar.zst","section":"system"},
			{"template":"debian-13-standard_13.1-2_amd64.tar.zst","section":"system"},
			{"template":"debian-13-standard_13.10-1_amd64.tar.zst","section":"system"},
			{"template":"ubuntu-24.04-standard_24.04-2_amd64.tar.zst","section":"system"},
			{"template":"debian-13-turnkey-nextcloud_18.0-1_amd64.tar.gz","section":"turnkeylinux"}]`,
	}}
	c := w.start(t)
	v, err := c.EnsureTemplate(context.Background(), "pve2", "local")
	if err != nil || v != "local:vztmpl/debian-13-standard_13.10-1_amd64.tar.zst" {
		t.Fatalf("%s %v", v, err)
	}
	if len(w.posts) != 1 || !strings.Contains(w.posts[0], "/nodes/pve2/aplinfo storage=local&template=debian-13-standard_13.10-1") {
		t.Errorf("posts: %v", w.posts)
	}
	// already there: nothing is downloaded
	w.posts = nil
	w.get["/nodes/pve2/storage/local/content?content=vztmpl"] = `[{"volid":"local:vztmpl/debian-13-standard_13.10-1_amd64.tar.zst"}]`
	if v, err := c.EnsureTemplate(context.Background(), "pve2", "local"); err != nil || !strings.HasSuffix(v, "13.10-1_amd64.tar.zst") || len(w.posts) != 0 {
		t.Errorf("second time: %s %v %v", v, err, w.posts)
	}
}

func TestLXCForm(t *testing.T) {
	g := GuestPlan{Name: "hemb-media", Node: "pve2", Apps: []string{"jellyfin", "sonarr"}, Cores: 4, RAMMB: 2304, SwapMB: 512,
		DiskGB: 8, Storage: "local-lvm", Bridge: "vmbr0", Address: "192.0.2.57/24", Gateway: "192.0.2.254", Features: []string{"nesting=1", "keyctl=1"}}
	f := LXCSpec{ID: 201, Template: "local:vztmpl/debian-13-standard_13.1-2_amd64.tar.zst", Plan: g, SSHKey: "ssh-ed25519 AAAA x"}.Form()
	for k, want := range map[string]string{
		"vmid": "201", "hostname": "hemb-media", "memory": "2304", "rootfs": "local-lvm:8", "unprivileged": "1", "onboot": "1",
		"net0": "name=eth0,bridge=vmbr0,ip=192.0.2.57/24,gw=192.0.2.254", "features": "nesting=1,keyctl=1", "tags": "hemb",
		"ssh-public-keys": "ssh-ed25519 AAAA x", "start": "1",
	} {
		if f.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, f.Get(k), want)
		}
	}
	g.Address = "dhcp"
	if net := (LXCSpec{Plan: g}).Form().Get("net0"); net != "name=eth0,bridge=vmbr0,ip=dhcp" {
		t.Errorf("dhcp: %s", net)
	}
}

func TestWaitTaskFailed(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, _ = rw.Write([]byte(`{"data":{"status":"stopped","exitstatus":"unable to create CT 201 - no space left"}}`))
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Fingerprint: Fingerprint(srv.Certificate().Raw)}
	if err := c.WaitTask(context.Background(), "pve2", "UPID:x"); err == nil || !strings.Contains(err.Error(), "no space left") {
		t.Errorf("%v", err)
	}
}

func TestAPIErrorNamesTheParameter(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(rw).Encode(map[string]any{"data": nil, "errors": map[string]string{"features": "only root can set this"}})
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Fingerprint: Fingerprint(srv.Certificate().Raw)}
	err := c.Post(context.Background(), "/nodes/pve2/lxc", url.Values{}, nil)
	if err == nil || !strings.Contains(err.Error(), "features: only root can set this") {
		t.Errorf("%v", err)
	}
}

func TestVersionNewer(t *testing.T) {
	if !versionNewer("13.10-1", "13.9-3") || versionNewer("13.1-2", "13.1-2") || !versionNewer("12.7-1", "12.7") {
		t.Error("versionNewer")
	}
}

// TestOneTimeKey checks the key files with OpenSSH's own ssh-keygen when it is installed.
func TestOneTimeKey(t *testing.T) {
	k, err := NewOneTimeKey("hemb-setup-test")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(k.Public, "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA") || !strings.HasSuffix(k.Public, " hemb-setup-test") {
		t.Errorf("public: %s", k.Public)
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen isn't installed")
	}
	f := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(f, k.Private, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ssh-keygen", "-y", "-f", f).CombinedOutput()
	if err != nil {
		t.Fatalf("ssh-keygen can't read it: %v %s", err, out)
	}
	if got := strings.Fields(string(out)); len(got) < 2 || got[1] != strings.Fields(k.Public)[1] {
		t.Errorf("ssh-keygen derived %s, want %s", out, k.Public)
	}
}

// TestReadsAreRetried: a read that fails on the way is tried again; a refusal isn't, and nothing is posted twice.
func TestReadsAreRetried(t *testing.T) {
	var gets, posts int
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
			rw.WriteHeader(596)
			return
		}
		gets++
		switch {
		case strings.HasSuffix(r.URL.Path, "/flaky") && gets < 3:
			rw.WriteHeader(596) // pveproxy lost the node behind it
		case strings.HasSuffix(r.URL.Path, "/flaky"):
			_, _ = rw.Write([]byte(`{"data":7}`))
		default:
			rw.WriteHeader(500)
			_, _ = rw.Write([]byte(`{"data":null,"message":"storage 'x' does not exist"}`))
		}
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	PollEvery, RetryWait = time.Millisecond, time.Millisecond
	c := &Client{BaseURL: srv.URL, Fingerprint: Fingerprint(srv.Certificate().Raw)}
	var n Num
	if err := c.Get(context.Background(), "/flaky", &n); err != nil || n != 7 || gets != 3 {
		t.Fatalf("flaky read: %v %v after %d tries", err, n, gets)
	}
	gets = 0
	if err := c.Get(context.Background(), "/storage/x", nil); err == nil || gets != 1 {
		t.Fatalf("a refusal is answered at once: %v after %d tries", err, gets)
	}
	if err := c.Post(context.Background(), "/nodes/pve1/lxc", url.Values{}, nil); err == nil || posts != 1 {
		t.Fatalf("a write is never repeated: %v, %d posts", err, posts)
	}
	wrong := &Client{BaseURL: srv.URL, Fingerprint: strings.Repeat("00:", 31) + "00"}
	gets = 0
	if err := wrong.Get(context.Background(), "/flaky", nil); err == nil || gets != 0 {
		t.Fatalf("a certificate that isn't the pinned one: %v, %d answered", err, gets)
	}
}
