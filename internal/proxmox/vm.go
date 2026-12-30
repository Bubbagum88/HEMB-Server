package proxmox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

// VMSpec is a VM HEMB makes from a ready-made disk.
type VMSpec struct {
	ID    int
	Plan  GuestPlan
	Image string // volume ID of the uploaded disk
}

// Form is the create request, kept separate so tests can read it. The settings are the ones Home Assistant OS
// needs: UEFI without Secure Boot's keys (its boot loader isn't signed), and the guest agent, which tells its address.
func (s VMSpec) Form() url.Values {
	g := s.Plan
	return url.Values{
		"vmid":        {strconv.Itoa(s.ID)},
		"name":        {g.Name},
		"ostype":      {"l26"},
		"machine":     {"q35"},
		"bios":        {"ovmf"},
		"efidisk0":    {g.Storage + ":1,efitype=4m,pre-enrolled-keys=0"},
		"scsihw":      {"virtio-scsi-pci"},
		"scsi0":       {g.Storage + ":0,import-from=" + s.Image + ",discard=on"},
		"boot":        {"order=scsi0"},
		"net0":        {"virtio,bridge=" + g.Bridge},
		"cpu":         {g.CPUType},
		"cores":       {strconv.Itoa(g.Cores)},
		"memory":      {strconv.Itoa(g.RAMMB)},
		"agent":       {"1"},
		"onboot":      {"1"},
		"tags":        {"hemb"},
		"description": {"Made by HEMB for: " + strings.Join(g.Apps, ", ")},
	}
}

var (
	diskSize = regexp.MustCompile(`(?:^|,)size=(\d+)([MGT])`)
	netMAC   = regexp.MustCompile(`(?i)(?:^|[=,])([0-9a-f]{2}(?::[0-9a-f]{2}){5})(?:,|$)`)
)

// growDisk makes the VM's disk as big as planned; one that already is stays as it is (Proxmox can't shrink one).
func (c *Client) growDisk(ctx context.Context, node string, id, gb int) error {
	var cfg struct {
		SCSI0 string `json:"scsi0"`
	}
	base := guestPath("vm", node, id)
	if err := c.Get(ctx, base+"/config", &cfg); err != nil {
		return err
	}
	m := diskSize.FindStringSubmatch(cfg.SCSI0)
	if m == nil {
		return fmt.Errorf("VM %d has no disk to start from (scsi0 is %q)", id, cfg.SCSI0)
	}
	mb, _ := strconv.Atoi(m[1])
	mb *= map[string]int{"M": 1, "G": 1024, "T": 1024 * 1024}[m[2]]
	if mb >= gb*1024 {
		return nil
	}
	var upid string
	if err := c.do(ctx, http.MethodPut, base+"/resize", url.Values{"disk": {"scsi0"}, "size": {fmt.Sprintf("%dG", gb)}}, &upid); err != nil {
		return err
	}
	if upid == "" {
		return nil
	}
	return c.WaitTask(ctx, node, upid)
}

// vmAddress waits until the VM's guest agent reports an IPv4 address on its network card. The card is found by its
// MAC address: Home Assistant OS has networks of its own inside (Docker's), which the agent lists too.
func (c *Client) vmAddress(ctx context.Context, node string, id int) (addr netip.Addr, mac string, err error) {
	base := guestPath("vm", node, id)
	var cfg struct {
		Net0 string `json:"net0"`
	}
	if err := c.Get(ctx, base+"/config", &cfg); err != nil {
		return addr, "", err
	}
	if m := netMAC.FindStringSubmatch(cfg.Net0); m != nil {
		mac = strings.ToUpper(m[1])
	} else {
		return addr, "", fmt.Errorf("VM %d has no network card (net0 is %q)", id, cfg.Net0)
	}
	for {
		var ifs struct {
			Result []struct {
				MAC string `json:"hardware-address"`
				IPs []struct {
					IP   string `json:"ip-address"`
					Type string `json:"ip-address-type"`
				} `json:"ip-addresses"`
			} `json:"result"`
		}
		err := c.Get(ctx, base+"/agent/network-get-interfaces", &ifs) // an error until its agent runs
		var ae *APIError
		if errors.As(err, &ae) && ae.Status == http.StatusForbidden {
			return addr, mac, fmt.Errorf("the Proxmox token may not ask VM %d for its address: give it the PVEAdmin role (or VM.GuestAgent.Audit): %w", id, err)
		}
		for _, i := range ifs.Result {
			if !strings.EqualFold(i.MAC, mac) {
				continue
			}
			for _, ip := range i.IPs {
				if a, perr := netip.ParseAddr(ip.IP); perr == nil && a.Is4() && !a.IsLinkLocalUnicast() {
					return a, mac, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return addr, mac, fmt.Errorf("VM %d (network card %s) reported no address: look at its Console in Proxmox, and whether DHCP works on that network", id, mac)
		case <-time.After(PollEvery):
		}
	}
}

// WebWait is how long a new VM's web page gets to answer before HEMB goes on without it.
var WebWait = 5 * time.Minute

// waitWeb waits until something answers at the address; false when nothing did in time.
func waitWeb(ctx context.Context, u string) bool {
	ctx, cancel := context.WithTimeout(ctx, WebWait)
	defer cancel()
	hc := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}} // on the home network
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return false
		}
		if resp, err := hc.Do(req); err == nil {
			resp.Body.Close()
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(PollEvery):
		}
	}
}

