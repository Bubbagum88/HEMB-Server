package proxmox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

// Backups of whole guests (docs/proxmox.md, "Backups of the guests"). Proxmox makes them itself, with one backup job
// that HEMB sets up; HEMB then only looks whether new backups appear. The guests HEMB made are in a pool, and the job
// backs up the pool, so a guest made later is covered without changing the job.

// BackupPool holds the guests HEMB made.
const BackupPool = "hemb"

// BackupServerPort is where a Proxmox Backup Server answers.
const BackupServerPort = "8007"

// Prune is how many backups to keep, as Proxmox writes it.
func Prune(b config.ProxmoxBackup) string {
	var out []string
	for _, k := range []struct {
		name string
		n    int
	}{{"daily", b.KeepDaily}, {"weekly", b.KeepWeekly}, {"monthly", b.KeepMonthly}} {
		if k.n > 0 {
			out = append(out, fmt.Sprintf("keep-%s=%d", k.name, k.n))
		}
	}
	return strings.Join(out, ",")
}

func wantedJob(b config.ProxmoxBackup) agent.BackupJob {
	j := agent.BackupJob{Storage: b.Storage, Schedule: b.Schedule, Prune: Prune(b), Pool: BackupPool}
	if b.All {
		j.Pool = ""
	}
	return j
}

// backupJob is HEMB's job as Proxmox has it.
type backupJob struct {
	Schedule string          `json:"schedule"`
	Storage  string          `json:"storage"`
	Pool     string          `json:"pool"`
	All      Num             `json:"all"`
	Enabled  *Num            `json:"enabled"`
	Prune    json.RawMessage `json:"prune-backups"` // an object, or keep-daily=7,... from older versions
}

func (j backupJob) off() bool { return j.Enabled != nil && *j.Enabled == 0 }

func (j backupJob) prune() string {
	have := map[string]string{}
	var obj map[string]Num
	var text string
	if json.Unmarshal(j.Prune, &obj) == nil {
		for k, v := range obj {
			have[k] = strconv.Itoa(int(v))
		}
	} else if json.Unmarshal(j.Prune, &text) == nil {
		for _, f := range strings.Split(text, ",") {
			k, v, _ := strings.Cut(f, "=")
			have[k] = v
		}
	}
	var out []string
	for _, k := range []string{"keep-daily", "keep-weekly", "keep-monthly"} {
		if v := have[k]; v != "" && v != "0" {
			out = append(out, k+"="+v)
		}
		delete(have, k)
	}
	for _, k := range sortedKeys(have) { // keep-last, keep-all...: set in Proxmox, so it isn't what HEMB wants
		out = append(out, k+"="+have[k])
	}
	return strings.Join(out, ",")
}

func (j backupJob) is(w agent.BackupJob) bool {
	return j.Schedule == w.Schedule && j.Storage == w.Storage && j.Pool == w.Pool && (j.All == 1) == (w.Pool == "") && j.prune() == w.Prune
}

// readBackupJob is HEMB's job, or nil when there is none.
func (c *Client) readBackupJob(ctx context.Context) (*backupJob, error) {
	var jobs []struct {
		ID string `json:"id"`
		backupJob
	}
	if err := c.Get(ctx, "/cluster/backup", &jobs); err != nil {
		return nil, err
	}
	for _, j := range jobs {
		if j.ID == agent.BackupJobID {
			return &j.backupJob, nil
		}
	}
	return nil, nil
}

// resource is one guest, storage or node in Proxmox's list of the whole cluster.
type resource struct {
	Type     string `json:"type"`
	Node     string `json:"node"`
	Status   string `json:"status"`
	VMID     Num    `json:"vmid"`
	Name     string `json:"name"`
	Tags     string `json:"tags"`
	Pool     string `json:"pool"`
	Uptime   Num    `json:"uptime"`
	Template Num    `json:"template"`
	Storage  string `json:"storage"`
	Content  string `json:"content"`
	Plugin   string `json:"plugintype"`
	Shared   Num    `json:"shared"`
	Disk     Num    `json:"disk"`
	MaxDisk  Num    `json:"maxdisk"`
}

func (r resource) tagged(tag string) bool {
	return slices.Contains(strings.FieldsFunc(r.Tags, func(r rune) bool { return r == ';' || r == ',' || r == ' ' }), tag)
}

