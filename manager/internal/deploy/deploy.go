// Package deploy turns the config into a running server. Every step checks first and only changes
// what's missing or different, so `hemb deploy` is safe to run again any time.
package deploy

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Bubbagum88/hemb-server/manager/internal/backup"
	"github.com/Bubbagum88/hemb-server/manager/internal/catalog"
	"github.com/Bubbagum88/hemb-server/manager/internal/config"
	"github.com/Bubbagum88/hemb-server/manager/internal/sysinfo"
)

type Prompter interface {
	Secret(label string) string
}

type Deployer struct {
	Cfg     config.Config
	Self    string // path of the running hemb binary (installed to /usr/local/bin)
	Out     io.Writer
	Ask     Prompter
	DryRun  bool // print what would happen, change nothing
	Version string
}

func (d *Deployer) say(format string, a ...any) { fmt.Fprintf(d.Out, "== "+format+"\n", a...) }
func (d *Deployer) note(format string, a ...any) {
	fmt.Fprintf(d.Out, "   "+format+"\n", a...)
}

func (d *Deployer) run(name string, args ...string) error {
	if d.DryRun {
		d.note("would run: %s %s", name, strings.Join(args, " "))
		return nil
	}
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v\n%s", name, strings.Join(args, " "), err, lastLines(string(out), 8))
	}
	return nil
}

// write puts content at path only if it differs; reports whether it changed.
func (d *Deployer) write(path, content string, mode os.FileMode) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && string(old) == content {
		return false, nil
	}
	if d.DryRun {
		d.note("would write %s", path)
		return true, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	tmp := path + ".hemb-tmp"
	if err := os.WriteFile(tmp, []byte(content), mode); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, path)
}

func (d *Deployer) Deploy() error {
	c := d.Cfg
	info := sysinfo.Read()
	if os.Geteuid() != 0 && !d.DryRun {
		return fmt.Errorf("run as root: sudo hemb deploy")
	}
	if !info.Debian {
		return fmt.Errorf("HEMB deploys on Debian-family systems (Debian, Ubuntu, OpenMediaVault, Raspberry Pi OS); this is %s", info.OS)
	}
	apps, err := catalog.Check(c.Apps)
	if err != nil {
		return err
	}
	d.say("HEMB %s deploying %q on %s (%s, %d MB RAM)", d.Version, c.Preset, c.ServerName, info.Arch, info.RAMMB)
	if need := catalog.MemMB(apps) + 600; info.RAMMB > 0 && need > info.RAMMB {
		d.note("warning: these apps typically need about %d MB with the system; this machine has %d MB", need, info.RAMMB)
	}

	steps := []struct {
		name string
		fn   func() error
	}{
		{"Packages", func() error { return d.packages(len(apps) > 0) }},
		{"Machine settings", func() error { return d.machine(info) }},
		{"Folders", d.folders},
		{"Apps", func() error { return d.stack(apps) }},
		{"Drive health checks (smartd)", d.smartd},
		{"Backups", d.backups},
		{"HEMB agent service", d.agentService},
		{"Starting apps", func() error { return d.compose(apps) }},
	}
	for _, s := range steps {
		d.say("%s", s.name)
		if err := s.fn(); err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
	}
	d.summary(apps, info)
	return nil
}

