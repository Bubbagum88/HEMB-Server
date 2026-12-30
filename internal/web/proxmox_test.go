package web

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

const pmToken = "hemb@pve!hemb"
const pmSecret = "00000000-0000-0000-0000-000000000000" // placeholder, not a real secret

// fakeProxmox serves the planner's two-node fixture (a token that may only read) over TLS, like Proxmox.
func fakeProxmox(t *testing.T) (url, fingerprint string) {
	t.Helper()
	return fakeProxmoxWith(t, nil, nil)
}

// fakeProxmoxWith also answers extra paths and records every write ("METHOD path form") in writes.
func fakeProxmoxWith(t *testing.T, extra map[string]string, writes *[]string) (url, fingerprint string) {
	t.Helper()
	b, err := os.ReadFile("../proxmox/testdata/two-node.json")
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(b, &data); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PVEAPIToken="+pmToken+"="+pmSecret {
			http.Error(w, "authentication failure", http.StatusUnauthorized)
			return
		}
		p := strings.TrimPrefix(r.URL.RequestURI(), "/api2/json")
		if r.Method != http.MethodGet && writes != nil {
			_ = r.ParseForm()
			*writes = append(*writes, r.Method+" "+p+" "+r.PostForm.Encode())
			_, _ = w.Write([]byte(`{"data":null}`))
			return
		}
		if e, ok := extra[p]; ok {
			_, _ = w.Write([]byte(`{"data":` + e + `}`))
			return
		}
		d, ok := data[p]
		if !ok {
			http.Error(w, "no such path", http.StatusNotImplemented)
			return
		}
		_, _ = w.Write([]byte(`{"data":` + string(d) + `}`))
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.URL, proxmox.Fingerprint(srv.Certificate().Raw)
}