func (r resource) guest() bool { return (r.Type == "lxc" || r.Type == "qemu") && r.Template == 0 }

func (c *Client) resources(ctx context.Context) ([]resource, error) {
	var res []resource
	err := c.Get(ctx, "/cluster/resources", &res)
	sort.SliceStable(res, func(i, j int) bool { return res[i].VMID < res[j].VMID })
	return res, err
}

// toBackUp are the guests the job should cover.
func toBackUp(res []resource, all bool) []resource {
	var out []resource
	for _, r := range res {
		if r.guest() && (all || r.tagged("hemb")) {
			out = append(out, r)
		}
	}
	return out
}

// Backups sets up the guests' nightly backup as the config says: the Proxmox Backup Server as storage when one is
// named, the pool of HEMB's guests, and the job. It checks first, so running it again changes only what differs.
// What only the person can do comes back as steps.
func (mk Maker) Backups(ctx context.Context, cfg config.Config) (manual []string, err error) {
	if cfg.Proxmox == nil || cfg.Proxmox.Backup == nil {
		return nil, nil
	}
	b, c := *cfg.Proxmox.Backup, mk.Client
	if b.Server != nil {
		if err := mk.backupServer(ctx, cfg, b); err != nil {
			return nil, err
		}
	}
	if err := mk.backupStorage(ctx, cfg, b); err != nil {
		return nil, err
	}
	res, err := c.resources(ctx)
	if err != nil {
		return nil, err
	}
	if !b.All {
		if manual, err = mk.fillPool(ctx, res); err != nil {
			return manual, err
		}
	}
	have, err := c.readBackupJob(ctx)
	if err != nil {
		return manual, err
	}
	want := wantedJob(b)
	switch {
	case have != nil && have.off():
		return append(manual, "guest backups: the job "+agent.BackupJobID+" is turned off in Proxmox (Datacenter > Backup). HEMB leaves it off: tick Enabled there to have backups again"), nil
	case have != nil && have.is(want):
		return manual, nil
	}
	want.Exists = have != nil
	step, err := mk.setJob(ctx, cfg, res, want)
	if err != nil {
		return manual, err
	}
	if step != "" {
		return append(manual, step), nil
	}
	mk.log("proxmox", fmt.Sprintf("Proxmox backs up %s to %s (%s), keeping %s", map[bool]string{true: "every guest", false: "HEMB's guests"}[b.All], b.Storage, b.Schedule, strings.ReplaceAll(want.Prune, ",", ", ")))
	return manual, nil
}

// StopBackups takes HEMB's backup job away. The backups stay where they are.
func (mk Maker) StopBackups(ctx context.Context, cfg config.Config) (step string, err error) {
	have, err := mk.Client.readBackupJob(ctx)
	if err != nil || have == nil {
		return "", err
	}
	res, err := mk.Client.resources(ctx)
	if err != nil {
		return "", err
	}
	return mk.setJob(ctx, cfg, res, agent.BackupJob{Remove: true})
}

