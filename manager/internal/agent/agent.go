// Package agent is HEMB's background service: it runs the backup schedule and restore tests, watches
// health, raises alerts, publishes everything to Home Assistant over MQTT, and serves a status page.
package agent

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/manager/internal/backup"
	"github.com/Bubbagum88/hemb-server/manager/internal/catalog"
	"github.com/Bubbagum88/hemb-server/manager/internal/config"
	"github.com/Bubbagum88/hemb-server/manager/internal/ha"
	"github.com/Bubbagum88/hemb-server/manager/internal/health"
	"github.com/Bubbagum88/hemb-server/manager/internal/mqtt"
	"github.com/Bubbagum88/hemb-server/manager/internal/sysinfo"
)

//go:embed status.html
var statusHTML string

const Project = "hemb" // compose project name

type Agent struct {
	Cfg     config.Config
	Version string
	Info    sysinfo.Info

	backup  *backup.Runner
	health  *health.Collector
	mu      sync.RWMutex
	snap    health.Snapshot
	state   ha.State
	alerts  map[string]string // alert key -> message, currently active
	mq      *mqtt.Client
	mqMu    sync.Mutex
	trigger chan string
}

func New(cfg config.Config, version string) *Agent {
	a := &Agent{Cfg: cfg, Version: version, Info: sysinfo.Read(), alerts: map[string]string{}, trigger: make(chan string, 4)}
	a.backup = backup.New(cfg, backup.StatusFile)
	a.backup.Log = func(s string) { log.Print(s) }
	a.health = health.NewCollector(health.Paths{"data": cfg.DataDir, "media": cfg.MediaDir}, Project)
	return a
}

func (a *Agent) Run(ctx context.Context) error {
	log.Printf("hemb agent %s on %s (%s, %d MB RAM), apps: %s", a.Version, a.Cfg.ServerName, a.Info.Arch, a.Info.RAMMB, strings.Join(a.Cfg.Apps, ", "))
	a.refresh(ctx)
	if a.Cfg.HA.MQTTURL != "" {
		go a.mqttLoop(ctx)
	}
	if a.Cfg.Status.Listen != "" {
		go a.serve(ctx)
	}
	go a.scheduler(ctx)
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			a.mqMu.Lock()
			if a.mq != nil {
				_ = a.mq.Publish(ha.Base(a.Cfg.ID())+"/availability", []byte("offline"), true)
				a.mq.Close()
			}
			a.mqMu.Unlock()
			return nil
		case <-t.C:
			a.refresh(ctx)
		}
	}
}

// refresh collects health, rebuilds the HA state, checks alerts and publishes.
func (a *Agent) refresh(ctx context.Context) {
	snap := a.health.Collect(ctx)
	bs := a.backup.Status()
	st := a.buildState(snap, bs)
	a.mu.Lock()
	a.snap, a.state = snap, st
	a.mu.Unlock()
	a.checkAlerts(snap, bs)
	a.publishState()
}

