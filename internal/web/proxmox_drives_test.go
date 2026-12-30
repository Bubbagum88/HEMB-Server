package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/proxmox"
)

type fakeDrivesAgent struct {
	drives []agent.Drive
	smb    agent.SMBState
	usb    []agent.USBDevice
	gpus   []agent.GPU
}

func (f fakeDrivesAgent) Drives(context.Context) ([]agent.Drive, error) { return f.drives, nil }
func (f fakeDrivesAgent) MountDrive(context.Context, agent.MountRequest) (string, error) {
	return "", nil
}
func (f fakeDrivesAgent) USB(context.Context) ([]agent.USBDevice, error) { return f.usb, nil }
func (f fakeDrivesAgent) GPUs(context.Context) ([]agent.GPU, error)      { return f.gpus, nil }
func (f fakeDrivesAgent) LXCDevice(context.Context, agent.LXCDeviceRequest) (string, error) {
	return "", nil
}
func (f fakeDrivesAgent) SetBackupJob(context.Context, agent.BackupJob) (string, error) {
	return "", nil
}

func (f fakeDrivesAgent) LXCMount(context.Context, agent.LXCMountRequest) (string, error) {
	return "", nil
}

func (f fakeDrivesAgent) SMB(context.Context) (agent.SMBState, error) { return f.smb, nil }
func (f fakeDrivesAgent) ShareFolder(context.Context, agent.SMBShareRequest) (string, error) {
	return "", nil
}