// makeVM makes a VM from its app's ready-made disk, or finishes one HEMB started: upload the disk, create, start,
// read its address, and link the app where it now runs. Nothing is installed inside, so there is no agent to pair.
func (mk Maker) makeVM(ctx context.Context, cfg *config.Config, g GuestPlan, state string) error {
	if g.Image == nil {
		return errors.New("HEMB makes VMs only for apps that come as a whole system (Home Assistant OS) so far: hemb proxmox set " + g.Name + " kind=lxc")
	}
	rec, known := ReadRecord(state, g.Name)
	known = known && rec.Kind == "vm" && rec.Node == g.Node
	if g.Exists != nil {
		switch {
		case g.Exists.Node != g.Node:
			return fmt.Errorf("it already exists on %s, not %s: move it in Proxmox (Migrate), or plan it on %s", g.Exists.Node, g.Node, g.Exists.Node)
		case PairedGuest(*cfg, g.Name) != "":
			if known { // a cut right after it was linked can leave the uploaded disk
				return mk.dropImage(ctx, rec, state)
			}
			return nil // the person's from here on: its size is changed in Proxmox
		case !known || rec.ID != g.Exists.ID:
			return fmt.Errorf("VM %d exists, but HEMB has no record of making it. If it runs %s, link it on the setup page's Smart home step; if HEMB made it and it holds nothing: hemb proxmox undo %s --force", g.Exists.ID, g.Image.Name, g.Name)
		}
		mk.log(g.Name, fmt.Sprintf("VM %d was started by HEMB and not finished; finishing it", rec.ID))
		if err := mk.Client.waitUnlocked(ctx, "vm", g.Node, rec.ID); err != nil {
			return err
		}
		return mk.finishVM(ctx, cfg, g, rec, state)
	}

	if !known { // else an earlier run got the disk to the node, or left an image behind to clean up
		rec = GuestRecord{Name: g.Name, Node: g.Node, Kind: "vm", Started: time.Now().UTC()}
	}
	if rec.Image != "" {
		have, err := mk.Client.hasVolume(ctx, g.Node, volStorage(rec.Image), rec.Image)
		if err != nil {
			return err
		}
		if !have {
			rec.Image, rec.Checked = "", false
		}
	}
	if !rec.Checked {
		if err := mk.fetchImage(ctx, g, &rec, state); err != nil {
			return err
		}
	}
	var err error
	if rec.ID, err = mk.Client.NextID(ctx); err != nil {
		return err
	}
	rec.Phase = PhaseCreating
	if err := writeRecord(state, rec); err != nil { // before the create request, as for a container
		return err
	}
	mk.log(g.Name, fmt.Sprintf("creating VM %d on %s", rec.ID, g.Node))
	if err := mk.Client.postTask(ctx, g.Node, "/nodes/"+url.PathEscape(g.Node)+"/qemu", VMSpec{ID: rec.ID, Plan: g, Image: rec.Image}.Form()); err != nil {
		return err
	}
	rec.Phase = PhaseCreated
	if err := writeRecord(state, rec); err != nil {
		return err
	}
	return mk.finishVM(ctx, cfg, g, rec, state)
}

// fetchImage gets the newest ready-made disk onto the node. The record names the file before it is uploaded, and
// says it is checked only after its SHA-256 matched: one a cut left half-way is replaced, never used.
func (mk Maker) fetchImage(ctx context.Context, g GuestPlan, rec *GuestRecord, state string) error {
	storage := g.Templates
	if changed, err := mk.Client.allowImport(ctx, storage); err != nil {
		return err
	} else if changed {
		mk.log(g.Name, "turned on the content type Import for storage "+storage)
	}
	if rec.Image != "" {
		if err := mk.Client.deleteVolume(ctx, rec.Node, volStorage(rec.Image), rec.Image); err != nil {
			return fmt.Errorf("removing a half-finished upload: %w", err)
		}
		rec.Image = ""
	}
	rel, err := latestRelease(ctx, g.Image)
	if err != nil {
		return err
	}
	name := "hemb-" + g.Name + "-" + rel.Version + ".vmdk"
	rec.Image = storage + ":import/" + name
	if err := writeRecord(state, *rec); err != nil {
		return err
	}
	mk.log(g.Name, fmt.Sprintf("downloading %s %s (%d MB) to %s", g.Image.Name, rel.Version, rel.Size>>20, g.Node))
	if rec.Image, err = mk.Client.uploadImage(ctx, g.Image, rel, g.Node, storage, name); err != nil {
		return err
	}
	rec.Checked = true
	return writeRecord(state, *rec)
}