func (d *Deployer) packages(docker bool) error {
	pkgs := []string{"curl", "ca-certificates", "smartmontools", "restic", "openssl", "jq"}
	if d.Cfg.Backup.SMBShare != "" {
		pkgs = append(pkgs, "cifs-utils")
	}
	if has(d.Cfg.Apps, "calendar") {
		pkgs = append(pkgs, "apache2-utils") // htpasswd for the calendar login
	}
	var missing []string
	for _, p := range pkgs {
		if exec.Command("dpkg", "-s", p).Run() != nil {
			missing = append(missing, p)
		}
	}
	if docker && exec.Command("docker", "compose", "version").Run() != nil {
		missing = append(missing, "docker.io")
	}
	if len(missing) > 0 {
		d.note("installing %s", strings.Join(missing, " "))
		if err := d.run("apt-get", "update", "-qq"); err != nil {
			return err
		}
		if err := d.run("apt-get", append([]string{"install", "-y", "-qq"}, missing...)...); err != nil {
			return err
		}
	}
	if docker && exec.Command("docker", "compose", "version").Run() != nil && !d.DryRun {
		// Debian/Ubuntu name the Compose v2 plugin differently
		if d.run("apt-get", "install", "-y", "-qq", "docker-compose-v2") != nil {
			_ = d.run("apt-get", "install", "-y", "-qq", "docker-compose")
		}
		if exec.Command("docker", "compose", "version").Run() != nil {
			return fmt.Errorf("Docker Compose v2 isn't in this system's packages; install it from https://docs.docker.com/engine/install/ and run again")
		}
	}
	if docker {
		_ = d.run("systemctl", "enable", "--now", "docker")
	}
	_ = d.run("apt-get", "install", "-y", "-qq", "unattended-upgrades") // automatic security updates
	return nil
}

func (d *Deployer) machine(info sysinfo.Info) error {
	c := d.Cfg
	if info.Hostname != c.ServerName {
		if err := d.run("hostnamectl", "set-hostname", c.ServerName); err != nil {
			return err
		}
	}
	if c.TZ != "" {
		_ = d.run("timedatectl", "set-timezone", c.TZ)
	}
	if info.Laptop { // keep serving with the lid closed
		changed, err := d.write("/etc/systemd/logind.conf.d/hemb-lid.conf",
			"[Login]\nHandleLidSwitch=ignore\nHandleLidSwitchExternalPower=ignore\nHandleLidSwitchDocked=ignore\n", 0o644)
		if err != nil {
			return err
		}
		if changed {
			d.note("laptop: lid can be closed without sleeping")
			_ = d.run("systemctl", "restart", "systemd-logind")
		}
	}
	return nil
}

func (d *Deployer) folders() error {
	c := d.Cfg
	dirs := []string{c.StackDir, filepath.Join(c.DataDir, "cache", "jellyfin"), filepath.Join(c.DataDir, "radicale")}
	for _, s := range []string{"jellyfin", "mealie", "radicale", "syncthing", "homepage"} {
		dirs = append(dirs, filepath.Join(c.DataDir, "config", s))
	}
	for _, m := range []string{"movies", "tv", "music", "photos", "home-videos"} {
		dirs = append(dirs, filepath.Join(c.MediaDir, m))
	}
	for _, dir := range dirs {
		if d.DryRun {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if dir != c.StackDir {
			_ = os.Chown(dir, c.PUID, c.PGID)
		}
	}
	for _, p := range []string{c.DataDir, filepath.Join(c.DataDir, "config"), filepath.Join(c.DataDir, "cache"), c.MediaDir} {
		_ = os.Chown(p, c.PUID, c.PGID)
	}
	d.note("data: %s   media: %s (movies, tv, music, photos, home-videos)", c.DataDir, c.MediaDir)
	return nil
}

// Env renders the compose .env from the config.
func Env(c config.Config, apps []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# written by hemb deploy from %s: edit that file, not this one\n", config.DefaultPath)
	for _, kv := range [][2]string{
		{"SERVER_NAME", c.ServerName}, {"SERVER_IP", c.ServerIP}, {"TZ", c.TZ},
		{"PUID", fmt.Sprint(c.PUID)}, {"PGID", fmt.Sprint(c.PGID)},
		{"DATA_DIR", c.DataDir}, {"MEDIA_DIR", c.MediaDir},
		{"COMPOSE_PROFILES", strings.Join(apps, ",")},
	} {
		fmt.Fprintf(&b, "%s=%s\n", kv[0], kv[1])
	}
	return b.String()
}

func (d *Deployer) stack(apps []string) error {
	c := d.Cfg
	if _, err := d.write(filepath.Join(c.StackDir, "compose.yaml"), catalog.Compose, 0o644); err != nil {
		return err
	}
	if _, err := d.write(filepath.Join(c.StackDir, ".env"), Env(c, apps), 0o600); err != nil {
		return err
	}
	if has(apps, "calendar") {
		if _, err := d.write(filepath.Join(c.DataDir, "config", "radicale", "config"), catalog.RadicaleConf, 0o644); err != nil {
			return err
		}
		users := filepath.Join(c.DataDir, "config", "radicale", "users")
		if fi, err := os.Stat(users); (err != nil || fi.Size() == 0) && !d.DryRun {
			user := os.Getenv("SUDO_USER")
			if user == "" {
				user = "home"
			}
			pw := d.Ask.Secret(fmt.Sprintf("Choose a calendar password for %q", user))
			if pw == "" {
				return fmt.Errorf("a calendar password is needed")
			}
			cmd := exec.Command("htpasswd", "-B", "-i", "-c", users, user)
			cmd.Stdin = strings.NewReader(pw + "\n")
			if out, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("htpasswd: %v %s", err, out)
			}
			_ = os.Chown(users, c.PUID, c.PGID)
			d.note("calendar login: %s", user)
		}
	}
	d.note("apps: %s", strings.Join(names(apps), ", "))
	return nil
}

