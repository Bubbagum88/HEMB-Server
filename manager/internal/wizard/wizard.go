// Package wizard is `hemb setup`: a few plain questions with sensible defaults, checked against what
// the machine can actually run, ending in one config file.
package wizard

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"

	"github.com/Bubbagum88/hemb-server/manager/internal/catalog"
	"github.com/Bubbagum88/hemb-server/manager/internal/config"
	"github.com/Bubbagum88/hemb-server/manager/internal/sysinfo"
)

type Wizard struct {
	In  *bufio.Reader
	Out io.Writer
}

func New(in io.Reader, out io.Writer) *Wizard { return &Wizard{In: bufio.NewReader(in), Out: out} }

func (w *Wizard) p(format string, a ...any) { fmt.Fprintf(w.Out, format, a...) }

// Ask shows a question with a default; Enter keeps the default.
func (w *Wizard) Ask(q, def string) string {
	if def != "" {
		w.p("%s [%s]: ", q, def)
	} else {
		w.p("%s: ", q)
	}
	line, _ := w.In.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return def
	}
	return line
}

func (w *Wizard) YesNo(q string, def bool) bool {
	d := "y/N"
	if def {
		d = "Y/n"
	}
	for {
		a := strings.ToLower(w.Ask(q+" ("+d+")", ""))
		switch {
		case a == "":
			return def
		case strings.HasPrefix(a, "y"):
			return true
		case strings.HasPrefix(a, "n"):
			return false
		}
	}
}

// Choose shows numbered options and returns the chosen index.
func (w *Wizard) Choose(q string, options []string, def int) int {
	w.p("%s\n", q)
	for i, o := range options {
		w.p("  %d) %s\n", i+1, o)
	}
	for {
		a := w.Ask("Choose", strconv.Itoa(def+1))
		n, err := strconv.Atoi(a)
		if err == nil && n >= 1 && n <= len(options) {
			return n - 1
		}
	}
}

// Secret reads a password without showing it.
func (w *Wizard) Secret(label string) string {
	w.p("%s: ", label)
	if f, ok := w.In.Buffered(), true; ok && f == 0 && isTerminal() {
		_ = exec.Command("stty", "-F", "/dev/tty", "-echo").Run()
		defer func() { _ = exec.Command("stty", "-F", "/dev/tty", "echo").Run(); w.p("\n") }()
	}
	line, _ := w.In.ReadString('\n')
	return strings.TrimSpace(line)
}

func isTerminal() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// Run asks everything and returns the config (not saved yet).
func (w *Wizard) Run(start config.Config) config.Config {
	c := start
	info := sysinfo.Read()
	w.p("\nHEMB setup: Home Entertainment, Media and Backup server\n")
	w.p("This machine: %s, %d cores, %d MB RAM, %s, %s\n", info.CPUModel, info.Cores, info.RAMMB, info.Arch, info.OS)
	if !info.Debian {
		w.p("Note: deploying needs a Debian-family system (Debian, Ubuntu, OpenMediaVault, Raspberry Pi OS).\n")
	}
	w.p("Press Enter to keep the value in [brackets].\n\n")

	// --- what this server does
	var opts []string
	var presets []catalog.Preset
	def := 0
	for _, p := range catalog.Presets {
		label := fmt.Sprintf("%-13s %s", p.Name, p.What)
		if p.MinRAMMB > 0 && info.RAMMB > 0 && info.RAMMB < p.MinRAMMB {
			label += fmt.Sprintf("  (needs ~%d MB RAM: tight here)", p.MinRAMMB)
		}
		if p.ID == c.Preset {
			def = len(opts)
		}
		opts = append(opts, label)
		presets = append(presets, p)
	}
	chosen := presets[w.Choose("What should this server do?", opts, def)]
	c.Preset = chosen.ID
	if chosen.ID == "custom" {
		c.Apps = nil
		for _, a := range catalog.Apps {
			if w.YesNo(fmt.Sprintf("  %s (%s, ~%d MB)?", a.Name, a.What, a.MemMB), contains(start.Apps, a.ID)) {
				c.Apps = append(c.Apps, a.ID)
			}
		}
	} else {
		c.Apps = chosen.Apps
	}
	if mem := catalog.MemMB(c.Apps) + 600; info.RAMMB > 0 && mem > info.RAMMB {
		w.p("Heads up: these apps typically need about %d MB including the system; this machine has %d MB.\n", mem, info.RAMMB)
	}
	if contains(c.Apps, "media") && info.Arch == "amd64" && !info.X86V2() {
		w.p("Note: this CPU is too old to convert video on the fly. Jellyfin will play files as-is, so keep videos\n")
		w.p("      in H.264/AAC .mp4 (1080p or lower) with .srt subtitles. See docs/video-prep.md.\n")
	}

	// --- this machine
	w.p("\n")
	c.ServerName = w.Ask("Server name", c.ServerName)
	if c.ServerIP == "" {
		c.ServerIP = guessIP()
	}
	c.ServerIP = w.Ask("Its address on your network (reserve it in your router)", c.ServerIP)
	c.TZ = w.Ask("Time zone", c.TZ)
	if u := os.Getenv("SUDO_USER"); u != "" {
		if uu, err := user.Lookup(u); err == nil {
			c.PUID, _ = strconv.Atoi(uu.Uid)
			c.PGID, _ = strconv.Atoi(uu.Gid)
		}
	}
	c.DataDir = w.Ask("Folder for app settings and databases", c.DataDir)
	if strings.HasPrefix(start.MediaDir, start.DataDir) || start.MediaDir == "" {
		c.MediaDir = c.DataDir + "/media"
	}
	c.MediaDir = w.Ask("Folder for movies, TV, music, photos and home videos", c.MediaDir)

	// --- backups
	w.p("\n")
	c.Backup.Enabled = w.YesNo("Back up the important media every night?", c.Backup.Enabled)
	if c.Backup.Enabled {
		w.setupBackup(&c)
	}

	// --- Home Assistant
	w.p("\n")
	if w.YesNo("Link to Home Assistant (needs the Mosquitto add-on in HA)?", c.HA.MQTTURL != "") {
		w.SetupHA(&c)
	} else {
		c.HA.MQTTURL = ""
	}
	return c
}