func TestWizardNodeDrives(t *testing.T) {
	s := testServer(t)
	h := s.Handler()
	post := func(path, body string) *httptest.ResponseRecorder {
		return do(h, "POST", path, "127.0.0.1:1", jsonHdr, body)
	}

	// the command that lets HEMB into the nodes once
	w := post("/api/setup/proxmox/node-key", `{}`)
	var key struct{ Command string }
	_ = json.Unmarshal(w.Body.Bytes(), &key)
	if w.Code != http.StatusOK || !strings.HasPrefix(key.Command, "echo 'ssh-ed25519 ") || !strings.HasSuffix(key.Command, "' >> /root/.ssh/authorized_keys") {
		t.Fatalf("node key: %d %s", w.Code, w.Body.String())
	}

	// pve1's agent was paired during the wizard (kept aside until Install); pve2 has none
	na := map[string]config.Machine{"192.0.2.50": {Name: "Proxmox node pve1", Platform: "proxmox", ProxmoxNode: "pve1",
		Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:00"}}}
	b, _ := json.Marshal(na)
	if err := atomicfile.Write(s.nodeAgentsFile(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	old := agentFor
	t.Cleanup(func() { agentFor = old })
	agentFor = func(_ config.Config, host string) (proxmox.NodeAgent, error) {
		if host != "192.0.2.50" {
			t.Errorf("agent %s", host)
		}
		return fakeDrivesAgent{drives: []agent.Drive{{Path: "/dev/sdb1", FSType: "exfat", Label: "MEDIA", UUID: "6A3F-1B2C", SizeBytes: 1 << 40, MountPoint: "/mnt/media"}},
			smb:  agent.SMBState{Installed: true, Shares: []agent.SMBShare{{Name: "media", Path: "/mnt/media", ValidUsers: "media"}}, Users: []string{"media"}},
			gpus: []agent.GPU{{Path: "/dev/dri/renderD128", Driver: "i915"}},
			usb:  []agent.USBDevice{{ID: "10c4:ea60", Name: "SkyConnect", Port: "1-1", Path: "/dev/serial/by-id/usb-Sky-if00"}}}, nil
	}
	w = post("/api/setup/proxmox/drives", `{"nodes":["pve2","pve1"]}`)
	var got []pmNodeDrives
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if w.Code != http.StatusOK || len(got) != 2 || got[0].Node != "pve1" || !got[0].Agent || len(got[0].Drives) != 1 || got[1].Agent || len(got[1].Drives) != 0 {
		t.Fatalf("drives: %d %s", w.Code, w.Body.String())
	}
	if g := got[0].GPUs; len(g) != 1 || g[0].Driver != "i915" || got[1].GPUs != nil {
		t.Errorf("graphics: %+v", got)
	}
	if u := got[0].USB; len(u) != 1 || u[0] != (config.ProxmoxUSB{Node: "pve1", ID: "10c4:ea60", Name: "SkyConnect", Path: "/dev/serial/by-id/usb-Sky-if00"}) {
		t.Errorf("sticks: %+v", u)
	}
	// the share made by hand on pve1 is shown, so the page keeps it
	if got[0].SMB == nil || len(got[0].SMB.Shares) != 1 || got[0].SMB.Shares[0].Path != "/mnt/media" || got[0].Addr != "192.0.2.50" {
		t.Errorf("smb: %s", w.Body.String())
	}

	// Install saves the chosen drive and the node's agent with the answers
	url, fp := fakeProxmox(t)
	pm := `{"use":true,"url":"` + url + `","token_id":"` + pmToken + `","fingerprint":"` + fp + `","secret":"` + pmSecret +
		`","drives":[{"node":"pve1","uuid":"6A3F-1B2C","label":"MEDIA","fstype":"exfat","at":"/mnt/media","media":true,"share":"media","share_user":"family"}],"drive_share_pass":"pw-9012"}`
	body := `{"situation":"fresh","platform":"proxmox","apps":["jellyfin"],"data_dir":"/srv/hemb","media_dir":"/srv/hemb/media","proxmox":` + pm + `}`
	if w := post("/api/setup/save", body); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	cfg, err := config.Load(s.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Proxmox.Drives) != 1 || cfg.Proxmox.Drives[0].NodePath() != "/mnt/hemb/media" || proxmox.NodeHost(cfg, "pve1") != "192.0.2.50" {
		t.Errorf("saved: %+v %+v", cfg.Proxmox.Drives, cfg.Machines)
	}
	raw, _ := os.ReadFile(s.ConfigPath)
	if strings.Contains(string(raw), pmSecret) || strings.Contains(string(raw), "pw-9012") {
		t.Error("a secret is in hemb.json")
	}
	if p, _ := cfg.Secret(cfg.Proxmox.Drives[0].ShareSecret(), "password"); p != "pw-9012" {
		t.Errorf("the share's password isn't kept beside the config: %q", p)
	}
	info := decode(t, do(h, "GET", "/api/setup", "127.0.0.1:1", nil, ""))
	if a := info["answers"].(map[string]any)["proxmox"].(map[string]any); a["drive_share_set"] != true || a["drive_share_pass"] != nil {
		t.Errorf("answers given back: %v", a)
	}
}

func TestSelfSize(t *testing.T) {
	s := testServer(t)
	s.Sys.Hostname = "hemb"
	h := s.Handler()
	var writes []string
	url, fp := fakeProxmoxWith(t, map[string]string{"/cluster/resources?type=vm": `[{"vmid":200,"name":"hemb","node":"pve1","type":"lxc","status":"running","maxmem":2147483648},{"vmid":201,"name":"other","node":"pve2","type":"lxc","status":"running","maxmem":1073741824}]`}, &writes)
	pm := `{"use":true,"url":"` + url + `","token_id":"` + pmToken + `","fingerprint":"` + fp + `","secret":"` + pmSecret + `"}`
	w := do(h, "POST", "/api/setup/proxmox/connect", "127.0.0.1:1", jsonHdr, pm)
	m := decode(t, w)
	self, _ := m["self"].(map[string]any)
	if self == nil || self["id"] != float64(200) || self["mem_mb"] != float64(2048) || self["suggest_mb"] != float64(512) {
		t.Fatalf("self: %v", m["self"])
	}
	if len(writes) != 0 {
		t.Errorf("connect changed something: %v", writes)
	}
	w = do(h, "POST", "/api/setup/proxmox/self-size", "127.0.0.1:1", jsonHdr, `{"proxmox":`+pm+`,"mb":512}`)
	if w.Code != http.StatusOK || len(writes) != 1 || writes[0] != "PUT /nodes/pve1/lxc/200/config memory=512" {
		t.Errorf("self-size: %d %s %v", w.Code, w.Body.String(), writes)
	}
	if w := do(h, "POST", "/api/setup/proxmox/self-size", "127.0.0.1:1", jsonHdr, `{"proxmox":`+pm+`,"mb":16}`); w.Code != http.StatusBadRequest {
		t.Errorf("16 MB: %d", w.Code)
	}
}
