package realtest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/paths"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// machine is this computer with one home on it: its own config, state, stack and data folders, the real Docker.
type machine struct {
	dir, hemb, conf string
	cfg             config.Config
	all, now        home // the home as planned, and what's in it at the moment
}

// newMachine builds hemb and writes the home's config. It refuses a machine that already runs HEMB apps: these
// tests remove apps and wipe their data, under the same Compose project names a real home uses.
func newMachine(t *testing.T, h home) *machine {
	t.Helper()
	out, err := exec.Command("docker", "ps", "-a", "--filter", "label=com.docker.compose.project", "--format", `{{.Label "com.docker.compose.project"}}`).CombinedOutput()
	if err != nil {
		t.Fatalf("Docker doesn't answer: %v\n%s", err, out)
	}
	for _, p := range strings.Fields(string(out)) {
		if strings.HasPrefix(p, "hemb-") {
			t.Fatalf("this machine already has the HEMB app %s: these tests remove apps and delete their data, so they only run on a machine without any", p)
		}
	}
	if os.Geteuid() != 0 {
		t.Fatal("hemb apply installs as root: run these tests with sudo")
	}
	m := &machine{dir: t.TempDir(), all: h, now: h}
	m.hemb = filepath.Join(m.dir, "hemb")
	if out, err := exec.Command("go", "build", "-o", m.hemb, "../../cmd/hemb").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	m.conf = filepath.Join(m.dir, "etc", "hemb.json")
	ip := lanAddress(t)
	cfg := config.Default().WithPath(m.conf)
	cfg.ServerName, cfg.ServerIP, cfg.TZ = "hemb-test", ip, "Etc/UTC"
	cfg.DataDir = filepath.Join(m.dir, "data")
	cfg.MediaDir = filepath.Join(m.dir, "library", "media")
	cfg.DownloadsDir = filepath.Join(m.dir, "library", "downloads")
	cfg.StackDir = filepath.Join(m.dir, "stack")
	cfg.HA = config.HomeAssistant{URL: "http://" + ip + ":8123", TokenFile: "ha-token"}
	cfg.Components = h.apps
	if err := cfg.Save(m.conf); err != nil {
		t.Fatal(err)
	}
	for name := range h.secrets {
		app, option, _ := strings.Cut(name, ".")
		if err := cfg.SetSecret(app, option, madeUp()); err != nil {
			t.Fatal(err)
		}
	}
	m.cfg = cfg
	// t.TempDir's folder is only root's, and the apps run as the media user
	for d := m.dir; d != os.TempDir() && d != "/"; d = filepath.Dir(d) {
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if t.Failed() {
			m.logs(t)
		}
		for _, a := range h.apps {
			m.down(t, a.ID)
		}
	})
	return m
}

// lanAddress is this machine's own address on its network: containers can't reach each other through 127.0.0.1.
func lanAddress(t *testing.T) string {
	t.Helper()
	c, err := net.Dial("udp", "192.0.2.1:9") // sends nothing: it only asks which address the route uses
	if err != nil {
		t.Fatalf("this machine has no network address: %v", err)
	}
	defer c.Close()
	ip := c.LocalAddr().(*net.UDPAddr).IP
	if ip.IsPrivate() {
		return ip.String()
	}
	// A home has private addresses, and apps count on it (SABnzbd refuses any other). On a cloud machine without
	// one, the host's address on Docker's own network does the same job.
	out, err := exec.Command("docker", "network", "inspect", "bridge", "-f", "{{(index .IPAM.Config 0).Gateway}}").Output()
	if err != nil {
		t.Fatalf("this machine's address %s isn't private, and Docker's bridge has none: %v", ip, err)
	}
	return strings.TrimSpace(string(out))
}

