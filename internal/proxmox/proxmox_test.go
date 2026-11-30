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
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

const testToken = "hemb@pve!hemb"
const testSecret = "00000000-0000-0000-0000-000000000000" // placeholder, not a real secret

// fake serves a fixture (API path, with query, -> data) the way Proxmox does, and checks the token header.
func fake(t *testing.T, fixture string) (*httptest.Server, *Client) {
	t.Helper()
	b, err := os.ReadFile("testdata/" + fixture)
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(b, &data); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PVEAPIToken="+testToken+"="+testSecret {
			http.Error(w, "authentication failure", http.StatusUnauthorized)
			return
		}
		p := strings.TrimPrefix(r.URL.RequestURI(), "/api2/json")
		d, ok := data[p]
		if !ok {
			http.Error(w, "no such path", http.StatusNotImplemented)
			return
		}
		_, _ = w.Write([]byte(`{"data":` + string(d) + `}`))
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the wrong-certificate test makes handshakes fail on purpose
	srv.StartTLS()
	t.Cleanup(srv.Close)
	fp := Fingerprint(srv.Certificate().Raw)
	return srv, &Client{BaseURL: srv.URL, TokenID: testToken, Secret: testSecret, Fingerprint: fp}
}

func yes() *bool { t := true; return &t }
func no() *bool  { f := false; return &f }