func (w *Wizard) setupBackup(c *config.Config) {
	b := &c.Backup
	kinds := []string{
		"A shared folder on another computer (Windows share / SMB)",
		"A USB drive or another drive in this machine",
		"Another Linux machine over SSH (sftp)",
	}
	def := 1
	if b.SMBShare != "" {
		def = 0
	} else if strings.HasPrefix(b.Repo, "sftp:") {
		def = 2
	}
	switch w.Choose("Where should the backups go? (never the same drive as the media)", kinds, def) {
	case 0:
		share := w.Ask(`  Share, like //192.168.1.222/HEMB-Backup`, b.SMBShare)
		b.SMBShare = strings.ReplaceAll(share, `\`, "/")
		b.SMBUser = w.Ask("  Username on that computer", b.SMBUser)
		b.Repo = "/mnt/hemb-backup/" + c.ID()
	case 1:
		b.SMBShare, b.SMBUser = "", ""
		b.Repo = w.Ask("  Folder on the drive (for USB, its mount point plus a folder)", nonSFTP(b.Repo, "/mnt/usb-backup/hemb"))
	case 2:
		b.SMBShare, b.SMBUser = "", ""
		b.Repo = w.Ask("  sftp:user@host:/path", ifSFTP(b.Repo, "sftp:isaac@192.168.1.10:/srv/backups/hemb"))
		w.p("  (set up an SSH key for root to that host first: sudo ssh-copy-id user@host)\n")
	}
	var all []string
	for _, m := range []string{"photos", "home-videos", "music", "movies", "tv"} {
		def := contains(b.Media, m)
		note := ""
		if m == "movies" || m == "tv" {
			note = " (large; usually re-rippable)"
		}
		if w.YesNo(fmt.Sprintf("  Include %s%s?", m, note), def) {
			all = append(all, m)
		}
	}
	b.Media = all
	b.Time = w.Ask("  Time of day (24-hour)", b.Time)
}

// SetupHA asks for the MQTT broker details (Home Assistant's Mosquitto add-on).
func (w *Wizard) SetupHA(c *config.Config) {
	w.p("In Home Assistant: Settings > Add-ons (or Apps) > Mosquitto broker > Install and Start, then make a\n")
	w.p("user for HEMB under Settings > People > Users (e.g. 'hemb'). HA finds the broker on its own.\n")
	def := c.HA.MQTTURL
	if def == "" {
		def = "tcp://homeassistant.local:1883"
	}
	c.HA.MQTTURL = w.Ask("Broker address", def)
	if !strings.HasPrefix(c.HA.MQTTURL, "tcp://") {
		c.HA.MQTTURL = "tcp://" + c.HA.MQTTURL
	}
	c.HA.MQTTUser = w.Ask("MQTT username", firstNonEmpty(c.HA.MQTTUser, "hemb"))
	if pw := w.Secret("MQTT password (Enter keeps the saved one)"); pw != "" {
		_ = os.MkdirAll("/etc/hemb", 0o700)
		if err := os.WriteFile(c.HA.MQTTPasswordFile, []byte(pw+"\n"), 0o600); err != nil {
			w.p("could not save the password to %s: %v\n", c.HA.MQTTPasswordFile, err)
		}
	}
}

func guessIP() string {
	conn, err := net.Dial("udp", "192.0.2.1:9") // no packets sent: just picks the outgoing interface
	if err != nil {
		return ""
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

func nonSFTP(repo, def string) string {
	if repo == "" || strings.HasPrefix(repo, "sftp:") || strings.HasPrefix(repo, "/mnt/hemb-backup/") {
		return def
	}
	return repo
}

func ifSFTP(repo, def string) string {
	if strings.HasPrefix(repo, "sftp:") {
		return repo
	}
	return def
}
