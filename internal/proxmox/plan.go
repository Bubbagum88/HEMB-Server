package proxmox

import (
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

// App is one app to place, with its resource figures already worked out for its options (catalog Requires.For).
type App struct {
	ID       string
	Name     string
	Category string
	Req      catalog.Requires
	Guest    *catalog.Guest
}

// GuestPlan is one proposed guest: what goes in it, where, how big, and why. Everything except what the person
// chose (Chosen) is derived from the facts on every plan, so moving it to another node re-derives the rest.
type GuestPlan struct {
	Name      string
	Kind      string // lxc or vm
	Node      string // empty: no node can take it (see Problems)
	Apps      []string
	Important bool
	Devices   []string
	Image     *catalog.VMImage // a VM made from this ready-made disk; nil for guests HEMB puts its agent in

	Cores  int
	RAMMB  int
	SwapMB int
	DiskGB int

	// derived from the node
	CPUType   string // VMs only
	Storage   string // where its disk goes
	Templates string // where its LXC template is kept, or where a VM's ready-made disk is taken in
	Bridge    string
	Address   string // 192.168.1.56/24, or dhcp
	Gateway   string
	Features  []string // LXC features: Docker inside an unprivileged container needs nesting and keyctl

	minCores  int  // the most cores an app here says it needs (catalog requires.cores); more is only nice to have
	minRAMMB  int  // its apps' everyday use and the system, without room for peaks: the least it can run with
	x86v2     bool // something here needs an x86-64-v2 processor
	wantRAMMB int  // the size it would like, when it got less (the node had no more free)

	Why      []string  // reasons for the choices, in plain words
	Problems []Finding // what is wrong (Block) or unwise (Warn) about it
	Chosen   []string  // the fields the person set (from config), shown as "you chose"
	Exists   *Guest    // a guest with this name already on the cluster
}

// Blocked: it can't be created as planned.
func (g GuestPlan) Blocked() bool {
	for _, p := range g.Problems {
		if p.Level == Block {
			return true
		}
	}
	return g.Node == ""
}

// Plan is the proposal for the whole cluster.
type Plan struct {
	Guests   []GuestPlan
	Skipped  []string  // guests the person said not to make
	Findings []Finding // about the plan as a whole
	Rules    Rules
}

// Input is what the planner works from.
type Input struct {
	Facts     Facts
	Answers   map[string]config.ProxmoxNode
	Grouping  string                         // purpose (default), one, each
	Packing   string                         // comfortable (default) or tight
	Overrides map[string]config.ProxmoxGuest // the person's changes, by guest name
	Apps      []App
}

// purposes group apps by what they're for when grouping is "purpose". Voice gets its own guest so speech stays
// quick while a library scan runs; files and backups their own so a full media disk can't stop backups.
var purposes = map[string]string{
	"hub": "home", "home": "home", "device": "home",
	"voice": "voice",
	// automation is the catalog's media helpers (Sonarr, Radarr, Prowlarr...): they move files with the library
	"media": "media", "tv": "media", "music": "media", "books": "media", "photos": "media", "downloads": "media", "automation": "media",
	"files": "files", "backup": "files", "system": "files",
}

// bigData: guests of these purposes hold or move large files, so a slow network link hurts them.
var bigData = map[string]bool{"media": true, "files": true}

const (
	guestBaseMB = 384 // Debian plus Docker inside an LXC container
	vmBaseMB    = 768 // a VM's own kernel and page cache
	guestBaseGB = 4   // the operating system and Docker images, before app state
	minDiskGB   = 8
	defaultSwap = 512
	ramRoundMB  = 256
	// tight packing (Input.Packing): every megabyte of an old machine. The base is what Debian, Docker and
	// containerd use idle in an LXC container; the apps' peaks go to a bigger swap instead of RAM.
	tightBaseMB   = 160
	tightVMBaseMB = 512
	tightSwap     = 1024
	tightRoundMB  = 64
	tightMarginMB = 128 // kept free on each node for Proxmox, instead of hostMarginMB
	scoreMain     = 30
	scoreTest     = 40
	scoreBattery  = 30
	scoreSlow     = 25
	scoreQuorum   = 10
)

// MakePlan proposes guests for the apps.
func MakePlan(in Input) Plan {
	p := Plan{Rules: Apply(in.Facts, in.Answers)}
	addPlan := func(l Level, rule, format string, a ...any) {
		p.Findings = append(p.Findings, Finding{Level: l, Rule: rule, Text: fmt.Sprintf(format, a...)})
	}
	if len(in.Apps) == 0 {
		addPlan(Info, "no-apps", "no apps chosen yet: pick them in the wizard or with hemb add <id>")
		return p
	}
	grouping := in.Grouping
	if grouping == "" {
		grouping = "purpose"
	}

	// 1. which guest each app goes in
	known := map[string]App{}
	for _, a := range in.Apps {
		known[a.ID] = a
	}
	pinned := map[string]string{}
	for _, name := range sortedKeys(in.Overrides) {
		for _, id := range in.Overrides[name].Apps {
			if _, ok := known[id]; !ok {
				addPlan(Warn, "unknown-app", "guest %s lists %s, which isn't one of the apps being planned", name, id)
				continue
			}
			if prev, ok := pinned[id]; ok {
				addPlan(Warn, "app-twice", "%s is listed in both %s and %s: it goes in %s", id, prev, name, prev)
				continue
			}
			pinned[id] = name
		}
	}
	groups := map[string][]App{}
	purposeOf := map[string]string{}
	for _, a := range in.Apps {
		name := pinned[a.ID]
		if name == "" {
			switch {
			case a.Guest != nil && (a.Guest.OwnGuest || a.Guest.Kind == "vm"), grouping == "each":
				name = "hemb-" + a.ID
			case grouping == "one":
				name = "hemb"
			default:
				pp := purposes[a.Category]
				if pp == "" {
					pp = "apps"
				}
				name = "hemb-" + pp
				purposeOf[name] = pp
			}
		}
		groups[name] = append(groups[name], a)
		if purposeOf[name] == "" {
			purposeOf[name] = purposes[a.Category]
		}
	}

	// 2. size each guest from its apps, then lay the person's choices over it
	var guests []GuestPlan
	for _, name := range sortedKeys(groups) {
		o := in.Overrides[name]
		if o.Skip {
			p.Skipped = append(p.Skipped, name)
			continue
		}
		g := sizeGuest(name, groups[name], bigData[purposeOf[name]], in.Packing == "tight")
		if g.Kind == "vm" || o.Kind == "vm" {
			fromImage(&g, groups[name], in.Facts)
		}
		applyChoices(&g, o, groups[name])
		guests = append(guests, g)
	}
	for _, name := range sortedKeys(in.Overrides) {
		if _, ok := groups[name]; !ok && !in.Overrides[name].Skip && len(in.Overrides[name].Apps) == 0 {
			addPlan(Warn, "unused-choice", "your changes to %s are kept, but no apps go in it now", name)
		}
	}

	// 3. place them: important ones first, then the biggest, so they get the best nodes
	sort.SliceStable(guests, func(i, j int) bool {
		if guests[i].Important != guests[j].Important {
			return guests[i].Important
		}
		return guests[i].RAMMB > guests[j].RAMMB
	})
	budget := map[string]int{}
	maxVotes := 0
	for i, n := range in.Facts.Nodes {
		budget[n.Name] = p.Rules.Nodes[i].BudgetMB
		if in.Packing == "tight" && n.MemMB > 0 {
			budget[n.Name] = max(n.FreeMB()-tightMarginMB, 0)
		}
		maxVotes = max(maxVotes, n.Votes)
	}
	// a planned guest that already runs is in its node's used memory now; it is counted again as it is placed, so
	// give its node back what it uses (it may stay there, or move and free it)
	planned := map[string]bool{}
	for _, g := range guests {
		planned[g.Name] = true
	}
	for _, x := range in.Facts.Guests {
		if planned[x.Name] && hasTag(x, "hemb") && x.UsedMB > 0 {
			budget[x.Node] += x.UsedMB
		}
	}
	round := ramRoundMB
	if in.Packing == "tight" {
		round = tightRoundMB
	}
	used := usedAddresses(in.Overrides)
	x86v2Of := func(g *GuestPlan) bool {
		if g.Image != nil {
			return g.Image.X86V2 // the app runs from the image, not from HEMB's container of it
		}
		for _, id := range g.Apps {
			if known[id].Req.X86V2 {
				return true
			}
		}
		return false
	}
	// a guest that fits nowhere at the size it would like, but would at its apps' everyday size, is placed at that
	// size in its turn, and gets as much more as is left once the others are placed (never an unplaceable plan
	// when a smaller one works)
	var later []*GuestPlan
	for i := range guests {
		g := &guests[i]
		g.x86v2 = x86v2Of(g)
		if in.Overrides[g.Name].Node == "" && in.Overrides[g.Name].RAMMB == 0 && g.minRAMMB < g.RAMMB &&
			!fitsAt(g, g.RAMMB, in, p.Rules, budget, x86v2Of(g)) && fitsAt(g, g.minRAMMB, in, p.Rules, budget, x86v2Of(g)) {
			g.wantRAMMB, g.RAMMB = g.RAMMB, g.minRAMMB
			later = append(later, g)
		}
		place(g, in, p.Rules, budget, maxVotes, x86v2Of(g), bigData[purposeOf[g.Name]])
		if g.Node != "" {
			budget[g.Node] -= g.RAMMB
		}
	}
	for _, g := range later {
		if g.Node == "" {
			continue
		}
		extra := min(max(budget[g.Node], 0)/round*round, g.wantRAMMB-g.RAMMB)
		g.RAMMB += extra
		budget[g.Node] -= extra
		g.Why = append(g.Why, fmt.Sprintf("%d MB RAM, not %d: that is what %s has free beside the other guests", g.RAMMB, g.wantRAMMB, g.Node))
		g.Problems = append(g.Problems, Finding{Level: Warn, Node: g.Node, Rule: "shrunk", Text: fmt.Sprintf("it gets %d MB instead of the %d MB it would like, because that's what %s has free. Its apps fit for everyday use, but may be stopped when they peak (a transcode, a library scan). More memory in %s, or fewer apps on it, fixes this", g.RAMMB, g.wantRAMMB, g.Node, g.Node)})
	}
	for i := range guests {
		g := &guests[i]
		if g.Node != "" {
			derive(g, in, p.Rules, used)
		}
		notes(g, known)
		for _, x := range in.Facts.Guests {
			if x.Name == g.Name {
				ex := x
				g.Exists = &ex
				if hasTag(x, "hemb") && (x.Kind == "lxc") != (g.Kind == "lxc") {
					g.Problems = append(g.Problems, Finding{Level: Block, Rule: "other-kind", Text: fmt.Sprintf("%s was already made as a %s (%d on %s), and one kind can't be turned into the other: give the new guest another name", x.Name, kindName(x.Kind), x.ID, x.Node)})
				}
				if !hasTag(x, "hemb") {
					g.Problems = append(g.Problems, Finding{Level: Warn, Rule: "name-taken", Text: fmt.Sprintf("%s %d on %s is already called %s and wasn't made by HEMB: HEMB won't touch it, so give this guest another name or adopt that one", kindName(x.Kind), x.ID, x.Node, x.Name)})
				}
			}
		}
	}
	sort.Slice(guests, func(i, j int) bool { return guests[i].Name < guests[j].Name })
	p.Guests = guests
	return p
}

func sizeGuest(name string, apps []App, big, tight bool) GuestPlan {
	g := GuestPlan{Name: name, Kind: "lxc", SwapMB: defaultSwap}
	if tight {
		g.SwapMB = tightSwap
	}
	ram, extraPeak, diskMB, cores := 0, 0, 0, 2
	heavy := false
	var vmWhy string
	var voice []string // apps someone waits on while they talk: never on swap
	for _, a := range apps {
		if a.Category == "voice" {
			name := a.Name
			if name == "" {
				name = a.ID
			}
			voice = append(voice, name)
		}
		g.Apps = append(g.Apps, a.ID)
		ram += a.Req.RAMMB
		extraPeak = max(extraPeak, a.Req.RAMPeakMB-a.Req.RAMMB)
		diskMB += a.Req.DiskMB
		cores = max(cores, a.Req.Cores)
		g.minCores = max(g.minCores, a.Req.Cores)
		heavy = heavy || a.Req.CPU == "heavy" || a.Req.CPU == "burst"
		if a.Guest != nil {
			g.Important = g.Important || a.Guest.Important
			if a.Guest.Kind == "vm" {
				g.Kind, vmWhy = "vm", a.Guest.Why
			}
			for _, d := range a.Guest.Devices {
				if !contains(g.Devices, d) {
					g.Devices = append(g.Devices, d)
				}
			}
		}
	}
	sort.Strings(g.Apps)
	base, vmBase, round := guestBaseMB, vmBaseMB, ramRoundMB
	if tight {
		base, vmBase, round = tightBaseMB, tightVMBaseMB, tightRoundMB
	}
	if g.Kind == "vm" {
		base = vmBase
	}
	// room for the apps' usual use plus the biggest single peak (apps rarely all peak at once), less what swap
	// can take of that peak for a moment
	peak := max(extraPeak-g.SwapMB, 0)
	if tight {
		peak = 0 // the peak goes to swap: slower for a moment, but the memory stays free for other guests
	}
	if len(voice) > 0 {
		// A voice reply waits on speech-to-text, the agent and the voice in turn. A page of them on swap is a
		// read from disk, and on an old laptop drive a reply took minutes (2026-12-06, pve2): the guest gets
		// its peak in RAM and no swap, so the node swaps other guests instead.
		g.SwapMB, peak = 0, extraPeak
	}
	g.RAMMB = roundUp(ram+peak+base, round)
	g.minRAMMB = roundUp(ram+base, round)
	if len(voice) > 0 {
		g.minRAMMB = g.RAMMB // with no swap, less than the peak means an app is killed mid-reply
	}
	if heavy {
		cores = max(cores, 4)
	}
	g.Cores = cores
	// app state grows: leave room for three times its starting size (more for media metadata, see grows)
	g.DiskGB = max(minDiskGB, guestBaseGB+(diskMB*3+1023)/1024)
	if g.Kind == "vm" {
		g.Why = append(g.Why, "VM: "+vmWhy)
	} else {
		g.Why = append(g.Why, "LXC: no app here needs its own kernel, and a container needs the least RAM")
	}
	g.Why = append(g.Why, fmt.Sprintf("%d MB RAM: the apps' usual %d MB, their largest peak (+%d MB, %d MB of it in swap) and %d MB for the system", g.RAMMB, ram, extraPeak, extraPeak-peak, base))
	if len(voice) > 0 {
		g.Why = append(g.Why, fmt.Sprintf("no swap: %s answer while someone waits, and a reply that has to wait on the disk takes far longer than one in RAM", strings.Join(voice, ", ")))
	} else if tight {
		g.Why = append(g.Why, fmt.Sprintf("tight packing: peaks go to its %d MB of swap, so a busy moment is slower but the RAM stays free for other guests", g.SwapMB))
	}
	if big {
		g.Why = append(g.Why, "the media library itself stays on a share or a disk of its own, not in this guest's disk")
	}
	return g
}

// fromImage turns the guest into a VM made from the ready-made disk of the app in it, when the app has one.
func fromImage(g *GuestPlan, apps []App, f Facts) {
	var a App
	for _, x := range apps {
		if x.Guest != nil && x.Guest.VMImage != nil {
			a = x
		}
	}
	if a.ID == "" {
		return
	}
	img := a.Guest.VMImage
	g.Image = img
	if len(apps) > 1 {
		g.Problems = append(g.Problems, Finding{Level: Block, Rule: "own-vm", Text: fmt.Sprintf("%s takes a whole VM, and HEMB can't install other apps in it: give it a guest of its own (hemb proxmox set haos kind=vm apps=%s)", img.Name, a.ID)})
	}
	if f.Version != "" && !versionAtLeast(f.Version, 8, 4) {
		g.Problems = append(g.Problems, Finding{Level: Block, Rule: "old-proxmox", Text: fmt.Sprintf("Proxmox VE %s can't take a VM's disk through its API: update Proxmox to 8.4 or later", f.Version)})
	}
	g.RAMMB, g.minRAMMB, g.SwapMB = img.RAMMB, img.RAMMB, 0
	g.Cores, g.minCores = img.Cores, img.Cores
	g.DiskGB = img.DiskGB
	g.Why = []string{"VM: " + img.Why, fmt.Sprintf("%d MB RAM and a %d GB disk: the least %s asks for", img.RAMMB, img.DiskGB, img.Name)}
}

// versionAtLeast compares a Proxmox version (9.3.1) with a major and minor number.
func versionAtLeast(v string, major, minor int) bool {
	return !versionNewer(fmt.Sprintf("%d.%d", major, minor), v)
}

func applyChoices(g *GuestPlan, o config.ProxmoxGuest, apps []App) {
	set := func(field string) { g.Chosen = append(g.Chosen, field) }
	if o.Kind != "" && o.Kind != g.Kind {
		for _, a := range apps {
			if o.Kind == "lxc" && a.Guest != nil && a.Guest.Kind == "vm" {
				g.Problems = append(g.Problems, Finding{Level: Block, Rule: "needs-vm", Text: fmt.Sprintf("%s can't run in an LXC container: %s", a.ID, a.Guest.Why)})
			}
		}
		g.Kind = o.Kind
		g.Why[0] = strings.ToUpper(o.Kind) + ": you chose it"
		set("kind")
	}
	if o.Cores > 0 {
		g.Cores = o.Cores
		g.minCores = o.Cores
		set("cores")
	}
	if o.RAMMB > 0 {
		if o.RAMMB < g.RAMMB {
			g.Problems = append(g.Problems, Finding{Level: Warn, Rule: "small-ram", Text: fmt.Sprintf("%d MB is less than its apps want (%d MB): expect them to be killed when they're busy", o.RAMMB, g.RAMMB)})
		}
		g.RAMMB = o.RAMMB
		set("ram_mb")
	}
	if o.DiskGB > 0 {
		if g.Image != nil && o.DiskGB < g.Image.DiskGB {
			g.Problems = append(g.Problems, Finding{Level: Block, Rule: "small-disk", Text: fmt.Sprintf("%s comes on a %d GB disk, which can be made bigger but not smaller", g.Image.Name, g.Image.DiskGB)})
		}
		g.DiskGB = o.DiskGB
		set("disk_gb")
	}
	for _, f := range []struct {
		v, name string
	}{{o.Node, "node"}, {o.Storage, "storage"}, {o.Bridge, "bridge"}, {o.Address, "address"}} {
		if f.v != "" {
			set(f.name)
		}
	}
	if len(o.Apps) > 0 {
		set("apps")
	}
}

// fitsAt says whether some node could take the guest at that much RAM.
func fitsAt(g *GuestPlan, ramMB int, in Input, r Rules, budget map[string]int, x86v2 bool) bool {
	t := *g
	t.RAMMB = ramMB
	for i, n := range in.Facts.Nodes {
		if len(cannot(&t, n, r.Nodes[i], budget[n.Name], x86v2)) == 0 {
			return true
		}
	}
	return false
}

// cannot says why a guest can't go on a node at all; empty when it can.
func cannot(g *GuestPlan, n Node, nr NodeRules, budgetMB int, x86v2 bool) []string {
	var why []string
	if !nr.Usable {
		why = append(why, "it can't be used now")
		return why
	}
	if g.Kind == "vm" && !nr.VMs {
		why = append(why, "it can't run VMs (no VT-x / AMD-V)")
	}
	if x86v2 && !nr.X86V2 {
		why = append(why, "its processor is older than x86-64-v2, which an app here needs")
	}
	if g.RAMMB > budgetMB {
		why = append(why, fmt.Sprintf("it has %d MB free, not %d", max(budgetMB, 0), g.RAMMB))
	}
	if g.minCores > n.CPU.Threads {
		why = append(why, fmt.Sprintf("it has %d threads, not %d", n.CPU.Threads, g.minCores))
	}
	if len(nr.Disks) == 0 {
		why = append(why, "it has no storage for guest disks")
	} else if s := bestStorage(n, nr, g.DiskGB, g.Kind); s == "" {
		why = append(why, fmt.Sprintf("no storage there has %d GB free", g.DiskGB))
	}
	if len(nr.Bridges) == 0 {
		why = append(why, "it has no network bridge")
	}
	if g.Image != nil {
		if s, _ := importStorage(n); s == "" {
			why = append(why, fmt.Sprintf("it has no folder storage with %d GB free to take in the VM's disk", imageRoomGB))
		}
	}
	if g.Kind == "lxc" && len(nr.Templates) == 0 {
		why = append(why, "it has no storage for LXC templates")
	}
	return why
}

// score rates a node for a guest the hard checks allow; why are the reasons for it, worry what counts against.
func score(g *GuestPlan, n Node, nr NodeRules, budgetMB, maxVotes int, big bool) (s int, why, worry []string) {
	switch nr.Role {
	case "main":
		s += scoreMain
		why = append(why, "you marked it main")
	case "test":
		if g.Important {
			s -= scoreTest
			worry = append(worry, "you marked it for testing")
		} else {
			s += 5
			why = append(why, "a test node is fine for this")
		}
	}
	if g.Important {
		switch {
		case nr.Battery != nil && !*nr.Battery:
			s -= scoreBattery
			worry = append(worry, "it stops on every power cut")
		case nr.Battery != nil && *nr.Battery:
			s += 10
			why = append(why, "it keeps running through short power cuts")
		}
		if maxVotes > 1 && n.Votes == maxVotes {
			s += scoreQuorum
			why = append(why, "it holds the most quorum votes")
		}
	}
	if big && nr.LinkMbps > 0 && nr.LinkMbps < slowLinkMbps {
		s -= scoreSlow
		worry = append(worry, fmt.Sprintf("its network is %d Mb/s", nr.LinkMbps))
	}
	s += min(n.CPU.Threads, 16)
	if n.CPU.Threads >= 4 {
		why = append(why, fmt.Sprintf("%d threads", n.CPU.Threads))
	}
	left := budgetMB - g.RAMMB
	s += left / 256
	why = append(why, fmt.Sprintf("%d MB RAM left after it", left))
	return s, why, worry
}

func place(g *GuestPlan, in Input, r Rules, budget map[string]int, maxVotes int, x86v2, big bool) {
	o := in.Overrides[g.Name]
	if o.Node != "" {
		i := nodeIndex(in.Facts, o.Node)
		if i < 0 {
			g.Problems = append(g.Problems, Finding{Level: Block, Rule: "unknown-node", Text: fmt.Sprintf("there is no node called %s", o.Node)})
			return
		}
		g.Node = o.Node
		for _, w := range cannot(g, in.Facts.Nodes[i], r.Nodes[i], budget[o.Node], x86v2) {
			g.Problems = append(g.Problems, Finding{Level: Block, Node: o.Node, Rule: "node-cannot", Text: fmt.Sprintf("%s can't take it: %s", o.Node, w)})
		}
		_, _, worry := score(g, in.Facts.Nodes[i], r.Nodes[i], budget[o.Node], maxVotes, big)
		for _, w := range worry {
			g.Problems = append(g.Problems, Finding{Level: Warn, Node: o.Node, Rule: "node-unwise", Text: fmt.Sprintf("on %s: %s", o.Node, w)})
		}
		g.Why = append(g.Why, o.Node+": you chose it")
		return
	}
	best, bestScore := -1, 0
	var bestWhy, bestWorry, others []string
	for i, n := range in.Facts.Nodes {
		if no := cannot(g, n, r.Nodes[i], budget[n.Name], x86v2); len(no) > 0 {
			others = append(others, fmt.Sprintf("not %s: %s", n.Name, strings.Join(no, "; ")))
			continue
		}
		s, why, worry := score(g, n, r.Nodes[i], budget[n.Name], maxVotes, big)
		if best < 0 || s > bestScore {
			if best >= 0 {
				others = append(others, fmt.Sprintf("not %s: scored lower", in.Facts.Nodes[best].Name))
			}
			best, bestScore, bestWhy, bestWorry = i, s, why, worry
		} else {
			reason := "scored lower"
			if len(worry) > 0 {
				reason = strings.Join(worry, "; ")
			}
			others = append(others, fmt.Sprintf("not %s: %s", n.Name, reason))
		}
	}
	if best < 0 {
		g.Problems = append(g.Problems, Finding{Level: Block, Rule: "no-node", Text: "no node can take it: " + strings.Join(others, ". ")})
		return
	}
	g.Node = in.Facts.Nodes[best].Name
	g.Why = append(g.Why, g.Node+": "+strings.Join(bestWhy, ", "))
	g.Why = append(g.Why, others...)
	for _, w := range bestWorry {
		g.Problems = append(g.Problems, Finding{Level: Warn, Node: g.Node, Rule: "node-unwise", Text: fmt.Sprintf("on %s: %s (no better node had room)", g.Node, w)})
	}
}

// derive fills in the settings that depend on the node the guest is on.
func derive(g *GuestPlan, in Input, r Rules, used map[netip.Addr]bool) {
	i := nodeIndex(in.Facts, g.Node)
	n, nr := in.Facts.Nodes[i], r.Nodes[i]
	o := in.Overrides[g.Name]
	g.Cores = min(g.Cores, max(n.CPU.Threads, 1))

	if g.Kind == "vm" {
		why := r.CPUWhy
		g.CPUType = r.CPUType
		if g.x86v2 && nr.X86V2 && level(r.CPUType) > level("x86-64-v2") {
			// a node with an older processor can't run this VM at all, so it doesn't hold the CPU type back
			g.CPUType = nr.CPUType
			for _, x := range r.Nodes {
				if x.X86V2 && level(x.CPUType) > level(g.CPUType) {
					g.CPUType = x.CPUType
				}
			}
			why = "the newest type every node that can run this VM has"
		}
		g.Why = append(g.Why, "CPU type "+g.CPUType+": "+why)
		if g.Image != nil {
			var turnOn bool
			if g.Templates, turnOn = importStorage(n); turnOn {
				g.Why = append(g.Why, "HEMB turns on the content type Import for storage "+g.Templates+", so it can take in the VM's disk")
			}
		}
	} else {
		g.Features = []string{"nesting=1", "keyctl=1"}
		if len(nr.Templates) > 0 {
			g.Templates = nr.Templates[0]
		}
	}

	if o.Storage != "" {
		g.Storage = o.Storage
		s, ok := storageOn(n, o.Storage)
		switch {
		case !ok:
			g.Problems = append(g.Problems, Finding{Level: Block, Node: g.Node, Rule: "no-such-storage", Text: fmt.Sprintf("%s has no storage %s (it has %s)", g.Node, o.Storage, strings.Join(nr.Disks, ", "))})
		case !s.Content["images"] && !s.Content["rootdir"]:
			g.Problems = append(g.Problems, Finding{Level: Block, Node: g.Node, Rule: "storage-content", Text: fmt.Sprintf("storage %s doesn't hold guest disks (content images or rootdir)", o.Storage)})
		case s.FreeGB < g.DiskGB:
			g.Problems = append(g.Problems, Finding{Level: Block, Node: g.Node, Rule: "storage-full", Text: fmt.Sprintf("storage %s has %d GB free, not %d", o.Storage, s.FreeGB, g.DiskGB)})
		}
	} else {
		g.Storage = bestStorage(n, nr, g.DiskGB, g.Kind)
		if s, ok := storageOn(n, g.Storage); ok && s.Shared {
			g.Why = append(g.Why, "disk on "+g.Storage+": shared, so moving the guest doesn't copy it")
		}
	}

	var br Bridge
	if o.Bridge != "" {
		g.Bridge = o.Bridge
		if !contains(nr.Bridges, o.Bridge) {
			g.Problems = append(g.Problems, Finding{Level: Block, Node: g.Node, Rule: "no-such-bridge", Text: fmt.Sprintf("%s has no active bridge %s (it has %s)", g.Node, o.Bridge, strings.Join(nr.Bridges, ", "))})
		}
	} else if contains(nr.Bridges, "vmbr0") {
		g.Bridge = "vmbr0"
	} else if len(nr.Bridges) > 0 {
		g.Bridge = nr.Bridges[0]
	}
	for _, b := range n.Bridges {
		if b.Name == g.Bridge {
			br = b
		}
	}
	g.Gateway = br.Gateway

	switch {
	case g.Image != nil:
		g.Address = "dhcp"
		if o.Address != "" && o.Address != "dhcp" {
			g.Problems = append(g.Problems, Finding{Level: Block, Node: g.Node, Rule: "image-address", Text: fmt.Sprintf("%s takes its address from your router and can't be given one from outside: leave the address empty, and reserve one for it in the router once it's made", g.Image.Name)})
		}
		g.Why = append(g.Why, "address from your router (DHCP): reserve it there once the VM is made, so it stays the same")
	case o.Address != "":
		g.Address = o.Address
	default:
		g.Address = "dhcp"
		pool := in.Answers[g.Node].AddressPool
		if pool == "" {
			g.Why = append(g.Why, "address from DHCP: no address pool for "+g.Node+" (hemb proxmox node "+g.Node+" address_pool=...)")
			break
		}
		bits := 24
		if pfx, err := netip.ParsePrefix(br.CIDR); err == nil {
			bits = pfx.Bits()
		}
		a, err := nextAddress(pool, used)
		if err != nil {
			g.Problems = append(g.Problems, Finding{Level: Warn, Node: g.Node, Rule: "address-pool", Text: fmt.Sprintf("%s's address pool: %v; the guest gets its address from DHCP", g.Node, err)})
			break
		}
		used[a] = true
		g.Address = netip.PrefixFrom(a, bits).String()
		g.Why = append(g.Why, "address "+g.Address+": the next free one in "+g.Node+"'s pool (check nothing else uses it)")
	}
}

// notes adds what the planner can't do yet but the person should know.
func notes(g *GuestPlan, known map[string]App) {
	for _, id := range g.Apps {
		a := known[id]
		switch a.Req.GPU {
		case "required":
			g.Problems = append(g.Problems, Finding{Level: Warn, Rule: "gpu", Text: id + " needs graphics: hemb options " + id + " gpu=intel-amd lends its container the Intel or AMD graphics of " + g.Node})
		case "recommended":
			g.Problems = append(g.Problems, Finding{Level: Info, Rule: "gpu", Text: id + " works better with graphics. If " + g.Node + " has Intel or AMD graphics: hemb options " + id + " gpu=intel-amd"})
		}
	}
	if contains(g.Devices, "usb") {
		g.Problems = append(g.Problems, Finding{Level: Info, Rule: "usb", Text: "Home Assistant can use a Zigbee or Z-Wave stick plugged into " + g.Node + ": hand it over with hemb proxmox usb"})
	}
}

// bestStorage picks the storage for a guest's disk: shared first (moves don't copy the disk), then the most free.
func bestStorage(n Node, nr NodeRules, needGB int, kind string) string {
	best := ""
	var bs Storage
	for _, id := range nr.Disks {
		s, _ := storageOn(n, id)
		if s.FreeGB < needGB {
			continue
		}
		if kind == "lxc" && !s.Content["rootdir"] || kind == "vm" && !s.Content["images"] {
			continue
		}
		if best == "" || s.Shared && !bs.Shared || s.Shared == bs.Shared && s.FreeGB > bs.FreeGB {
			best, bs = id, s
		}
	}
	return best
}

// imageRoomGB is what a ready-made disk may take while it is taken in (Home Assistant OS is about 0.6 GB packed).
const imageRoomGB = 2

// importStorage is the node's storage a VM's ready-made disk is uploaded to: one with the content type Import, or
// else a plain folder on the node (local) where it can be turned on. A NAS share never gets it turned on.
func importStorage(n Node) (id string, turnOn bool) {
	for _, s := range n.Storage {
		if s.Active && s.FreeGB >= imageRoomGB && s.Content["import"] {
			switch s.Type {
			case "dir", "nfs", "cifs", "btrfs", "cephfs":
				return s.ID, false
			}
		}
	}
	for _, s := range n.Storage {
		if s.Active && s.FreeGB >= imageRoomGB && s.Type == "dir" {
			return s.ID, true
		}
	}
	return "", false
}

func storageOn(n Node, id string) (Storage, bool) {
	for _, s := range n.Storage {
		if s.ID == id {
			return s, true
		}
	}
	return Storage{}, false
}

func nodeIndex(f Facts, name string) int {
	for i, n := range f.Nodes {
		if n.Name == name {
			return i
		}
	}
	return -1
}

// nextAddress returns the first address of the pool not in used. A pool is a range (a-b), a network (CIDR, its
// network and broadcast addresses left out) or single addresses, separated by commas.
func nextAddress(pool string, used map[netip.Addr]bool) (netip.Addr, error) {
	for _, part := range strings.Split(pool, ",") {
		part = strings.TrimSpace(part)
		var from, to netip.Addr
		var err error
		switch {
		case strings.Contains(part, "-"):
			a, b, _ := strings.Cut(part, "-")
			if from, err = netip.ParseAddr(strings.TrimSpace(a)); err != nil {
				return netip.Addr{}, fmt.Errorf("%q is not an address", a)
			}
			if to, err = netip.ParseAddr(strings.TrimSpace(b)); err != nil {
				return netip.Addr{}, fmt.Errorf("%q is not an address", b)
			}
		case strings.Contains(part, "/"):
			pfx, perr := netip.ParsePrefix(part)
			if perr != nil {
				return netip.Addr{}, fmt.Errorf("%q is not a network", part)
			}
			pfx = pfx.Masked()
			from = pfx.Addr().Next()
			to = from
			for x := from; pfx.Contains(x.Next()); x = x.Next() {
				to = x // stops one short of the broadcast address
			}
		case part == "":
			continue
		default:
			if from, err = netip.ParseAddr(part); err != nil {
				return netip.Addr{}, fmt.Errorf("%q is not an address", part)
			}
			to = from
		}
		for x := from; x.IsValid() && x.Compare(to) <= 0; x = x.Next() {
			if !used[x] {
				return x, nil
			}
		}
	}
	return netip.Addr{}, fmt.Errorf("every address in %s is taken", pool)
}

func usedAddresses(o map[string]config.ProxmoxGuest) map[netip.Addr]bool {
	used := map[netip.Addr]bool{}
	for _, g := range o {
		if p, err := netip.ParsePrefix(g.Address); err == nil {
			used[p.Addr()] = true
		}
	}
	return used
}

// Changes says what differs between two plans of the same guest, in words: what moving it to another node (or any
// other change) does to the settings derived from the node.
func Changes(before, after GuestPlan) []string {
	var c []string
	diff := func(what, a, b string) {
		if a != b {
			if a == "" {
				a = "none"
			}
			if b == "" {
				b = "none"
			}
			c = append(c, fmt.Sprintf("%s: %s -> %s", what, a, b))
		}
	}
	diff("node", before.Node, after.Node)
	diff("kind", before.Kind, after.Kind)
	diff("CPU type", before.CPUType, after.CPUType)
	diff("cores", fmt.Sprint(before.Cores), fmt.Sprint(after.Cores))
	diff("RAM", fmt.Sprint(before.RAMMB, " MB"), fmt.Sprint(after.RAMMB, " MB"))
	diff("disk", fmt.Sprint(before.DiskGB, " GB"), fmt.Sprint(after.DiskGB, " GB"))
	diff("storage", before.Storage, after.Storage)
	diff("template storage", before.Templates, after.Templates)
	diff("bridge", before.Bridge, after.Bridge)
	diff("address", before.Address, after.Address)
	diff("apps", strings.Join(before.Apps, ", "), strings.Join(after.Apps, ", "))
	known := map[string]bool{}
	for _, p := range before.Problems {
		known[p.Text] = true
	}
	for _, p := range after.Problems {
		if !known[p.Text] && p.Level != Info {
			c = append(c, "new: "+p.Text)
		}
	}
	return c
}

// Guest returns the plan of one guest.
func (p Plan) Guest(name string) (GuestPlan, bool) {
	for _, g := range p.Guests {
		if g.Name == name {
			return g, true
		}
	}
	return GuestPlan{}, false
}

func roundUp(v, to int) int { return (v + to - 1) / to * to }

func sortedKeys[V any](m map[string]V) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func hasTag(g Guest, tag string) bool { return contains(g.Tags, tag) }

func kindName(k string) string {
	if k == "lxc" {
		return "CT"
	}
	return "VM"
}