func volStorage(vol string) string { s, _, _ := strings.Cut(vol, ":"); return s }

// finishVM takes a created VM to linked: its disk grown, started, its address, the app in the config pointed at it.
func (mk Maker) finishVM(ctx context.Context, cfg *config.Config, g GuestPlan, rec GuestRecord, state string) error {
	if err := mk.Client.growDisk(ctx, g.Node, rec.ID, g.DiskGB); err != nil {
		return err
	}
	if run, err := mk.Client.running(ctx, "vm", g.Node, rec.ID); err != nil {
		return err
	} else if !run {
		mk.log(g.Name, fmt.Sprintf("starting VM %d", rec.ID))
		if err := mk.Client.power(ctx, "vm", g.Node, rec.ID, "start"); err != nil {
			return err
		}
	}
	actx, cancel := context.WithTimeout(ctx, AddressWait)
	addr, mac, err := mk.Client.vmAddress(actx, g.Node, rec.ID)
	cancel()
	if err != nil {
		return err
	}
	host := addr.String()
	web := fmt.Sprintf("http://%s:%d", host, g.Image.Port)
	mk.log(g.Name, "waiting for "+web)
	if !waitWeb(ctx, web) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		mk.log(g.Name, web+" doesn't answer yet; it may still be starting")
	}
	if cfg.Machines == nil {
		cfg.Machines = map[string]config.Machine{}
	}
	m := cfg.Machines[host]
	m.Name, m.Platform, m.ProxmoxGuest, m.Cores, m.RAMMB = g.Name, g.Image.Platform, g.Name, g.Cores, g.RAMMB
	cfg.Machines[host] = m
	for i, inst := range cfg.Components {
		here := inst.Install && inst.Local() || cfg.Machines[inst.Host].ProxmoxGuest == g.Name // or an earlier VM of it, since removed
		if here && len(g.Apps) == 1 && inst.ID == g.Apps[0] {
			cfg.Components[i].Install, cfg.Components[i].Host = false, host // it runs there already: HEMB connects to it
		}
	}
	for h, old := range cfg.Machines {
		if h != host && old.ProxmoxGuest == g.Name {
			delete(cfg.Machines, h)
		}
	}
	if g.Image.Platform == "haos" {
		cfg.HA.URL, cfg.HA.Later = web, false
	}
	if cfg.Path() != "" {
		if err := cfg.Save(cfg.Path()); err != nil {
			return err
		}
	}
	rec.Phase = PhasePaired
	_ = writeRecord(state, rec)
	if err := mk.dropImage(ctx, rec, state); err != nil {
		mk.log(g.Name, fmt.Sprintf("couldn't remove the uploaded disk %s yet (%v); HEMB tries again next time", rec.Image, err))
	}
	mk.log(g.Name, fmt.Sprintf("ready at %s (VM %d on %s)", web, rec.ID, g.Node))
	mk.needsYou(g.Name, fmt.Sprintf("Reserve %s for the network card %s in your router, so its address stays the same", host, mac))
	mk.needsYou(g.Name, strings.ReplaceAll(g.Image.Next, "{url}", web))
	return nil
}

// dropImage removes the uploaded disk (the VM has its own copy) and then the record.
func (mk Maker) dropImage(ctx context.Context, rec GuestRecord, state string) error {
	if rec.Image != "" {
		have, err := mk.Client.hasVolume(ctx, rec.Node, volStorage(rec.Image), rec.Image)
		if err != nil {
			return err
		}
		if have {
			if err := mk.Client.deleteVolume(ctx, rec.Node, volStorage(rec.Image), rec.Image); err != nil {
				return err
			}
		}
	}
	forget(state, rec.Name)
	return nil
}

// Conflicts adds to a plan what only the config knows: an app that already runs in another guest isn't moved into
// a VM of its own, because its data wouldn't come along.
func Conflicts(cfg config.Config, p *Plan) {
	for i := range p.Guests {
		g := &p.Guests[i]
		if g.Image == nil || PairedGuest(cfg, g.Name) != "" {
			continue
		}
		for _, inst := range cfg.Components {
			if contains(g.Apps, inst.ID) && !inst.Local() {
				where := inst.Host
				if where == "" {
					where = inst.URL
				}
				g.Problems = append(g.Problems, Finding{Level: Block, Rule: "runs-elsewhere", Text: fmt.Sprintf("%s already runs at %s, and HEMB doesn't move its data into a new VM. Keep that one, or make a backup in it, take it out of HEMB (hemb remove %s), make the VM, and restore the backup there", inst.ID, where, inst.ID)})
			}
		}
	}
}
