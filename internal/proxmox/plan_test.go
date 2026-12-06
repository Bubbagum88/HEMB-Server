package proxmox

import (
	"context"
	"net/netip"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

// apps like the catalog's: a media server with a big transcode peak, a downloader, the MQTT broker (important),
// a speech engine that needs x86-64-v2.
var testApps = []App{
	{ID: "jellyfin", Category: "media", Req: catalog.Requires{RAMMB: 450, RAMPeakMB: 2000, DiskMB: 300, CPU: "burst", GPU: "recommended"}},
	{ID: "sonarr", Category: "downloads", Req: catalog.Requires{RAMMB: 200, RAMPeakMB: 400, DiskMB: 100, CPU: "light", GPU: "none"}},
	{ID: "mosquitto", Category: "home", Req: catalog.Requires{RAMMB: 20, RAMPeakMB: 40, DiskMB: 10, CPU: "idle", GPU: "none"}, Guest: &catalog.Guest{Important: true}},
	{ID: "whisper", Category: "voice", Req: catalog.Requires{RAMMB: 400, RAMPeakMB: 600, DiskMB: 500, CPU: "heavy", GPU: "optional", X86V2: true}},
}

func twoNode(t *testing.T) Facts {
	t.Helper()
	_, c := fake(t, "two-node.json")
	f, err := Read(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

var twoNodeAnswers = map[string]config.ProxmoxNode{
	"pve1": {LinkMbps: 1000, Battery: yes()},
	"pve2": {LinkMbps: 100, Battery: no(), AddressPool: "192.0.2.56-192.0.2.63"},
}

func TestPlanTwoNode(t *testing.T) {
	f := twoNode(t)
	p := MakePlan(Input{Facts: f, Answers: twoNodeAnswers, Apps: testApps})
	// pve1 has the battery and the votes but only ~200 MB free (HEMB's own container is there), so everything goes
	// to pve2. The media guest doesn't fit there at the size it would like, so it gets its apps' everyday size and
	// what is left (with a warning); the voice guest can't be shrunk below what it needs, and the plan says so
	// instead of overfilling a node
	if got := guestLine(p); got != "hemb-home:lxc@pve2 hemb-media:lxc@pve2 hemb-voice:lxc@" {
		t.Fatalf("guests: %s\n%s", got, dump(p))
	}
	home, _ := p.Guest("hemb-home")
	if !hasText(home.Why, "not pve1: it has 204 MB free, not 512") || !hasProblem(home, Warn, "stops on every power cut (no better node had room)") {
		t.Errorf("home:\n%s", dump(p))
	}
	media, _ := p.Guest("hemb-media")
	if media.Blocked() || media.RAMMB != 1792 || !hasProblem(media, Warn, "it gets 1792 MB instead of the 2304 MB it would like") {
		t.Errorf("media:\n%s", dump(p))
	}
	if voice, _ := p.Guest("hemb-voice"); !voice.Blocked() || !hasProblem(voice, Block, "not pve2: it has 716 MB free, not 1024") {
		t.Errorf("voice:\n%s", dump(p))
	}
	// a size the person chose is kept, never shrunk
	p = MakePlan(Input{Facts: f, Answers: twoNodeAnswers, Apps: testApps, Overrides: map[string]config.ProxmoxGuest{"hemb-media": {RAMMB: 2304}}})
	if media, _ := p.Guest("hemb-media"); media.RAMMB != 2304 || !media.Blocked() {
		t.Errorf("chosen size:\n%s", dump(p))
	}

	// the same cluster after pve2's RAM upgrade to 8 GB: everything fits
	f.Nodes[1].MemMB = 7900
	p = MakePlan(Input{Facts: f, Answers: twoNodeAnswers, Apps: testApps})
	if got := guestLine(p); got != "hemb-home:lxc@pve2 hemb-media:lxc@pve2 hemb-voice:lxc@pve2" {
		t.Fatalf("guests after the upgrade: %s\n%s", got, dump(p))
	}
	home, _ = p.Guest("hemb-home")
	media, _ = p.Guest("hemb-media")
	if media.RAMMB != 2304 || media.Cores != 4 || media.Storage != "local-lvm" || media.Templates != "local" ||
		media.Bridge != "vmbr0" || media.Gateway != "192.0.2.254" || strings.Join(media.Features, ",") != "nesting=1,keyctl=1" {
		t.Errorf("media settings: %+v", media)
	}
	if !hasProblem(media, Warn, "its network is 100 Mb/s") || !hasProblem(media, Info, "jellyfin works better with graphics") {
		t.Errorf("media problems: %+v", media.Problems)
	}
	// addresses come from the pool, one each, in placing order (important first, then the biggest)
	voice, _ := p.Guest("hemb-voice")
	if home.Address != "192.0.2.56/24" || media.Address != "192.0.2.57/24" || voice.Address != "192.0.2.58/24" {
		t.Errorf("addresses: %s %s %s", home.Address, media.Address, voice.Address)
	}
}

// Tight packing keeps the apps' everyday memory in RAM and their peaks in swap, with a smaller base and host
// margin: on the same cluster as TestPlanTwoNode the voice guest now fits, and the media guest isn't shrunk.
func TestPlanTightPacking(t *testing.T) {
	f := twoNode(t)
	p := MakePlan(Input{Facts: f, Answers: twoNodeAnswers, Apps: testApps, Packing: "tight"})
	for _, g := range p.Guests {
		if g.Blocked() {
			t.Errorf("%s blocked: %s", g.Name, dump(p))
		}
		if g.Name == "hemb-voice" {
			// voice never waits on swap: its peak stays in RAM (whisper 400 + 200 peak + 160, rounded to 64)
			if g.SwapMB != 0 || g.RAMMB != 768 || !hasText(g.Why, "no swap: whisper") {
				t.Errorf("%s: swap %d ram %d why %v", g.Name, g.SwapMB, g.RAMMB, g.Why)
			}
			continue
		}
		if g.SwapMB != tightSwap || g.RAMMB%tightRoundMB != 0 || !hasText(g.Why, "tight packing") {
			t.Errorf("%s: swap %d ram %d why %v", g.Name, g.SwapMB, g.RAMMB, g.Why)
		}
	}
	media, _ := p.Guest("hemb-media")
	if media.RAMMB != 832 { // jellyfin 450 + sonarr 200 + 160, rounded to 64
		t.Errorf("media RAM %d: %s", media.RAMMB, dump(p))
	}
}

// A guest that already runs is in its node's used memory; planning it again must not count it twice.
func TestPlanExistingGuestNotCountedTwice(t *testing.T) {
	f := twoNode(t)
	apps := testApps[2:3] // mosquitto: hemb-home, 512 MB
	f.Nodes[0].UsedMB = f.Nodes[0].MemMB - 300
	f.Nodes[1].UsedMB = f.Nodes[1].MemMB - 300
	if g, _ := MakePlan(Input{Facts: f, Answers: twoNodeAnswers, Apps: apps}).Guest("hemb-home"); !g.Blocked() {
		t.Fatalf("with 44 MB free nowhere should take it: %+v", g)
	}
	f.Guests = append(f.Guests, Guest{ID: 101, Name: "hemb-home", Node: "pve2", Kind: "lxc", Status: "running", Tags: []string{"hemb"}, MemMB: 512, UsedMB: 500})
	if g, _ := MakePlan(Input{Facts: f, Answers: twoNodeAnswers, Apps: apps}).Guest("hemb-home"); g.Blocked() || g.Node != "pve2" {
		t.Errorf("it runs on pve2 already, using 500 of the used memory: %+v %+v", g, g.Problems)
	}
}

func TestPlanChoicesAreChecked(t *testing.T) {
	f := twoNode(t)
	// a VM on pve1 for voice: whisper needs x86-64-v2 and pve1 hasn't the RAM, so it is refused with reasons
	p := MakePlan(Input{Facts: f, Answers: twoNodeAnswers, Apps: testApps, Overrides: map[string]config.ProxmoxGuest{
		"hemb-voice": {Node: "pve1", Kind: "vm"},
		"hemb-media": {Storage: "local", RAMMB: 1024},
		"hemb-home":  {Address: "192.0.2.57/24"},
	}})
	voice, _ := p.Guest("hemb-voice")
	if !voice.Blocked() || !hasProblem(voice, Block, "older than x86-64-v2") || !hasProblem(voice, Block, "MB free") ||
		strings.Join(voice.Chosen, ",") != "kind,node" || voice.CPUType != "kvm64" {
		t.Errorf("voice: %+v", voice)
	}
	media, _ := p.Guest("hemb-media")
	if !hasProblem(media, Block, "storage local doesn't hold guest disks") || !hasProblem(media, Warn, "less than its apps want") {
		t.Errorf("media: %+v", media.Problems)
	}
	// the address the person gave isn't handed out again
	home, _ := p.Guest("hemb-home")
	if home.Address != "192.0.2.57/24" || media.Address != "192.0.2.56/24" {
		t.Errorf("addresses: %s %s", home.Address, media.Address)
	}
}

func TestPlanMoveRederives(t *testing.T) {
	f := twoNode(t)
	// give pve1 room (as if HEMB's own container moved) and a second storage, then move media between nodes
	f.Nodes[0].UsedMB = 300
	f.Nodes[0].Storage = append(f.Nodes[0].Storage, Storage{ID: "nas", Type: "nfs", Active: true, Shared: true, FreeGB: 900, Content: map[string]bool{"images": true, "rootdir": true}})
	in := Input{Facts: f, Answers: twoNodeAnswers, Apps: testApps[:2], Overrides: map[string]config.ProxmoxGuest{"hemb-media": {Node: "pve2"}}}
	before, _ := MakePlan(in).Guest("hemb-media")
	in.Overrides = map[string]config.ProxmoxGuest{"hemb-media": {Node: "pve1"}}
	after, _ := MakePlan(in).Guest("hemb-media")
	got := strings.Join(Changes(before, after), "; ")
	for _, want := range []string{"node: pve2 -> pve1", "cores: 4 -> 2", "storage: local-lvm -> nas", "address: 192.0.2.56/24 -> dhcp"} {
		if !strings.Contains(got, want) {
			t.Errorf("changes lack %q: %s", want, got)
		}
	}
	if strings.Contains(got, "100 Mb/s") || !strings.Contains(strings.Join(before.Why, " "), "pve2: you chose it") {
		t.Errorf("changes: %s / %v", got, before.Why)
	}
}

func TestPlanGrouping(t *testing.T) {
	f := twoNode(t)
	f.Nodes[1].UsedMB = 0 // room for everything in one
	one := MakePlan(Input{Facts: f, Answers: twoNodeAnswers, Apps: testApps, Grouping: "one"})
	if got := guestLine(one); got != "hemb:lxc@pve2" {
		t.Errorf("one: %s\n%s", got, dump(one))
	}
	each := MakePlan(Input{Facts: f, Answers: twoNodeAnswers, Apps: testApps[:2], Grouping: "each"})
	if got := guestLine(each); got != "hemb-jellyfin:lxc@pve2 hemb-sonarr:lxc@pve2" {
		t.Errorf("each: %s", got)
	}
	// moving an app by hand, and skipping a guest
	moved := MakePlan(Input{Facts: f, Answers: twoNodeAnswers, Apps: testApps, Overrides: map[string]config.ProxmoxGuest{
		"hemb-home":  {Apps: []string{"whisper", "nope"}},
		"hemb-media": {Skip: true},
	}})
	home, _ := moved.Guest("hemb-home")
	if strings.Join(home.Apps, ",") != "mosquitto,whisper" || strings.Join(moved.Skipped, ",") != "hemb-media" || len(moved.Guests) != 1 {
		t.Errorf("moved: %s %v\n%s", guestLine(moved), moved.Skipped, dump(moved))
	}
	if len(moved.Findings) != 1 || !strings.Contains(moved.Findings[0].Text, "nope") {
		t.Errorf("findings: %+v", moved.Findings)
	}
}

func TestPlanVMAndNoRoom(t *testing.T) {
	f := twoNode(t)
	apps := []App{{ID: "haos", Category: "hub", Req: catalog.Requires{RAMMB: 2000, RAMPeakMB: 2000, DiskMB: 32000, CPU: "light", GPU: "none"},
		Guest: &catalog.Guest{Kind: "vm", Why: "Home Assistant OS is a whole operating system", Important: true}}}
	p := MakePlan(Input{Facts: f, Answers: twoNodeAnswers, Apps: apps})
	g, _ := p.Guest("hemb-haos")
	if g.Kind != "vm" || g.Node != "" || !g.Blocked() || !hasProblem(g, Block, "no node can take it") || !hasText(g.Why, "VM: Home Assistant OS") {
		t.Errorf("haos: %+v", g)
	}
	f.Nodes[1].UsedMB = 0
	g, _ = MakePlan(Input{Facts: f, Answers: twoNodeAnswers, Apps: apps}).Guest("hemb-haos")
	if g.Node != "pve2" || g.CPUType != "kvm64" || g.Features != nil || g.Templates != "" || g.DiskGB != 98 {
		t.Errorf("haos on pve2: %+v", g)
	}
}

func TestNextAddress(t *testing.T) {
	used := map[netip.Addr]bool{netip.MustParseAddr("192.0.2.9"): true, netip.MustParseAddr("192.0.2.10"): true}
	for pool, want := range map[string]string{
		"192.0.2.10-192.0.2.12":  "192.0.2.11",
		"192.0.2.8/30":           "", // .8 network, .9 used, .10 used, .11 broadcast
		"192.0.2.8/29":           "192.0.2.11",
		"192.0.2.10, 192.0.2.20": "192.0.2.20",
		"nonsense":               "",
	} {
		a, err := nextAddress(pool, used)
		if got := a.String(); err == nil && got != want || err != nil && want != "" {
			t.Errorf("%s: %s %v, want %s", pool, got, err, want)
		}
	}
}

func guestLine(p Plan) string {
	var s []string
	for _, g := range p.Guests {
		s = append(s, g.Name+":"+g.Kind+"@"+g.Node)
	}
	return strings.Join(s, " ")
}

func hasText(list []string, sub string) bool {
	for _, x := range list {
		if strings.Contains(x, sub) {
			return true
		}
	}
	return false
}

func hasProblem(g GuestPlan, l Level, sub string) bool {
	for _, p := range g.Problems {
		if p.Level == l && strings.Contains(p.Text, sub) {
			return true
		}
	}
	return false
}

func dump(p Plan) string {
	var b strings.Builder
	for _, g := range p.Guests {
		b.WriteString(g.Name + " " + g.Kind + "@" + g.Node + "\n  " + strings.Join(g.Why, "\n  ") + "\n")
		for _, x := range g.Problems {
			b.WriteString("  [" + string(x.Level) + "] " + x.Text + "\n")
		}
	}
	return b.String()
}