func (a *Agent) buildState(snap health.Snapshot, bs backup.Status) ha.State {
	c := a.Cfg
	st := ha.State{CPUPct: snap.CPUPct, MemUsedPct: snap.MemUsedPct, Load1: snap.Load1,
		UptimeHours: round1(snap.UptimeSec / 3600), BackupMessage: bs.Message, RestoreMessage: bs.RestoreMessage,
		BackupTarget: ha.OnOff(bs.TargetReachable), BackupPaused: ha.OnOff(bs.Paused)}
	switch {
	case !c.Backup.Enabled:
		st.BackupState = "off"
	case bs.Paused:
		st.BackupState = "paused"
	case bs.Running:
		st.BackupState = "running"
	case bs.LastRun.IsZero():
		st.BackupState = "never"
	case bs.OK:
		st.BackupState = "ok"
	default:
		st.BackupState = "failed"
	}
	if !bs.LastRun.IsZero() {
		st.BackupLast = bs.LastRun.Format(time.RFC3339)
	}
	if !bs.LastOK.IsZero() {
		st.BackupLastOK = bs.LastOK.Format(time.RFC3339)
		st.BackupAgeHours = round1(time.Since(bs.LastOK).Hours())
	}
	st.BackupAdded = round1(float64(bs.AddedBytes) / 1e6)
	st.BackupSize = round1(float64(bs.TotalBytes) / 1e9)
	if c.Backup.Enabled {
		st.NextBackup = backup.NextRun(time.Now(), c.Backup.Time).Format(time.RFC3339)
	}
	if !bs.LastRestoreTest.IsZero() {
		st.RestoreTest = bs.LastRestoreTest.Format(time.RFC3339)
	}
	st.RestoreOK = ha.OnOff(!bs.LastRestoreTest.IsZero() && !bs.RestoreOK)
	var probs []string
	for _, d := range snap.Drives {
		if d.TempC > st.DriveTempMax {
			st.DriveTempMax = d.TempC
		}
		if d.Problem() {
			probs = append(probs, fmt.Sprintf("%s: %s", filepath.Base(d.Device), driveIssue(d)))
		}
	}
	st.DrivesProblem = ha.OnOff(len(probs) > 0)
	switch {
	case len(probs) > 0:
		st.DrivesSummary = strings.Join(probs, "; ")
	case len(snap.Drives) == 0:
		st.DrivesSummary = "unknown (no SMART data)"
	default:
		st.DrivesSummary = fmt.Sprintf("%d healthy", len(snap.Drives))
	}
	for _, d := range snap.Disks {
		switch d.Label {
		case "data":
			st.DataFreeGB, st.DataUsedPct = d.FreeGB, d.UsedPct
		case "media":
			st.MediaFreeGB, st.MediaUsedPct = d.FreeGB, d.UsedPct
		}
	}
	if st.MediaFreeGB == 0 && st.MediaUsedPct == 0 { // media on the same filesystem as data
		st.MediaFreeGB, st.MediaUsedPct = st.DataFreeGB, st.DataUsedPct
	}
	running := map[string]bool{}
	for _, ct := range snap.Containers {
		if ct.State == "running" {
			running[ct.Service] = true
		}
	}
	var down []string
	for _, app := range c.Apps {
		svcs := servicesFor(app)
		ok := true
		for _, s := range svcs {
			if !running[s] {
				ok = false
			}
		}
		if ok {
			st.AppsRunning++
		} else if a2, found := catalog.AppByID(app); found {
			down = append(down, a2.Name)
		}
	}
	st.AppsTotal = len(c.Apps)
	st.AppsDown = strings.Join(down, ", ")
	if st.AppsDown == "" {
		st.AppsDown = "none"
	}
	if snap.Battery != nil {
		p := snap.Battery.Pct
		st.Battery = &p
		st.OnBattery = ha.OnOff(snap.Battery.Status == "Discharging")
	} else {
		st.OnBattery = "OFF"
	}
	st.Status, st.Summary = a.overall(st)
	return st
}

func (a *Agent) overall(st ha.State) (string, string) {
	var problems, warnings []string
	if st.DrivesProblem == "ON" {
		problems = append(problems, "drive trouble: "+st.DrivesSummary)
	}
	if st.BackupState == "failed" {
		problems = append(problems, "last backup failed")
	}
	if st.RestoreOK == "ON" {
		problems = append(problems, "restore test failed")
	}
	max := float64(a.Cfg.Alerts.BackupMaxAgeHours)
	if a.Cfg.Backup.Enabled && st.BackupLastOK != "" && st.BackupAgeHours > max {
		warnings = append(warnings, fmt.Sprintf("no good backup for %.0f hours", st.BackupAgeHours))
	}
	if st.BackupState == "never" {
		warnings = append(warnings, "no backup yet")
	}
	if st.BackupState == "paused" {
		warnings = append(warnings, "backups paused")
	}
	if st.DataUsedPct >= a.Cfg.Alerts.DiskPct || st.MediaUsedPct >= a.Cfg.Alerts.DiskPct {
		warnings = append(warnings, "disk almost full")
	}
	if a.Cfg.Alerts.DriveTempC > 0 && st.DriveTempMax >= a.Cfg.Alerts.DriveTempC {
		warnings = append(warnings, fmt.Sprintf("drive at %d°C", st.DriveTempMax))
	}
	if st.AppsDown != "none" {
		warnings = append(warnings, "down: "+st.AppsDown)
	}
	if st.OnBattery == "ON" {
		warnings = append(warnings, "running on battery")
	}
	switch {
	case len(problems) > 0:
		return "problem", strings.Join(append(problems, warnings...), "; ")
	case len(warnings) > 0:
		return "warning", strings.Join(warnings, "; ")
	}
	return "ok", "all good"
}