// setJob makes, changes or removes the job: with the token when it may (it needs Sys.Modify, which PVEAdmin
// doesn't have), else through HEMB's agent on a node, else as a command for the person.
func (mk Maker) setJob(ctx context.Context, cfg config.Config, res []resource, j agent.BackupJob) (step string, err error) {
	method, path, form := http.MethodPost, "/cluster/backup", url.Values{}
	for _, p := range j.Params() {
		form.Set(p.Key, p.Value)
	}
	if j.Exists || j.Remove {
		method, path = http.MethodPut, path+"/"+agent.BackupJobID
	}
	if j.Remove {
		method, form = http.MethodDelete, nil
	}
	err = mk.Client.do(ctx, method, path, form, nil)
	var ae *APIError
	if err == nil || !errors.As(err, &ae) || ae.Status != http.StatusForbidden {
		return "", err
	}
	why := ""
	for _, r := range res {
		if r.Type != "node" || r.Status != "online" || NodeHost(cfg, r.Node) == "" {
			continue
		}
		ag, err := mk.nodeAgent(cfg, r.Node)
		if err == nil {
			if _, err = ag.SetBackupJob(ctx, j); err == nil {
				return "", nil
			}
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		why = fmt.Sprintf(" (HEMB's agent on %s couldn't: %v)", r.Node, err)
	}
	return "guest backups: Proxmox lets only its administrator change backup jobs" + why + ". Run this in the Shell of any node: " + j.Command(), nil
}

// fillPool puts the guests HEMB made into its pool, making the pool when it isn't there.
func (mk Maker) fillPool(ctx context.Context, res []resource) (manual []string, err error) {
	c := mk.Client
	var pools []struct {
		ID string `json:"poolid"`
	}
	if err := c.Get(ctx, "/pools", &pools); err != nil {
		return nil, err
	}
	there := false
	for _, p := range pools {
		there = there || p.ID == BackupPool
	}
	if !there {
		if err := c.Post(ctx, "/pools", url.Values{"poolid": {BackupPool}, "comment": {"Guests made by HEMB: its backup job covers this pool"}}, nil); err != nil {
			return nil, fmt.Errorf("making the pool %s: %w", BackupPool, err)
		}
	}
	for _, g := range toBackUp(res, false) {
		switch g.Pool {
		case BackupPool:
			continue
		case "":
		default: // a guest is in one pool only, and this one is the person's
			manual = append(manual, fmt.Sprintf("%s: it is in your pool %s, so HEMB's backup job doesn't cover it. Move it to the pool %s in Proxmox, or back up every guest: hemb proxmox backup all=yes", g.Name, g.Pool, BackupPool))
			continue
		}
		form := url.Values{"poolid": {BackupPool}, "vms": {strconv.Itoa(int(g.VMID))}}
		err := c.do(ctx, http.MethodPut, "/pools", form, nil)
		var ae *APIError
		if errors.As(err, &ae) && ae.Status == http.StatusNotImplemented { // before Proxmox VE 8.1
			form.Del("poolid")
			err = c.do(ctx, http.MethodPut, "/pools/"+BackupPool, form, nil)
		}
		if err != nil {
			return manual, fmt.Errorf("adding %s to the pool %s: %w", g.Name, BackupPool, err)
		}
	}
	return manual, nil
}

type storageConfig struct {
	Type        string `json:"type"`
	Content     string `json:"content"`
	Disable     Num    `json:"disable"`
	Subdirs     *Num   `json:"create-subdirs"`
	Options     string `json:"options"`
	Server      string `json:"server"`
	Datastore   string `json:"datastore"`
	Namespace   string `json:"namespace"`
	Username    string `json:"username"`
	Fingerprint string `json:"fingerprint"`
}

func (c *Client) storage(ctx context.Context, id string) (storageConfig, error) {
	var s storageConfig
	err := c.Get(ctx, "/storage/"+url.PathEscape(id), &s)
	return s, err
}

// backupStorage checks that the storage can take backups.
func (mk Maker) backupStorage(ctx context.Context, cfg config.Config, b config.ProxmoxBackup) error {
	s, err := mk.Client.storage(ctx, b.Storage)
	switch {
	case err != nil && notFound(err):
		return fmt.Errorf("Proxmox has no storage called %s: pick another one (hemb proxmox backup)", b.Storage)
	case err != nil:
		return err
	case !slices.Contains(strings.Split(s.Content, ","), "backup"):
		return fmt.Errorf("the storage %s isn't set up for backups: in Proxmox, Datacenter > Storage > %s > Edit, add Backup under Content", b.Storage, b.Storage)
	case s.Disable == 1:
		return fmt.Errorf("the storage %s is turned off in Proxmox (Datacenter > Storage)", b.Storage)
	case slices.Contains(strings.Split(s.Options, ","), "ro"):
		return fmt.Errorf("the storage %s is read-only, so no backup can be written there", b.Storage)
	}
	// a share HEMB added for the apps' library doesn't get Proxmox's folders until backups go there
	for _, sh := range cfg.Proxmox.Shares {
		if sh.StorageID() == b.Storage && s.Subdirs != nil && *s.Subdirs == 0 {
			if err := mk.Client.do(ctx, http.MethodPut, "/storage/"+url.PathEscape(b.Storage), url.Values{"create-subdirs": {"1"}}, nil); err != nil {
				return fmt.Errorf("letting Proxmox make its backup folder on %s: %w", b.Storage, err)
			}
		}
	}
	return nil
}

// backupServer adds the Proxmox Backup Server as storage, or brings its login in line.
func (mk Maker) backupServer(ctx context.Context, cfg config.Config, b config.ProxmoxBackup) error {
	c, s := mk.Client, b.Server
	pass, ok := cfg.Secret(config.BackupServerSecret, "password")
	if !ok {
		return errors.New("the backup server's password is missing: hemb proxmox backup server")
	}
	login := url.Values{"username": {s.Username}, "password": {pass}, "fingerprint": {strings.ToLower(FormatFingerprint(s.Fingerprint))}}
	path := "/storage/" + url.PathEscape(b.Storage)
	have, err := c.storage(ctx, b.Storage)
	switch {
	case err != nil && notFound(err):
		form := url.Values{"storage": {b.Storage}, "type": {"pbs"}, "content": {"backup"}, "server": {s.Address}, "datastore": {s.Datastore}}
		for k, v := range login {
			form[k] = v
		}
		if s.Namespace != "" {
			form.Set("namespace", s.Namespace)
		}
		if err := c.Post(ctx, "/storage", form, nil); err != nil {
			return fmt.Errorf("adding the backup server %s: %w", s.Address, err)
		}
		mk.log("proxmox", fmt.Sprintf("added the backup server %s as Proxmox storage %s", s.Address, b.Storage))
	case err != nil:
		return err
	case have.Type != "pbs" || !strings.EqualFold(have.Server, s.Address) || have.Datastore != s.Datastore || have.Namespace != s.Namespace:
		return fmt.Errorf("Proxmox already has a storage %s for something else (%s %s %s): give the backup server another storage name", b.Storage, have.Type, have.Server, have.Datastore)
	case have.Username != s.Username || !strings.EqualFold(have.Fingerprint, login.Get("fingerprint")):
		if err := c.do(ctx, http.MethodPut, path, login, nil); err != nil {
			return fmt.Errorf("changing the login of the backup server: %w", err)
		}
	}
	if ok, err := c.reaches(ctx, b.Storage); err != nil || ok {
		return err
	}
	// a new password can't be seen from here: give Proxmox the saved one again, then look once more
	if err := c.do(ctx, http.MethodPut, path, login, nil); err != nil {
		return fmt.Errorf("changing the login of the backup server: %w", err)
	}
	if ok, err := c.reaches(ctx, b.Storage); err != nil || ok {
		return err
	}
	return fmt.Errorf("Proxmox can't use the backup server %s: check that it is on, that the datastore %s exists, and that %s and its password may use it", s.Address, s.Datastore, s.Username)
}

// reaches: an online node can use the storage right now.
func (c *Client) reaches(ctx context.Context, storage string) (bool, error) {
	res, err := c.resources(ctx)
	if err != nil {
		return false, err
	}
	var last error
	for _, r := range res {
		if r.Type != "node" || r.Status != "online" {
			continue
		}
		var st struct {
			Active Num `json:"active"`
		}
		if err := c.Get(ctx, "/nodes/"+url.PathEscape(r.Node)+"/storage/"+url.PathEscape(storage)+"/status", &st); err != nil {
			last = err
		} else if st.Active == 1 {
			return true, nil
		}
	}
	var ae *APIError
	if errors.As(last, &ae) && ae.Status == http.StatusInternalServerError { // Proxmox's own "can't connect"
		return false, nil
	}
	return false, last
}

// BackUpNow backs up the guests at once and waits, node by node. names picks some of them; empty: all the job covers.
func (mk Maker) BackUpNow(ctx context.Context, b config.ProxmoxBackup, names []string) error {
	res, err := mk.Client.resources(ctx)
	if err != nil {
		return err
	}
	online := map[string]bool{}
	for _, r := range res {
		online[r.Node] = online[r.Node] || r.Type == "node" && r.Status == "online"
	}
	ids, left := map[string][]string{}, slices.Clone(names)
	var problems []string
	for _, g := range toBackUp(res, b.All || len(names) > 0) {
		if len(names) > 0 && !slices.Contains(names, g.Name) {
			continue
		}
		left = slices.DeleteFunc(left, func(n string) bool { return n == g.Name })
		if !online[g.Node] {
			problems = append(problems, g.Name+": "+g.Node+" is offline")
			continue
		}
		ids[g.Node] = append(ids[g.Node], strconv.Itoa(int(g.VMID)))
	}
	if len(left) > 0 {
		return fmt.Errorf("no guest called %s", strings.Join(left, ", "))
	}
	if len(ids)+len(problems) == 0 {
		return errors.New("there are no guests to back up yet")
	}
	for _, node := range sortedKeys(ids) {
		list := strings.Join(ids[node], ",")
		mk.log(node, "backing up "+list+" to "+b.Storage)
		form := url.Values{"vmid": {list}, "storage": {b.Storage}, "mode": {"snapshot"}, "compress": {"zstd"},
			"prune-backups": {Prune(b)}, "notes-template": {"{{guestname}}"}}
		if err := mk.Client.postTask(ctx, node, "/nodes/"+url.PathEscape(node)+"/vzdump", form); err != nil {
			if ctx.Err() != nil {
				return err
			}
			problems = append(problems, node+": "+err.Error())
			continue
		}
		mk.log(node, "done")
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// GuestBackup is how one guest's backups stand.
type GuestBackup struct {
	ID     int       `json:"id"`
	Name   string    `json:"name"`
	Node   string    `json:"node"`
	Last   time.Time `json:"last,omitzero"`
	Count  int       `json:"count"`
	SizeMB int       `json:"size_mb,omitempty"` // of the newest
	OK     bool      `json:"ok"`
	Detail string    `json:"detail"`
	Fix    string    `json:"fix,omitempty"`
}

// BackupState is the job and every guest it should cover.
type BackupState struct {
	OK     bool          `json:"ok"`
	Detail string        `json:"detail"`
	Fix    string        `json:"fix,omitempty"`
	Guests []GuestBackup `json:"guests,omitempty"`
}

// ReadBackups looks whether the job is there and new backups appear. It only reads.
func ReadBackups(ctx context.Context, c *Client, b config.ProxmoxBackup, now time.Time) (BackupState, error) {
	st := BackupState{OK: true, Detail: "to " + b.Storage + ", " + b.Schedule}
	job, err := c.readBackupJob(ctx)
	if err != nil {
		return st, err
	}
	switch {
	case job == nil:
		st.OK, st.Detail, st.Fix = false, "the backup job isn't in Proxmox yet", "hemb proxmox backup sets it up"
	case job.off():
		st.OK, st.Detail, st.Fix = false, "the backup job is turned off", "in Proxmox, Datacenter > Backup: tick Enabled on "+agent.BackupJobID
	case !job.is(wantedJob(b)):
		st.OK, st.Detail, st.Fix = false, "the backup job in Proxmox differs from HEMB's settings", "hemb proxmox backup brings it in line"
	}
	res, err := c.resources(ctx)
	if err != nil {
		return st, err
	}
	online := map[string]bool{}
	for _, r := range res {
		if r.Type == "node" {
			online[r.Node] = r.Status == "online"
		}
	}
	type file struct {
		VMID  Num `json:"vmid"`
		CTime Num `json:"ctime"`
		Size  Num `json:"size"`
	}
	newest, count := map[int]file{}, map[int]int{}
	unread := map[string]bool{} // nodes whose own copy of the storage couldn't be read
	shared, read := false, false
	var last error
	for _, r := range res {
		if r.Type != "storage" || r.Storage != b.Storage || shared && read {
			continue
		}
		shared = r.Shared == 1
		if !online[r.Node] {
			unread[r.Node] = true
			continue
		}
		var files []file
		if err := c.Get(ctx, "/nodes/"+url.PathEscape(r.Node)+"/storage/"+url.PathEscape(b.Storage)+"/content?content=backup", &files); err != nil {
			unread[r.Node], last = true, err
			continue
		}
		read = true
		for _, f := range files {
			id := int(f.VMID)
			count[id]++
			if f.CTime > newest[id].CTime {
				newest[id] = f
			}
		}
	}
	if !read {
		st.OK, st.Detail = false, "Proxmox can't read the backups on "+b.Storage
		if last != nil {
			st.Detail += ": " + last.Error()
		}
		st.Fix = "check that " + b.Storage + " is on and connected (Datacenter > Storage in Proxmox)"
		return st, nil
	}
	// one run late is a node that was off for a night; after that something is wrong
	late := b.Gap() + 24*time.Hour
	for _, g := range toBackUp(res, b.All) {
		id := int(g.VMID)
		gb := GuestBackup{ID: id, Name: g.Name, Node: g.Node, Count: count[id], OK: true}
		if n, ok := newest[id]; ok {
			gb.Last, gb.SizeMB = time.Unix(int64(n.CTime), 0), int(n.Size/(1<<20))
			gb.Detail = "last backup " + ago(now.Sub(gb.Last))
			gb.OK = now.Sub(gb.Last) <= late
		} else {
			gb.Detail = "no backup yet"
			// just set up, or a guest made (so started) lately: its first run is still to come
			fresh := g.Uptime > 0 && time.Duration(g.Uptime)*time.Second < late
			gb.OK = now.Sub(b.Since) < late || fresh
		}
		switch {
		case !b.All && g.Pool != BackupPool && g.Pool != "":
			gb.OK, gb.Fix = false, "it is in your pool "+g.Pool+": move it to the pool "+BackupPool+" in Proxmox, or hemb proxmox backup all=yes"
		case !b.All && g.Pool == "":
			gb.OK, gb.Fix = false, "hemb proxmox backup adds it to the backup job"
		case !gb.OK && !online[g.Node]:
			gb.Fix = g.Node + " is offline: its guests are backed up again once it is on"
		case !gb.OK && !shared && unread[g.Node]:
			gb.Detail, gb.Fix = "its backups are on "+g.Node+", which HEMB can't read now", "check "+b.Storage+" on "+g.Node
		case !gb.OK:
			gb.Fix = "see why in Proxmox: " + g.Node + " > Task History, the newest Backup"
			if why := c.lastBackupError(ctx, g.Node); why != "" {
				gb.Detail += "; the last run said: " + why
			}
		}
		st.OK = st.OK && gb.OK
		st.Guests = append(st.Guests, gb)
	}
	return st, nil
}

// lastBackupError is what the node's newest backup run ended with ("" when it went well or none is listed).
func (c *Client) lastBackupError(ctx context.Context, node string) string {
	var tasks []struct {
		Status  string `json:"status"`
		EndTime Num    `json:"endtime"`
	}
	if err := c.Get(ctx, "/nodes/"+url.PathEscape(node)+"/tasks?typefilter=vzdump&limit=1", &tasks); err != nil || len(tasks) == 0 {
		return ""
	}
	if t := tasks[0]; t.EndTime != 0 && t.Status != "OK" {
		return t.Status
	}
	return ""
}

func ago(d time.Duration) string {
	switch h := int(d.Hours()); {
	case h < 1:
		return "less than an hour ago"
	case h == 1:
		return "an hour ago"
	case h < 48:
		return fmt.Sprintf("%d hours ago", h)
	default:
		return fmt.Sprintf("%d days ago", h/24)
	}
}

// BackupTarget is a storage that can take backups.
type BackupTarget struct {
	ID     string   `json:"id"`
	Type   string   `json:"type"`
	Shared bool     `json:"shared"` // off the nodes: a backup there survives a node's broken disk
	Nodes  []string `json:"nodes"`
	FreeGB int      `json:"free_gb"` // the least free of its nodes
}

// BackupTargets lists them, the ones off the nodes first.
func BackupTargets(ctx context.Context, c *Client) ([]BackupTarget, error) {
	res, err := c.resources(ctx)
	if err != nil {
		return nil, err
	}
	at := map[string]int{}
	out := []BackupTarget{}
	for _, r := range res {
		if r.Type != "storage" || !slices.Contains(strings.Split(r.Content, ","), "backup") {
			continue
		}
		free := int((r.MaxDisk - r.Disk) / (1 << 30))
		i, ok := at[r.Storage]
		if !ok {
			i = len(out)
			at[r.Storage] = i
			out = append(out, BackupTarget{ID: r.Storage, Type: r.Plugin, Shared: r.Shared == 1, FreeGB: free})
		}
		out[i].Nodes = append(out[i].Nodes, r.Node)
		out[i].FreeGB = min(out[i].FreeGB, free)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Shared != out[j].Shared {
			return out[i].Shared
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