func TestReadTwoNodeCluster(t *testing.T) {
	_, c := fake(t, "two-node.json")
	f, err := Read(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if f.Version != "9.3.1" || f.Cluster != "homelab" || !f.Quorate || len(f.Nodes) != 2 || f.CanCreate {
		t.Fatalf("facts: %+v", f)
	}
	p1, _ := f.Node("pve1")
	p2, _ := f.Node("pve2")
	if p1.Votes != 2 || p2.Votes != 1 || !p1.Local || p1.IP != "192.0.2.50" {
		t.Errorf("votes/ip: %+v %+v", p1, p2)
	}
	if p1.CPU.Threads != 2 || !p1.CPU.HVM || p1.CPU.Flags["sse4_2"] || p2.CPU.Threads != 4 || p2.CPU.Flags["aes"] {
		t.Errorf("cpu: %+v / %+v", p1.CPU.Threads, p2.CPU.Threads)
	}
	if p1.MemMB != 1996 || p1.FreeMB() != 460 {
		t.Errorf("memory: %d MB, %d free", p1.MemMB, p1.FreeMB())
	}
	if len(p2.Storage) != 2 || !p2.Storage[1].Content["images"] || p2.Storage[1].FreeGB != 569 {
		t.Errorf("storage: %+v", p2.Storage)
	}
	if len(p2.Bridges) != 1 || p2.Bridges[0].Name != "vmbr0" || p2.Bridges[0].Ports != "enp5s0" {
		t.Errorf("bridges: %+v", p2.Bridges)
	}
}

func TestRulesTwoNodeCluster(t *testing.T) {
	_, c := fake(t, "two-node.json")
	f, err := Read(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	// before any answers: the API can't tell link speed or battery, so the rules ask
	r := Apply(f, nil)
	if r.CPUType != "kvm64" || !strings.Contains(r.CPUWhy, "pve1 (no POPCNT, SSE4.1, SSE4.2)") {
		t.Errorf("cpu type %q: %s", r.CPUType, r.CPUWhy)
	}
	if got := rules(r, Ask); got != "pve1:link-speed pve1:battery pve2:link-speed pve2:battery" {
		t.Errorf("questions: %s", got)
	}
	if got := rules(r, Warn); got != ":two-nodes pve1:no-x86-v2 pve1:low-ram" {
		t.Errorf("warnings: %s", got)
	}
	n1, n2 := r.Nodes[0], r.Nodes[1]
	if n1.CPUType != "kvm64" || n1.X86V2 || n2.CPUType != "x86-64-v2" || !n2.X86V2 || !n2.VMs {
		t.Errorf("node cpu: %+v %+v", n1, n2)
	}
	if strings.Join(n2.Disks, ",") != "local-lvm" || strings.Join(n2.Templates, ",") != "local" || strings.Join(n2.Bridges, ",") != "vmbr0" {
		t.Errorf("node places: %+v", n2)
	}

	// with the answers: no more questions, the slow link and missing battery become warnings
	r = Apply(f, map[string]config.ProxmoxNode{
		"pve1": {LinkMbps: 1000, Battery: yes(), Role: "main"},
		"pve2": {LinkMbps: 100, Battery: no()},
	})
	if got := rules(r, Ask); got != "" {
		t.Errorf("still asking: %s", got)
	}
	if got := rules(r, Warn); got != ":two-nodes pve1:no-x86-v2 pve1:low-ram pve2:slow-link pve2:no-battery" {
		t.Errorf("warnings: %s", got)
	}
}

func TestRulesSingleHost(t *testing.T) {
	_, c := fake(t, "single-modern.json")
	f, err := Read(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if f.Cluster != "" || !f.Quorate || !f.CanCreate || len(f.Guests) != 2 || strings.Join(f.Guests[0].Tags, ",") != "hemb,ha" {
		t.Fatalf("facts: %+v", f)
	}
	if n, _ := f.Node("box"); len(n.Storage) != 2 { // the disabled NFS storage is left out
		t.Errorf("storage: %+v", n.Storage)
	}
	r := Apply(f, map[string]config.ProxmoxNode{"box": {LinkMbps: 2500, Battery: yes()}, "old": {Role: "spare"}})
	if r.CPUType != "x86-64-v3" || r.CPUWhy != "the newest type this processor can run" {
		t.Errorf("cpu type %q: %s", r.CPUType, r.CPUWhy)
	}
	if got := rules(r, Warn) + "|" + rules(r, Block) + "|" + rules(r, Ask); got != "old:unknown-node||" {
		t.Errorf("findings: %s", got)
	}
}

func TestRulesNoVTAndOffline(t *testing.T) {
	f := Facts{Cluster: "c", Quorate: false, Nodes: []Node{ // a cluster of three, two away
		{Name: "a", Online: true, MemMB: 2048, UsedMB: 1500, CPU: CPU{Threads: 4, Flags: flags("ssse3 cx16 sse4_1 sse4_2 popcnt lahf_lm")},
			Storage: []Storage{{ID: "local", Active: true, Content: map[string]bool{"rootdir": true}}}},
		{Name: "b", Online: false, Error: "offline"},
		{Name: "c", Online: false},
	}}
	r := Apply(f, map[string]config.ProxmoxNode{"a": {LinkMbps: 1000, Battery: yes()}})
	if got := rules(r, Block); got != ":no-quorum a:no-vt a:no-bridge b:unusable c:unusable" {
		t.Errorf("blocks: %s", got)
	}
	if got := rules(r, Warn); got != "a:low-ram a:no-template-storage" {
		t.Errorf("warnings: %s", got)
	}
	if r.CPUType != "x86-64-v2" || r.Nodes[0].VMs || r.Nodes[1].Usable || !strings.Contains(r.Findings[len(r.Findings)-1].Text, "couldn't be read") {
		t.Errorf("rules: %+v", r)
	}
}

func TestCPUType(t *testing.T) {
	v2 := "cx16 lahf_lm popcnt sse4_1 sse4_2 ssse3"
	v3 := v2 + " aes avx avx2 bmi1 bmi2 f16c fma movbe xsave abm"
	for flagList, want := range map[string]string{
		"sse sse2":       "kvm64",
		v2:               "x86-64-v2",
		v2 + " aes":      "x86-64-v2-AES",
		v2 + " avx avx2": "x86-64-v2", // AVX2 without AES: v3 builds on v2-AES
		v3:               "x86-64-v3",
		v3 + " avx512f":  "x86-64-v3",
		v3 + " avx512f avx512bw avx512cd avx512dq avx512vl": "x86-64-v4",
	} {
		if got, _ := CPUType(CPU{Flags: flags(flagList)}); got != want {
			t.Errorf("%s: got %s, want %s", flagList, got, want)
		}
	}
	old := CPU{Flags: flags("sse2 ssse3 cx16 lahf_lm")}
	if CPUTypeOK(old, "x86-64-v2-AES") || !CPUTypeOK(old, "kvm64") || !CPUTypeOK(old, "host") {
		t.Error("CPUTypeOK")
	}
}

func TestWrongTokenAndCertificate(t *testing.T) {
	srv, c := fake(t, "two-node.json")
	c.Secret = "wrong"
	var e *APIError
	if err := c.Get(context.Background(), "/version", nil); !errors.As(err, &e) || e.Status != 401 || !strings.Contains(err.Error(), "refused the token") {
		t.Errorf("wrong token: %v", err)
	}
	other := &Client{BaseURL: srv.URL, TokenID: testToken, Secret: testSecret,
		Fingerprint: "sha256:" + strings.Repeat("ab", 32)}
	if err := other.Get(context.Background(), "/version", nil); err == nil || !strings.Contains(err.Error(), "certificate changed") {
		t.Errorf("wrong certificate: %v", err)
	}
	fp, err := PeerFingerprint(context.Background(), srv.URL)
	if err != nil || fp != c.Fingerprint {
		t.Errorf("peer fingerprint %s, %v", fp, err)
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.50":                     "https://192.168.1.50:8006",
		"pve1.lan:8006":                    "https://pve1.lan:8006",
		"https://pve1.lan:8006/api2/json/": "https://pve1.lan:8006",
		"https://[2001:db8::1]":            "https://[2001:db8::1]:8006",
	} {
		if got, err := NormalizeURL(in); err != nil || got != want {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
	if _, err := NormalizeURL("http://pve1"); err == nil {
		t.Error("http accepted")
	}
	hex := strings.Repeat("ab", 32)
	colon := FormatFingerprint("sha256:" + hex)
	if got, err := NormalizeFingerprint(colon); err != nil || got != "sha256:"+hex {
		t.Errorf("fingerprint: %s %v", got, err)
	}
	if _, err := NormalizeFingerprint("AB:CD"); err == nil {
		t.Error("short fingerprint accepted")
	}
}

func flags(s string) map[string]bool {
	m := map[string]bool{}
	for _, f := range strings.Fields(s) {
		m[f] = true
	}
	return m
}

// rules lists the findings of one level as node:rule, in order.
func rules(r Rules, l Level) string {
	var s []string
	for _, f := range r.Findings {
		if f.Level == l {
			s = append(s, f.Node+":"+f.Rule)
		}
	}
	return strings.Join(s, " ")
}