// checkAlerts sends an event when a problem starts or clears (never repeats while it lasts).
func (a *Agent) checkAlerts(snap health.Snapshot, bs backup.Status) {
	a.mu.RLock()
	st := a.state
	a.mu.RUnlock()
	now := map[string]string{}
	if st.DrivesProblem == "ON" {
		now["drives"] = "Drive trouble: " + st.DrivesSummary + ". Check the backups and plan a replacement."
	}
	if st.BackupState == "failed" {
		now["backup"] = "Backup failed: " + bs.Message
	}
	if st.RestoreOK == "ON" {
		now["restore"] = "Restore test failed: " + bs.RestoreMessage
	}
	if a.Cfg.Backup.Enabled && st.BackupLastOK != "" && st.BackupAgeHours > float64(a.Cfg.Alerts.BackupMaxAgeHours) {
		now["backup_age"] = fmt.Sprintf("No good backup in %.0f hours.", st.BackupAgeHours)
	}
	if st.DataUsedPct >= a.Cfg.Alerts.DiskPct || st.MediaUsedPct >= a.Cfg.Alerts.DiskPct {
		now["disk"] = fmt.Sprintf("Disk almost full: %.0f GB free.", minNonZero(st.DataFreeGB, st.MediaFreeGB))
	}
	if st.AppsDown != "none" {
		now["apps"] = "Not running: " + st.AppsDown + "."
	}
	if st.OnBattery == "ON" {
		now["power"] = "Running on battery: the power may be out."
	}
	a.mu.Lock()
	prev := a.alerts
	a.alerts = now
	a.mu.Unlock()
	keys := make([]string, 0)
	for k := range now {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, was := prev[k]; !was {
			level := "warning"
			if k == "drives" || k == "backup" || k == "restore" {
				level = "error"
			}
			a.Event(k, level, now[k])
		}
	}
	for k := range prev {
		if _, still := now[k]; !still {
			a.Event(k, "ok", "Resolved: "+k)
		}
	}
}

// Event tells Home Assistant something happened: MQTT topic hemb/<id>/event (and the webhook if set).
func (a *Agent) Event(kind, level, message string) {
	log.Printf("event %s %s: %s", kind, level, message)
	body, _ := json.Marshal(map[string]string{"server": a.Cfg.ServerName, "event": kind, "level": level, "message": message,
		"time": time.Now().Format(time.RFC3339)})
	a.mqMu.Lock()
	if a.mq != nil {
		_ = a.mq.Publish(ha.Base(a.Cfg.ID())+"/event", body, false)
	}
	a.mqMu.Unlock()
	if u := a.Cfg.HA.WebhookURL; u != "" {
		go func() {
			cl := http.Client{Timeout: 10 * time.Second}
			if resp, err := cl.Post(u, "application/json", bytes.NewReader(body)); err == nil {
				resp.Body.Close()
			}
		}()
	}
}