func TestWizardProxmox(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	url, fp := fakeProxmox(t)
	post := func(path, body string) *httptest.ResponseRecorder {
		return do(h, "POST", path, "127.0.0.1:1", jsonHdr, body)
	}

	// the certificate first, before any token is sent
	w := post("/api/setup/proxmox/check", `{"url":"`+url+`"}`)
	if m := decode(t, w); w.Code != http.StatusOK || m["fingerprint"] != fp || !strings.Contains(m["shown"].(string), ":") {
		t.Fatalf("check: %d %v", w.Code, m)
	}

	// a wrong secret is refused; the right one is kept beside the config, never sent back
	pm := func(secret, extra string) string {
		return `{"use":true,"url":"` + url + `","token_id":"` + pmToken + `","fingerprint":"` + fp + `","secret":"` + secret + `"` + extra + `}`
	}
	if w := post("/api/setup/proxmox/connect", pm("wrong", "")); w.Code != http.StatusBadGateway {
		t.Errorf("wrong secret: %d %s", w.Code, w.Body.String())
	}
	w = post("/api/setup/proxmox/connect", pm(pmSecret, `,"nodes":{"pve2":{"link_mbps":100}}`))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), pmSecret) {
		t.Fatalf("connect: %d %s", w.Code, w.Body.String())
	}
	facts := decode(t, w)
	if facts["cluster"] != "homelab" || len(facts["nodes"].([]any)) != 2 || facts["can_create"] != false {
		t.Errorf("facts: %v", facts)
	}
	if got := config.Default().WithPath(s.ConfigPath).ProxmoxSecret(); got != pmSecret {
		t.Errorf("secret not kept beside the config: %q", got)
	}

	// the plan, with the secret saved before (the page sends it only once)
	plan := func(extra string) map[string]any {
		t.Helper()
		w := post("/api/setup/proxmox/plan", `{"proxmox":`+pm("", extra)+`,"apps":["jellyfin","mosquitto-docker","no-such-app"]}`)
		if w.Code != http.StatusOK {
			t.Fatalf("plan: %d %s", w.Code, w.Body.String())
		}
		return decode(t, w)
	}
	p := plan("")
	guests := p["guests"].([]any)
	if len(guests) < 2 {
		t.Fatalf("want a media and a home guest: %v", guests)
	}
	var media map[string]any
	for _, g := range guests {
		if g := g.(map[string]any); strings.Contains(strings.Join(strs(g["apps"]), ","), "jellyfin") {
			media = g
		}
	}
	if media == nil || media["kind"] != "lxc" || len(strs(media["why"])) == 0 {
		t.Fatalf("media guest: %v", media)
	}
	name := media["name"].(string)

	// a change the person makes is kept and marked; skipping a guest takes it out of the plan
	other := "pve1"
	if media["node"] == "pve1" {
		other = "pve2"
	}
	p = plan(`,"guests":{"` + name + `":{"node":"` + other + `","cores":1}}`)
	for _, g := range p["guests"].([]any) {
		if g := g.(map[string]any); g["name"] == name && (g["node"] != other || g["cores"] != float64(1) || !strings.Contains(strings.Join(strs(g["chosen"]), ","), "node")) {
			t.Errorf("override not kept: %v", g)
		}
	}
	p = plan(`,"guests":{"` + name + `":{"skip":true}}`)
	if s := strs(p["skipped"]); len(s) != 1 || s[0] != name {
		t.Errorf("skipped: %v", p["skipped"])
	}

	// Install saves the answers (no secret in hemb.json) and goes to the cluster, not this machine
	body := `{"situation":"fresh","platform":"proxmox","apps":["jellyfin","mosquitto-docker"],"data_dir":"/srv/hemb","media_dir":"/srv/hemb/media","proxmox":` + pm("", "") + `}`
	if w := post("/api/setup/save", body); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	raw, _ := os.ReadFile(s.ConfigPath)
	if strings.Contains(string(raw), pmSecret) || !strings.Contains(string(raw), `"in_guests": true`) {
		t.Errorf("hemb.json: %s", raw)
	}
	cfg, err := config.Load(s.ConfigPath)
	if err != nil || !clusterMode(cfg) {
		t.Fatalf("not in cluster mode: %v", err)
	}
	if cfg.Home.Platform != "proxmox" {
		t.Errorf("platform: %+v", cfg.Home)
	}
	old := detectRunsOn
	detectRunsOn = func() string { return "lxc" }
	t.Cleanup(func() { detectRunsOn = old })
	info := decode(t, do(h, "GET", "/api/setup", "127.0.0.1:1", nil, ""))
	if info["runs_on"] != "lxc" {
		t.Errorf("runs_on: %v", info["runs_on"])
	}
	ans := info["answers"].(map[string]any)["proxmox"].(map[string]any)
	if ans["use"] != true || ans["secret_set"] != true || ans["secret"] != nil {
		t.Errorf("answers given back: %v", ans)
	}

	if info["answers"].(map[string]any)["platform"] != "proxmox" {
		t.Errorf("platform not given back: %v", info["answers"])
	}
	if w := post("/api/setup/save", strings.Replace(body, `"platform":"proxmox"`, `"platform":"mainframe"`, 1)); w.Code != http.StatusBadRequest {
		t.Errorf("unknown platform: %d", w.Code)
	}

	// the Storage step's shared library: saved for the guests, its login beside the config
	share := `,"shares":[{"source":"//192.0.2.231/usb","at":"/mnt/media","media":true,"smb_version":"2.0"}],"share_user":"isaac","share_pass":"share-pw-1"`
	withShare := strings.Replace(body, pm("", ""), pm("", share), 1)
	if w := post("/api/setup/save", withShare); w.Code != http.StatusOK {
		t.Fatalf("save with a share: %d %s", w.Code, w.Body.String())
	}
	raw, _ = os.ReadFile(s.ConfigPath)
	if strings.Contains(string(raw), "share-pw-1") || !strings.Contains(string(raw), `"smb_version": "2.0"`) {
		t.Errorf("hemb.json with a share: %s", raw)
	}
	cfg, _ = config.Load(s.ConfigPath)
	if u, _ := cfg.Secret(cfg.Proxmox.Shares[0].SecretName(), "username"); u != "isaac" {
		t.Errorf("share login not kept: %q", u)
	}
	info = decode(t, do(h, "GET", "/api/setup", "127.0.0.1:1", nil, ""))
	if a := info["answers"].(map[string]any)["proxmox"].(map[string]any); a["share_login_set"] != true || a["share_pass"] != nil {
		t.Errorf("share answers given back: %v", a)
	}

	// use without a confirmed certificate is refused
	if w := post("/api/setup/save", strings.Replace(body, fp, "", 1)); w.Code != http.StatusBadRequest {
		t.Errorf("no fingerprint: %d", w.Code)
	}

	// the token may only read (and the media guest doesn't fit): no guest is made, and the apps wait instead of installing on this machine
	made := false
	t.Cleanup(func(old func(*proxmox.Client, func(string, string)) (proxmox.Maker, error)) func() {
		return func() { newMaker = old }
	}(newMaker))
	newMaker = func(c *proxmox.Client, log func(guest, msg string)) (proxmox.Maker, error) {
		made = true
		return proxmox.Maker{Client: c, Log: log}, nil
	}
	var steps []ops.StepResult
	out := s.runCluster(context.Background(), func(sr ops.StepResult) { steps = append(steps, sr) })
	var failed, waits int
	for _, sr := range out {
		switch {
		case sr.Label == "make the guest" && sr.Outcome.Status == verbs.Failed:
			failed++
		case sr.Label == "install" && sr.Outcome.Status == verbs.Manual && strings.HasPrefix(sr.Outcome.Detail, "waits for its guest"):
			waits++
		case sr.Component == "jellyfin" || sr.Component == "mosquitto-docker":
			t.Errorf("an app ran on this machine: %+v", sr)
		}
	}
	if !made || failed < 2 || waits != 2 || len(steps) == 0 {
		t.Errorf("made %v, failed %d, waits %d:\n%+v", made, failed, waits, out)
	}
}