func madeUp() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (m *machine) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute) // the first apply pulls every image
	defer cancel()
	cmd := exec.CommandContext(ctx, m.hemb, args...)
	cmd.Dir = m.dir
	cmd.Env = append(os.Environ(), "HEMB_CONFIG="+m.conf)
	cmd.Stdin = strings.NewReader(strings.Repeat("\n", 50)) // Enter on every question (hemb add)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	if err != nil {
		err = fmt.Errorf("hemb %s: %w\n%s", strings.Join(args, " "), err, errs.String())
	}
	return out.String(), err
}

// apply runs hemb apply and fails the test for a step that failed, or that asks the person for something HEMB
// should do itself. Steps that are manual in the catalog are the person's; before Home Assistant has an account
// (haReady false), so are the links into it.
func (m *machine) apply(t *testing.T, haReady bool) {
	t.Helper()
	out, err := m.run(t, "apply")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(paths.State(m.conf), "last-apply.json"))
	if err != nil {
		t.Fatal(err)
	}
	var steps []ops.StepResult
	if err := json.Unmarshal(b, &steps); err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		o := s.Outcome
		switch {
		case o.Status == verbs.Failed:
			t.Errorf("apply: %s: %s failed: %s", s.Component, s.Label, o.Detail)
		case strings.HasPrefix(o.Text, "Nothing to share yet"): // no TV or phone has Jellyfin open here
		case o.Status == verbs.Manual && o.Detail != "needs you" && !strings.HasPrefix(o.Detail, "nothing in this home provides ") &&
			(haReady || s.Component != hub):
			t.Errorf("apply: %s: %s needs a person: %s (%s)", s.Component, s.Label, o.Detail, o.Text)
		}
	}
	if t.Failed() {
		t.Logf("the whole apply:\n%s", out)
		m.logs(t) // now: a later phase may replace the containers, and their logs with them
		t.FailNow()
	}
}

// healthy waits until hemb check finds nothing wrong with the apps and the connections between them. (What it says
// about the machine itself, like free space, isn't about the apps.)
func (m *machine) healthy(t *testing.T) {
	t.Helper()
	var bad []string
	for end := time.Now().Add(5 * time.Minute); ; time.Sleep(5 * time.Second) {
		if bad = m.problems(t); len(bad) == 0 {
			return
		}
		if time.Now().After(end) {
			t.Errorf("hemb check, after 5 minutes:\n  %s", strings.Join(bad, "\n  "))
			return
		}
	}
}

func (m *machine) problems(t *testing.T) (bad []string) {
	t.Helper()
	out, err := m.run(t, "check", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var rep ops.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("hemb check --json: %v\n%s", err, out)
	}
	if len(rep.Nodes) != len(m.now.apps) {
		bad = append(bad, fmt.Sprintf("%d apps in the check, %d in the home", len(rep.Nodes), len(m.now.apps)))
	}
	for _, n := range rep.Nodes {
		if n.Checked && !n.Result.OK {
			bad = append(bad, n.ID+": "+n.Result.Detail)
		}
		if n.Docker == nil {
			bad = append(bad, n.ID+": Docker has no containers for it")
		} else if !n.Docker.OK {
			bad = append(bad, n.ID+": Docker: "+n.Docker.Detail)
		}
		if n.Login != nil && !n.Login.OK {
			bad = append(bad, n.ID+": sign-in: "+n.Login.Detail)
		}
	}
	for _, r := range rep.Routes {
		if r.Provider == "" || r.OK || r.Provider == "Plex Media Server" { // Plex links sign in at plex.tv, with a person's account
			continue
		}
		why := r.BrokenAt
		for _, l := range r.Links {
			if !l.Result.OK {
				why += ": " + l.Result.Detail
				break
			}
		}
		bad = append(bad, r.Name+": "+why)
	}
	ours := map[string]bool{}
	for _, l := range m.all.links {
		ours[l.name] = ours[l.name] || (l.in == hub && m.now.has(l.from))
	}
	for _, e := range rep.HABroken {
		if !ours[e.Domain] {
			continue // Home Assistant's own (Radio Browser without internet), or a removed app's, left to the person
		}
		bad = append(bad, "Home Assistant's "+e.Domain+" integration: "+e.State+" "+e.Reason)
	}
	for _, l := range rep.Leftover {
		if l.Consumer == hub {
			continue // said to the person when the app was removed
		}
		bad = append(bad, "left over: "+l.Consumer+" to "+l.Provider+": "+l.Why)
	}
	return bad
}