func (a *Agent) scheduler(ctx context.Context) {
	c := a.Cfg
	if !c.Backup.Enabled {
		return
	}
	// a backup missed while the machine was off runs 10 minutes after start
	if bs := a.backup.Status(); !bs.Paused && (bs.LastOK.IsZero() || time.Since(bs.LastOK) > 26*time.Hour) {
		go func() {
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Minute):
				a.trigger <- "backup_missed"
			}
		}()
	}
	for {
		next := backup.NextRun(time.Now(), c.Backup.Time)
		timer := time.NewTimer(time.Until(next))
		var why string
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			why = "schedule"
		case why = <-a.trigger:
			timer.Stop()
		}
		switch why {
		case "restore_test_now":
			_ = a.backup.RestoreTest(ctx)
		case "drive_test_now":
			a.driveTest(ctx)
		default:
			if why != "backup_now" && a.backup.Status().Paused {
				continue
			}
			a.refreshSoon(ctx)
			if err := a.backup.Run(ctx, a.stopApps); err == nil {
				if d := c.Backup.RestoreTestDays; d > 0 {
					if last := a.backup.Status().LastRestoreTest; last.IsZero() || time.Since(last) > time.Duration(d)*24*time.Hour {
						_ = a.backup.RestoreTest(ctx)
					}
				}
			}
		}
		a.refresh(ctx)
	}
}

func (a *Agent) refreshSoon(ctx context.Context) {
	go func() { time.Sleep(time.Second); a.refresh(ctx) }()
}

// stopApps briefly stops the apps that keep databases, so the backup copies consistent files.
func (a *Agent) stopApps(stop bool) {
	var svcs []string
	for _, app := range a.Cfg.Apps {
		if app == "recipes" || app == "calendar" {
			svcs = append(svcs, servicesFor(app)...)
		}
	}
	if len(svcs) == 0 {
		return
	}
	verb := "start"
	if stop {
		verb = "stop"
	}
	args := append([]string{"compose", "--project-directory", a.Cfg.StackDir, "-p", Project, verb}, svcs...)
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		log.Printf("docker compose %s: %v %s", verb, err, out)
	}
}

func (a *Agent) driveTest(ctx context.Context) {
	a.mu.RLock()
	drives := a.snap.Drives
	a.mu.RUnlock()
	for _, d := range drives {
		_ = exec.CommandContext(ctx, "smartctl", "-t", "short", d.Device).Run()
	}
	a.Event("drive_test", "info", fmt.Sprintf("Short self-test started on %d drive(s); results show in a few minutes.", len(drives)))
}