func strs(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

// "Make one for me" on the Smart home step: Home Assistant OS in a VM of its own, planned with the other guests.
func TestWizardMakesHomeAssistantOS(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	url, fp := fakeProxmox(t)
	pm := `{"use":true,"url":"` + url + `","token_id":"` + pmToken + `","fingerprint":"` + fp + `","secret":"` + pmSecret + `","guests":{"haos":{"kind":"vm","apps":["home-assistant"],"cores":3}}}`
	post := func(path, body string) *httptest.ResponseRecorder {
		return do(h, "POST", path, "127.0.0.1:1", jsonHdr, body)
	}
	save := func(proxmox, ha string) *httptest.ResponseRecorder {
		return post("/api/setup/save", `{"situation":"fresh","platform":"proxmox","apps":["jellyfin"],"data_dir":"/srv/hemb","media_dir":"/srv/hemb/media","ha":`+ha+proxmox+`}`)
	}

	w := post("/api/setup/proxmox/plan", `{"proxmox":`+pm+`,"apps":["jellyfin","home-assistant"]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("plan: %d %s", w.Code, w.Body.String())
	}
	found := false
	for _, g := range decode(t, w)["guests"].([]any) {
		if g := g.(map[string]any); g["name"] == "haos" {
			found = g["kind"] == "vm" && g["image"] == "Home Assistant OS" && g["ram_mb"] == float64(2048) && g["address"] != "192.0.2.56/24"
		}
	}
	if !found {
		t.Errorf("no Home Assistant OS in the plan: %s", w.Body.String())
	}

	if w := save("", `{"make":true}`); w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "connect to Proxmox") {
		t.Errorf("without a cluster: %d %s", w.Code, w.Body.String())
	}
	if w := save(`,"proxmox":`+pm, `{"make":true}`); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	cfg, err := config.Load(s.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	var ha config.Instance
	for _, in := range cfg.Components {
		if in.ID == "home-assistant" {
			ha = in
		}
	}
	if !ha.InstallsHere() || !cfg.HA.Later || !haosPlanned(cfg) || cfg.Proxmox.Guests["haos"].Cores != 3 {
		t.Errorf("saved: %+v %+v %+v", ha, cfg.HA, cfg.Proxmox.Guests)
	}
	if _, waiting := proxmox.Waiting(cfg); !strings.Contains(strings.Join(waiting, ","), "home-assistant") {
		t.Errorf("it would be installed on this machine: %v", waiting)
	}
	a := decode(t, do(h, "GET", "/api/setup", "127.0.0.1:1", nil, ""))["answers"].(map[string]any)["ha"].(map[string]any)
	if a["make"] != true || a["enabled"] != false {
		t.Errorf("answers given back: %v", a)
	}

	// once it runs, the page shows it as linked, and a second one is refused
	for i := range cfg.Components {
		if cfg.Components[i].ID == "home-assistant" {
			cfg.Components[i].Install, cfg.Components[i].Host = false, "192.0.2.53"
		}
	}
	cfg.HA.URL, cfg.HA.Later = "http://192.0.2.53:8123", false
	cfg.Machines = map[string]config.Machine{"192.0.2.53": {Platform: "haos", ProxmoxGuest: "haos"}}
	if err := cfg.Save(s.ConfigPath); err != nil {
		t.Fatal(err)
	}
	a = decode(t, do(h, "GET", "/api/setup", "127.0.0.1:1", nil, ""))["answers"].(map[string]any)["ha"].(map[string]any)
	if a["enabled"] != true || a["make"] == true || a["url"] != "http://192.0.2.53:8123" {
		t.Errorf("answers once it runs: %v", a)
	}
	if w := save(`,"proxmox":`+pm, `{"make":true}`); w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "linked to the Home Assistant at http://192.0.2.53:8123") {
		t.Errorf("a second one: %d %s", w.Code, w.Body.String())
	}
}

// The Backups step's nightly backup of the guests: saved without the backup server's password in hemb.json, and set
// up after the guests on Install.
func TestWizardGuestBackups(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	var writes []string
	url, fp := fakeProxmoxWith(t, map[string]string{
		"/cluster/resources": `[{"type":"node","node":"pve1","status":"online"},{"type":"storage","node":"pve1","storage":"nas","content":"backup","plugintype":"cifs","shared":1,"maxdisk":107374182400,"disk":0}]`,
		"/storage/nas":       `{"type":"cifs","content":"backup"}`, "/pools": `[]`, "/cluster/backup": `[]`}, &writes)
	post := func(path, body string) *httptest.ResponseRecorder {
		return do(h, "POST", path, "127.0.0.1:1", jsonHdr, body)
	}
	pm := func(extra string) string {
		return `{"use":true,"url":"` + url + `","token_id":"` + pmToken + `","fingerprint":"` + fp + `","secret":"` + pmSecret + `"` + extra + `}`
	}
	w := post("/api/setup/proxmox/connect", pm(""))
	if tg, ok := decode(t, w)["backup_targets"].([]any); !ok || len(tg) != 1 || tg[0].(map[string]any)["free_gb"] != float64(100) {
		t.Fatalf("connect: %d %s", w.Code, w.Body.String())
	}
	save := func(backup string) *httptest.ResponseRecorder {
		return post("/api/setup/save", `{"situation":"fresh","platform":"proxmox","apps":[],"data_dir":"/srv/hemb","media_dir":"/srv/hemb/media","proxmox":`+pm(backup)+`}`)
	}
	server := `,"backup_pass":"pbs-pw-1","backup":{"storage":"hemb-pbs","schedule":"03:30","keep_daily":7,"server":{"address":"192.0.2.60","datastore":"main","username":"hemb@pbs","fingerprint":"` + fp + `"}}`
	if w := save(strings.Replace(server, "hemb@pbs", "hemb", 1)); w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "hemb@pbs") {
		t.Errorf("a wrong user: %d %s", w.Code, w.Body.String())
	}
	if w := save(server); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	raw, _ := os.ReadFile(s.ConfigPath)
	cfg, err := config.Load(s.ConfigPath)
	if err != nil || strings.Contains(string(raw), "pbs-pw-1") || cfg.Proxmox.Backup.Since.IsZero() {
		t.Fatalf("%v\n%s", err, raw)
	}
	if p, _ := cfg.Secret(config.BackupServerSecret, "password"); p != "pbs-pw-1" {
		t.Errorf("password not kept: %q", p)
	}
	w = do(h, "GET", "/api/setup", "127.0.0.1:1", nil, "")
	if a := decode(t, w)["answers"].(map[string]any)["proxmox"].(map[string]any); a["backup_pass_set"] != true || strings.Contains(w.Body.String(), "pbs-pw-1") {
		t.Errorf("answers given back: %v", a)
	}

	if w := save(`,"backup":{"storage":"nas","schedule":"02:15","keep_daily":3}`); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	t.Cleanup(func(old func(*proxmox.Client, func(string, string)) (proxmox.Maker, error)) func() {
		return func() { newMaker = old }
	}(newMaker))
	newMaker = func(c *proxmox.Client, log func(guest, msg string)) (proxmox.Maker, error) {
		return proxmox.Maker{Client: c, Log: log}, nil
	}
	writes = nil
	out := s.runCluster(context.Background(), func(ops.StepResult) {})
	for _, sr := range out {
		if sr.Outcome.Status == verbs.Failed {
			t.Errorf("%+v", sr)
		}
	}
	if got := strings.Join(writes, "\n"); !strings.Contains(got, "POST /pools ") || !strings.Contains(got, "POST /cluster/backup ") || !strings.Contains(got, "schedule=02%3A15") {
		t.Errorf("writes:\n%s", got)
	}
}

// A stick picked on the Guests step: saved, handed to its guest on Install, and taken out again when it is unpicked.
func TestWizardUSB(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	var writes []string
	url, fp := fakeProxmoxWith(t, map[string]string{
		"/cluster/resources?type=vm":  `[{"vmid":202,"name":"haos","node":"pve1","type":"qemu","status":"running","tags":"hemb"}]`,
		"/cluster/resources":          `[{"vmid":202,"name":"haos","node":"pve1","type":"qemu","status":"running","tags":"hemb"}]`,
		"/nodes/pve1/qemu/202/config": `{}`, "/cluster/mapping/usb": `[]`}, &writes)
	save := func(usb string) *httptest.ResponseRecorder {
		return do(h, "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, `{"situation":"fresh","platform":"proxmox","apps":[],"data_dir":"/srv/hemb","media_dir":"/srv/hemb/media","proxmox":{"use":true,"url":"`+
			url+`","token_id":"`+pmToken+`","fingerprint":"`+fp+`","secret":"`+pmSecret+`","usb":`+usb+`}}`)
	}
	if w := save(`[{"node":"pve1","guest":"haos","id":"10c4:ea60","path":"/dev/sda"}]`); w.Code == http.StatusOK {
		t.Error("a drive passed as a stick is accepted")
	}
	if w := save(`[{"node":"pve1","guest":"haos","id":"10c4:ea60","name":"SkyConnect"}]`); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	t.Cleanup(func(old func(*proxmox.Client, func(string, string)) (proxmox.Maker, error)) func() {
		return func() { newMaker = old }
	}(newMaker))
	newMaker = func(c *proxmox.Client, log func(guest, msg string)) (proxmox.Maker, error) {
		return proxmox.Maker{Client: c, Log: log}, nil
	}
	writes = nil
	asked := false
	for _, sr := range s.runCluster(context.Background(), func(ops.StepResult) {}) {
		if sr.Outcome.Status == verbs.Failed {
			t.Errorf("%+v", sr)
		}
		asked = asked || sr.Outcome.Status == verbs.Manual && strings.Contains(sr.Outcome.Detail, "Settings > Devices & services")
	}
	if got := strings.Join(writes, "\n"); !asked || !strings.Contains(got, "/cluster/mapping/usb") || !strings.Contains(got, "usb0=mapping%3Dhemb-10c4-ea60") {
		t.Errorf("asked %v, writes:\n%s", asked, got)
	}
	if w := save(`[]`); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	if cfg, err := config.Load(s.ConfigPath); err != nil || len(cfg.Proxmox.USB) != 1 || !cfg.Proxmox.USB[0].Remove {
		t.Errorf("waiting to be taken out: %+v %v", cfg.Proxmox.USB, err)
	}
	s.runCluster(context.Background(), func(ops.StepResult) {})
	if cfg, err := config.Load(s.ConfigPath); err != nil || len(cfg.Proxmox.USB) != 0 {
		t.Errorf("%+v %v", cfg.Proxmox.USB, err)
	}
}

// Graphics ticked on the Guests step become the apps' gpu option, and come back as ticked.
func TestWizardGraphics(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	var writes []string
	url, fp := fakeProxmoxWith(t, nil, &writes)
	gpu := func(extra string) string {
		t.Helper()
		w := do(h, "POST", "/api/setup/save", "127.0.0.1:1", jsonHdr, `{"situation":"fresh","platform":"proxmox","apps":["jellyfin","mealie"],"data_dir":"/srv/hemb","media_dir":"/srv/hemb/media","proxmox":{"use":true,"url":"`+
			url+`","token_id":"`+pmToken+`","fingerprint":"`+fp+`","secret":"`+pmSecret+`"`+extra+`}}`)
		if w.Code != http.StatusOK {
			t.Fatalf("save: %d %s", w.Code, w.Body.String())
		}
		cfg, err := config.Load(s.ConfigPath)
		if err != nil {
			t.Fatal(err)
		}
		out := ""
		for _, in := range cfg.Components {
			if in.Vars["gpu"] != "" {
				out += in.ID + "=" + in.Vars["gpu"]
			}
		}
		return out
	}
	if g := gpu(`,"graphics":["jellyfin","mealie"]`); g != "jellyfin=intel-amd" {
		t.Errorf("on: %q", g)
	}
	a := decode(t, do(h, "GET", "/api/setup", "127.0.0.1:1", nil, ""))["answers"].(map[string]any)["proxmox"].(map[string]any)
	if g, _ := a["graphics"].([]any); len(g) != 1 || g[0] != "jellyfin" {
		t.Errorf("given back: %v", a["graphics"])
	}
	if g := gpu(``); g != "jellyfin=intel-amd" {
		t.Errorf("not asked, so as it was: %q", g)
	}
	if g := gpu(`,"graphics":[]`); g != "" {
		t.Errorf("off: %q", g)
	}
}