// linked compares what's in the apps, asked through their own APIs, with what this home should have: nothing
// missing, nothing twice, nothing left over. Then it has the *arr apps test their connections themselves.
func (m *machine) linked(t *testing.T) {
	t.Helper()
	got := map[string][]string{}
	want := m.now.wanted(m.all)
	for key := range want {
		app, list, _ := strings.Cut(key, " ")
		names, err := m.list(app, list)
		if err != nil {
			t.Errorf("reading %s: %v", key, err)
			continue
		}
		sort.Strings(names)
		got[key] = names
		if !reflect.DeepEqual(names, want[key]) {
			t.Errorf("%s: got %q, want %q", key, names, want[key])
		}
	}
	for _, x := range []struct{ app, list string }{{"sonarr", "downloadclient"}, {"sonarr", "notification"}, {"radarr", "downloadclient"},
		{"radarr", "notification"}, {"lidarr", "downloadclient"}, {"prowlarr", "applications"}} {
		if !m.now.has(x.app) {
			continue
		}
		if err := m.arr(x.app, "POST", x.list+"/testall", nil); err != nil {
			t.Errorf("%s's own test of its %s: %v", x.app, x.list, err)
		}
	}
	for name := range m.all.secrets {
		app, option, _ := strings.Cut(name, ".")
		if option != "web_password" || !m.now.has(app) || m.secret(app, "api_key") == "" { // the *arr apps
			continue
		}
		var conf struct{ AuthenticationMethod, Username string }
		if err := m.arr(app, "GET", "config/host", &conf); err != nil {
			t.Errorf("reading %s's sign-in: %v", app, err)
		} else if conf.AuthenticationMethod != "forms" || conf.Username != "admin" {
			t.Errorf("%s: sign-in is %q for %q, want forms for admin", app, conf.AuthenticationMethod, conf.Username)
		}
	}
	if len(m.all.secrets) > 0 {
		if out, err := m.run(t, "logins"); err != nil || strings.Contains(out, "WRONG") {
			t.Errorf("hemb logins: %v\n%s", err, out)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
}

func (m *machine) secret(app, name string) string { v, _ := m.cfg.Secret(app, name); return v }

func (m *machine) arr(app, method, path string, out any) error {
	at := map[string]string{"sonarr": "8989/api/v3/", "radarr": "7878/api/v3/", "lidarr": "8686/api/v1/", "prowlarr": "9696/api/v1/"}[app]
	return m.call(method, at+path, http.Header{"X-Api-Key": {m.secret(app, "api_key")}}, nil, out)
}

// list reads the names in one of an app's lists.
func (m *machine) list(app, list string) ([]string, error) {
	pick := func(objs []map[string]any, field string) []string {
		names := []string{}
		for _, o := range objs {
			names = append(names, fmt.Sprint(o[field]))
		}
		return names
	}
	var objs []map[string]any
	switch app + " " + list {
	case "home-assistant integrations":
		entries, err := ha.New(m.cfg.HA.URL, m.cfg.Token()).Entries(context.Background(), "")
		ours := map[string]bool{}
		for _, l := range m.all.links {
			ours[l.name] = l.in == hub || ours[l.name]
		}
		names := []string{}
		for _, e := range entries { // Home Assistant has some of its own from the start (sun, backup, ...)
			if ours[e.Domain] {
				names = append(names, e.Domain)
			}
		}
		return names, err
	case "jellyfin keys", "jellyfin libraries":
		h := http.Header{"Authorization": {`MediaBrowser Client="HEMB test", Token="` + m.secret("jellyfin", "login") + `"`}}
		if list == "libraries" {
			err := m.call("GET", "8096/Library/VirtualFolders", h, nil, &objs)
			return pick(objs, "Name"), err
		}
		var keys struct{ Items []map[string]any }
		err := m.call("GET", "8096/Auth/Keys", h, nil, &keys)
		return pick(keys.Items, "AppName"), err
	}
	path := map[string]string{"root folders": "rootfolder", "download clients": "downloadclient", "connections": "notification", "apps": "applications"}[list]
	field := "name"
	if list == "root folders" {
		field = "path"
	}
	err := m.arr(app, "GET", path, &objs)
	return pick(objs, field), err
}

// call asks a program on this machine: at is its port and path. body is JSON, or a form when it's url.Values.
func (m *machine) call(method, at string, h http.Header, body, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var b []byte
	kind := "application/json"
	switch v := body.(type) {
	case nil:
	case url.Values:
		b, kind = []byte(v.Encode()), "application/x-www-form-urlencoded"
	default:
		b, _ = json.Marshal(v)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+m.cfg.ServerIP+":"+at, bytes.NewReader(b))
	if err != nil {
		return err
	}
	for k, v := range h {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", kind)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var answer bytes.Buffer
	if _, err := answer.ReadFrom(resp.Body); err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s answered %s: %.300s", method, at, resp.Status, answer.String())
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(answer.Bytes(), out)
}

// firstRun is the person's part in Home Assistant: make the account on its first-run page, then a long-lived token
// for HEMB. It uses the API that page uses.
func (m *machine) firstRun(t *testing.T) {
	t.Helper()
	client := m.cfg.HA.URL + "/"
	var made struct {
		AuthCode string `json:"auth_code"`
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	err := m.call("POST", "8123/api/onboarding/users", nil, map[string]string{"client_id": client, "name": "Test", "username": "test",
		"password": madeUp(), "language": "en"}, &made)
	if err == nil {
		err = m.call("POST", "8123/auth/token", nil, url.Values{"grant_type": {"authorization_code"}, "code": {made.AuthCode}, "client_id": {client}}, &tok)
	}
	if err != nil {
		t.Fatalf("Home Assistant's first run: %v", err)
	}
	signedIn := http.Header{"Authorization": {"Bearer " + tok.AccessToken}}
	for step, body := range map[string]any{"core_config": map[string]string{}, "analytics": map[string]string{},
		"integration": map[string]string{"client_id": client, "redirect_uri": client}} {
		if err := m.call("POST", "8123/api/onboarding/"+step, signedIn, body, nil); err != nil {
			t.Fatalf("Home Assistant's first run: %v", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ws, err := ha.New(m.cfg.HA.URL, tok.AccessToken).Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	var long string
	if err := ws.Call(ctx, "auth/long_lived_access_token", map[string]any{"client_name": "HEMB", "lifespan": 30}, &long); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.cfg.TokenPath(), []byte(long+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// running is every app container that's up, with when it started: the same after an apply that changed nothing.
func (m *machine) running(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, a := range m.now.apps {
		ids, err := exec.Command("docker", "ps", "-q", "--no-trunc", "--filter", "label=com.docker.compose.project=hemb-"+a.ID).Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range strings.Fields(string(ids)) {
			b, err := exec.Command("docker", "inspect", "-f", "{{.Name}} {{.State.StartedAt}}", id).Output()
			if err != nil {
				continue // a one-off container that ended meanwhile
			}
			name, started, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
			out[name] = id[:12] + " started " + started
		}
	}
	return out
}

// secrets is every password and key HEMB keeps for the home.
func (m *machine) secrets(t *testing.T) map[string]string {
	t.Helper()
	files, _ := filepath.Glob(m.cfg.SecretPath("*", "*"))
	out := map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(f)] = string(b)
	}
	return out
}

// sameSecrets fails when one of the secrets from before is gone or different. It never prints them.
func (m *machine) sameSecrets(t *testing.T, before map[string]string) {
	t.Helper()
	now := m.secrets(t)
	for name, v := range before {
		if now[name] != v {
			t.Errorf("the secret %s was replaced", name)
		}
	}
}

// down takes an app's containers away without HEMB (docker compose down).
func (m *machine) down(t *testing.T, id string) {
	t.Helper()
	if out, err := exec.Command("docker", "compose", "-p", "hemb-"+id, "down", "-v", "-t", "10").CombinedOutput(); err != nil {
		t.Errorf("taking %s down: %v\n%s", id, err, out)
	}
}

// loseData is a dead disk or a rebuilt server, for one app: its containers and everything it kept in data_dir are
// gone, while HEMB's config, secrets and records are still there.
func (m *machine) loseData(t *testing.T, id string) {
	t.Helper()
	ids, err := exec.Command("docker", "ps", "-aq", "--filter", "label=com.docker.compose.project=hemb-"+id).Output()
	if err != nil || len(ids) == 0 {
		t.Fatalf("no containers for %s (%v)", id, err)
	}
	args := append([]string{"inspect", "-f", "{{range .Mounts}}{{println .Source}}{{end}}"}, strings.Fields(string(ids))...)
	mounts, err := exec.Command("docker", args...).Output()
	if err != nil {
		t.Fatal(err)
	}
	m.down(t, id)
	for _, src := range strings.Fields(string(mounts)) {
		if strings.HasPrefix(src, m.cfg.DataDir+"/") {
			if err := os.RemoveAll(src); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// restart ends every container the way a reboot does. HEMB_TEST_RESTART_DOCKER is the command that restarts the
// Docker service ("systemctl restart docker"), which also proves the restart policies; without it, each container
// is restarted by itself.
func (m *machine) restart(t *testing.T) {
	t.Helper()
	if cmd := strings.Fields(os.Getenv("HEMB_TEST_RESTART_DOCKER")); len(cmd) > 0 {
		if out, err := exec.Command(cmd[0], cmd[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(cmd, " "), err, out)
		}
		for end := time.Now().Add(2 * time.Minute); exec.Command("docker", "info").Run() != nil; time.Sleep(time.Second) {
			if time.Now().After(end) {
				t.Fatal("Docker didn't come back")
			}
		}
		return
	}
	for name := range m.running(t) {
		if out, err := exec.Command("docker", "restart", "-t", "10", strings.TrimPrefix(name, "/")).CombinedOutput(); err != nil {
			t.Fatalf("restarting %s: %v\n%s", name, err, out)
		}
	}
}

// logs prints how often Docker restarted each app's containers and the end of their logs, for a failed run nobody
// was watching. Jellyfin alone writes some 270 lines when it starts, so fewer would hide why it started again.
func (m *machine) logs(t *testing.T) {
	t.Helper()
	for _, a := range m.all.apps {
		out, err := exec.Command("docker", "compose", "-p", "hemb-"+a.ID, "logs", "--no-color", "--timestamps", "--tail", "400").CombinedOutput()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			continue
		}
		ids, _ := exec.Command("docker", "ps", "-aq", "--filter", "label=com.docker.compose.project=hemb-"+a.ID).Output()
		for _, id := range strings.Fields(string(ids)) {
			state, _ := exec.Command("docker", "inspect", "-f", "{{.Name}} {{.State.Status}}, started {{.State.StartedAt}}, restarts {{.RestartCount}}, last exit {{.State.ExitCode}} at {{.State.FinishedAt}}", id).Output()
			t.Logf("%s", strings.TrimSpace(string(state)))
		}
		t.Logf("--- %s's log\n%s", a.ID, out)
	}
}

// putBack adds a removed app again (hemb add, Enter on every question), on the port it had.
func (m *machine) putBack(t *testing.T, a config.Instance) {
	t.Helper()
	if out, err := m.run(t, "add", a.ID); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(a.Ports) == 0 {
		return
	}
	cfg, err := config.Load(m.conf)
	if err != nil {
		t.Fatal(err)
	}
	for i := range cfg.Components {
		if cfg.Components[i].ID == a.ID {
			cfg.Components[i].Ports = a.Ports
		}
	}
	if err := cfg.Save(m.conf); err != nil {
		t.Fatal(err)
	}
}