func (a *Agent) mqttLoop(ctx context.Context) {
	c := a.Cfg
	id := c.ID()
	base := ha.Base(id)
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		cl, err := mqtt.Dial(ctx, mqtt.Options{
			Addr: mqtt.AddrFromURL(c.HA.MQTTURL), ClientID: "hemb-" + id,
			Username: c.HA.MQTTUser, Password: config.ReadSecret(c.HA.MQTTPasswordFile),
			WillTopic: base + "/availability", WillMsg: "offline",
		})
		if err != nil {
			log.Printf("mqtt: %v (retrying in %s)", err, backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 5*time.Minute {
				backoff *= 2
			}
			continue
		}
		backoff = 5 * time.Second
		log.Printf("mqtt: connected to %s", c.HA.MQTTURL)
		a.mqMu.Lock()
		a.mq = cl
		a.mqMu.Unlock()
		a.announce(cl)
		for name, topic := range ha.Commands(id) {
			name := name
			_ = cl.Subscribe(topic, func(_ string, p []byte) { a.command(name, strings.TrimSpace(string(p))) })
		}
		// Home Assistant restarted: announce again so the entities come back
		_ = cl.Subscribe(strings.TrimSuffix(c.HA.DiscoveryPrefix, "/")+"/status", func(_ string, p []byte) {
			if string(p) == "online" {
				time.Sleep(time.Duration(2+time.Now().UnixNano()%5) * time.Second)
				a.announce(cl)
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-cl.Done():
			log.Printf("mqtt: disconnected: %v", cl.Err())
		}
		a.mqMu.Lock()
		a.mq = nil
		a.mqMu.Unlock()
	}
}

func (a *Agent) announce(cl *mqtt.Client) {
	c := a.Cfg
	url := ""
	if c.Status.Listen != "" && c.ServerIP != "" {
		url = fmt.Sprintf("http://%s%s", c.ServerIP, portOf(c.Status.Listen))
	}
	dev := ha.Device{ID: c.ID(), Name: "HEMB " + c.ServerName, Model: fmt.Sprintf("%s · %s", c.Preset, a.Info.Arch), SW: a.Version, ConfigURL: url}
	for topic, payload := range ha.Discovery(c.HA.DiscoveryPrefix, dev, a.Info.Laptop) {
		_ = cl.Publish(topic, payload, true)
	}
	_ = cl.Publish(ha.Base(c.ID())+"/availability", []byte("online"), true)
	a.publishState()
}

func (a *Agent) publishState() {
	a.mu.RLock()
	b, _ := json.Marshal(a.state)
	a.mu.RUnlock()
	a.mqMu.Lock()
	defer a.mqMu.Unlock()
	if a.mq != nil {
		_ = a.mq.Publish(ha.Base(a.Cfg.ID())+"/state", b, true)
	}
}

// command handles a button or switch from Home Assistant (or the status page).
func (a *Agent) command(name, payload string) {
	log.Printf("command %s %s", name, payload)
	switch name {
	case "backup_paused":
		a.backup.SetPaused(payload == "ON")
		a.refreshSoon(context.Background())
	case "backup_now", "restore_test_now", "drive_test_now":
		select {
		case a.trigger <- name:
		default:
		}
	}
}

func (a *Agent) serve(ctx context.Context) {
	tpl := template.Must(template.New("s").Funcs(template.FuncMap{
		"ago": func(s string) string {
			t, err := time.Parse(time.RFC3339, s)
			if err != nil {
				return "never"
			}
			return humanAgo(time.Since(t))
		},
		"app": func(id string) string {
			if x, ok := catalog.AppByID(id); ok {
				return x.Name
			}
			return id
		},
		"port": func(id string) int {
			if x, ok := catalog.AppByID(id); ok {
				return x.Port
			}
			return 0
		},
	}).Parse(statusHTML))
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		a.mu.RLock()
		data := map[string]any{"Cfg": a.Cfg, "State": a.state, "Snap": a.snap, "Info": a.Info, "Version": a.Version,
			"Alerts": a.alerts, "Host": strings.Split(r.Host, ":")[0]}
		a.mu.RUnlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := tpl.Execute(w, data); err != nil {
			log.Printf("status page: %v", err)
		}
	})
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		a.mu.RLock()
		defer a.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"state": a.state, "health": a.snap, "backup": a.backup.Status(), "alerts": a.alerts})
	})
	mux.HandleFunc("/api/cmd/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/api/cmd/")
		if _, ok := ha.Commands(a.Cfg.ID())[name]; !ok {
			http.NotFound(w, r)
			return
		}
		payload := r.URL.Query().Get("v")
		a.command(name, payload)
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	srv := &http.Server{Addr: a.Cfg.Status.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	log.Printf("status page on %s", a.Cfg.Status.Listen)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Printf("status page: %v", err)
	}
}

// servicesFor maps a catalog app to its compose services.
func servicesFor(app string) []string {
	return map[string][]string{"media": {"jellyfin"}, "recipes": {"mealie"}, "calendar": {"radicale"},
		"sync": {"syncthing"}, "monitor": {"glances"}, "dashboard": {"homepage"}}[app]
}

func driveIssue(d health.Drive) string {
	switch {
	case !d.Passed:
		return "SMART health FAILED"
	case d.Pending > 0:
		return fmt.Sprintf("%d pending bad sectors", d.Pending)
	case d.Uncorrect > 0:
		return fmt.Sprintf("%d unreadable sectors", d.Uncorrect)
	default:
		return fmt.Sprintf("%d reallocated sectors", d.Reallocated)
	}
}

func humanAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%.0f h ago", d.Hours())
	}
	return fmt.Sprintf("%.0f days ago", d.Hours()/24)
}

func portOf(listen string) string {
	if i := strings.LastIndexByte(listen, ':'); i >= 0 {
		return listen[i:]
	}
	return ""
}

func minNonZero(a, b float64) float64 {
	if a == 0 || (b != 0 && b < a) {
		return b
	}
	return a
}

func round1(f float64) float64 { return float64(int64(f*10+0.5)) / 10 }