func (d *Deployer) smartd() error {
	conf := `# written by hemb deploy. Watch every drive; short self-test daily at 02:00, long test Saturdays at 03:00.
# HEMB's agent reads the results and reports them to Home Assistant.
DEVICESCAN -a -o on -S on -n standby,q -s (S/../.././02|L/../../6/03) -W 4,45,55
`
	changed, err := d.write("/etc/smartd.conf", conf, 0o644)
	if err != nil {
		return err
	}
	unit := "smartmontools"
	if exec.Command("systemctl", "cat", "smartd").Run() == nil {
		unit = "smartd"
	}
	_ = d.run("systemctl", "enable", "--now", unit)
	if changed {
		_ = d.run("systemctl", "restart", unit)
	}
	return nil
}

func (d *Deployer) backups() error {
	b := d.Cfg.Backup
	if !b.Enabled {
		d.note("backups are off in the config")
		return nil
	}
	if _, err := os.Stat(b.PasswordFile); err != nil && !d.DryRun {
		buf := make([]byte, 30)
		_, _ = rand.Read(buf)
		if err := os.MkdirAll(filepath.Dir(b.PasswordFile), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(b.PasswordFile, []byte(base64.StdEncoding.EncodeToString(buf)+"\n"), 0o600); err != nil {
			return err
		}
		d.note("!! made the backup password in %s", b.PasswordFile)
		d.note("!! copy it to a password manager now: without it the backups can never be restored")
	}
	if b.SMBShare != "" {
		if err := d.smbMount(); err != nil {
			return err
		}
	}
	if d.DryRun {
		return nil
	}
	r := backup.New(d.Cfg, backup.StatusFile)
	if err := r.Init(context.Background()); err != nil {
		d.note("backup target not ready yet (%v); the agent will report it until it is", err)
		return nil
	}
	d.note("backups go to %s daily at %s; included: %s", b.Repo, b.Time, strings.Join(r.Paths(), ", "))
	return nil
}

func (d *Deployer) smbMount() error {
	b := d.Cfg.Backup
	mnt := filepath.Dir(b.Repo)
	creds := "/etc/hemb/smb-credentials"
	if _, err := os.Stat(creds); err != nil && !d.DryRun {
		pw := d.Ask.Secret(fmt.Sprintf("Password for %s on %s", b.SMBUser, b.SMBShare))
		if _, err := d.write(creds, fmt.Sprintf("username=%s\npassword=%s\n", b.SMBUser, pw), 0o600); err != nil {
			return err
		}
	}
	fstab, _ := os.ReadFile("/etc/fstab")
	line := fmt.Sprintf("%s %s cifs credentials=%s,uid=0,gid=0,_netdev,nofail,x-systemd.automount 0 0", b.SMBShare, mnt, creds)
	if !strings.Contains(string(fstab), b.SMBShare+" ") {
		if d.DryRun {
			d.note("would add to /etc/fstab: %s", line)
			return nil
		}
		if err := os.MkdirAll(mnt, 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile("/etc/fstab", os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		fmt.Fprintf(f, "# hemb backup share\n%s\n", line)
		f.Close()
		_ = d.run("systemctl", "daemon-reload")
	}
	if err := d.run("mount", mnt); err != nil && !strings.Contains(err.Error(), "already mounted") {
		d.note("share not reachable right now; it mounts on its own when it is")
	}
	return nil
}

const agentUnit = `[Unit]
Description=HEMB agent: backups, health monitoring, Home Assistant link
After=network-online.target docker.service
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/hemb agent
Restart=always
RestartSec=10
Nice=5

[Install]
WantedBy=multi-user.target
`

func (d *Deployer) agentService() error {
	if !d.DryRun && d.Self != "/usr/local/bin/hemb" {
		if err := copyFile(d.Self, "/usr/local/bin/hemb", 0o755); err != nil {
			return err
		}
	}
	changed, err := d.write("/etc/systemd/system/hemb-agent.service", agentUnit, 0o644)
	if err != nil {
		return err
	}
	if changed {
		_ = d.run("systemctl", "daemon-reload")
	}
	_ = d.run("systemctl", "enable", "hemb-agent")
	return d.run("systemctl", "restart", "hemb-agent")
}

func (d *Deployer) compose(apps []string) error {
	if len(apps) == 0 {
		d.note("no apps chosen")
		return nil
	}
	base := []string{"compose", "--project-directory", d.Cfg.StackDir, "-p", "hemb"}
	d.note("downloading app images (the first time can take a while)")
	if err := d.run("docker", append(base, "pull", "-q")...); err != nil {
		return err
	}
	return d.run("docker", append(base, "up", "-d", "--remove-orphans")...)
}

func (d *Deployer) summary(apps []string, info sysinfo.Info) {
	c := d.Cfg
	host := c.ServerIP
	if host == "" {
		host = c.ServerName
	}
	fmt.Fprintf(d.Out, "\nDone. On your network:\n")
	for _, id := range apps {
		if a, ok := catalog.AppByID(id); ok && a.Port > 0 {
			fmt.Fprintf(d.Out, "  %-10s http://%s:%d   %s\n", a.Name, host, a.Port, a.What)
		}
	}
	if c.Status.Listen != "" {
		fmt.Fprintf(d.Out, "  %-10s http://%s%s   backups, drives, apps at a glance\n", "HEMB", host, listenPort(c.Status.Listen))
	}
	if has(apps, "recipes") {
		fmt.Fprintf(d.Out, "\nMealie's first login is changeme@example.com / MyPassword: change it right away.\n")
	}
	if c.HA.MQTTURL == "" {
		fmt.Fprintf(d.Out, "Home Assistant: not linked yet. Add Mosquitto in HA, then run: sudo hemb setup ha\n")
	} else {
		fmt.Fprintf(d.Out, "Home Assistant: look for the device \"HEMB %s\" under Settings > Devices & services > MQTT.\n", c.ServerName)
	}
	fmt.Fprintf(d.Out, "Check anytime: hemb status\n")
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func names(apps []string) []string {
	var out []string
	for _, id := range apps {
		if a, ok := catalog.AppByID(id); ok {
			out = append(out, a.Name)
		}
	}
	return out
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".hemb-tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func lastLines(s string, n int) string {
	var lines []string
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func listenPort(l string) string {
	if i := strings.LastIndexByte(l, ':'); i >= 0 {
		return l[i:]
	}
	return ""
}
