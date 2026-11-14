// Package config is HEMB's one settings file (/etc/hemb/hemb.json). Everything machine-specific lives here;
// `hemb setup` writes it, `hemb deploy` and `hemb agent` read it.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const DefaultPath = "/etc/hemb/hemb.json"

type Config struct {
	ServerName string   `json:"server_name"`
	ServerIP   string   `json:"server_ip"`
	TZ         string   `json:"tz"`
	PUID       int      `json:"puid"`
	PGID       int      `json:"pgid"`
	DataDir    string   `json:"data_dir"`  // app settings, databases, calendars
	MediaDir   string   `json:"media_dir"` // movies, tv, music, photos, home-videos
	StackDir   string   `json:"stack_dir"` // where the rendered compose files live
	Preset     string   `json:"preset"`
	Apps       []string `json:"apps"` // catalog app ids (compose profiles)
	Backup     Backup   `json:"backup"`
	HA         HA       `json:"home_assistant"`
	Alerts     Alerts   `json:"alerts"`
	Status     Status   `json:"status_page"`
}

type Backup struct {
	Enabled         bool     `json:"enabled"`
	Repo            string   `json:"repo"`          // restic repository: /path, sftp:user@host:/path, ...
	PasswordFile    string   `json:"password_file"` // keep a copy somewhere safe: without it nothing restores
	Media           []string `json:"media"`         // media folders included (music, photos, home-videos...)
	Time            string   `json:"time"`          // daily, HH:MM local
	KeepDaily       int      `json:"keep_daily"`
	KeepWeekly      int      `json:"keep_weekly"`
	KeepMonthly     int      `json:"keep_monthly"`
	RestoreTestDays int      `json:"restore_test_days"`   // restore a sample and compare it, every N days (0: never)
	SMBShare        string   `json:"smb_share,omitempty"` // //host/share mounted at the repo's parent folder
	SMBUser         string   `json:"smb_user,omitempty"`
}

type HA struct {
	MQTTURL          string `json:"mqtt_url"` // tcp://homeassistant.local:1883 (empty: no MQTT)
	MQTTUser         string `json:"mqtt_user"`
	MQTTPasswordFile string `json:"mqtt_password_file"`
	DiscoveryPrefix  string `json:"discovery_prefix"`
	WebhookURL       string `json:"webhook_url,omitempty"` // optional: also POST alerts here
}

type Alerts struct {
	DiskPct           float64 `json:"disk_pct"`
	DriveTempC        int     `json:"drive_temp_c"`
	BackupMaxAgeHours int     `json:"backup_max_age_hours"`
}

type Status struct {
	Listen string `json:"listen"` // built-in status page, e.g. ":8780" (empty: off)
}

func Default() Config {
	host, _ := os.Hostname()
	return Config{
		ServerName: host, TZ: "America/Chicago", PUID: 1000, PGID: 1000,
		DataDir: "/srv/hemb", MediaDir: "/srv/hemb/media", StackDir: "/opt/hemb/stack",
		Preset: "family-hub",
		Backup: Backup{
			Enabled: true, Repo: "/mnt/backup/hemb", PasswordFile: "/etc/hemb/restic-password",
			Media: []string{"music", "photos", "home-videos"}, Time: "03:30",
			KeepDaily: 7, KeepWeekly: 4, KeepMonthly: 6, RestoreTestDays: 7,
		},
		HA:     HA{DiscoveryPrefix: "homeassistant", MQTTPasswordFile: "/etc/hemb/mqtt-password"},
		Alerts: Alerts{DiskPct: 90, DriveTempC: 55, BackupMaxAgeHours: 36},
		Status: Status{Listen: ":8780"},
	}
}

func Load(path string) (Config, error) {
	c := Default()
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, c.Validate()
}

func (c Config) Save(path string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path) // never leave a half-written config
}

// ID is a stable, MQTT/HA-safe id for this server.
func (c Config) ID() string {
	var b strings.Builder
	for _, r := range strings.ToLower(c.ServerName) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "hemb"
	}
	return b.String()
}

func (c Config) Validate() error {
	var errs []string
	if c.ServerName == "" {
		errs = append(errs, "server_name is empty")
	}
	for name, p := range map[string]string{"data_dir": c.DataDir, "media_dir": c.MediaDir, "stack_dir": c.StackDir} {
		if !filepath.IsAbs(p) {
			errs = append(errs, name+" must be an absolute path")
		}
	}
	if c.Backup.Enabled {
		if c.Backup.Repo == "" {
			errs = append(errs, "backup.repo is empty")
		}
		if _, _, ok := ParseHHMM(c.Backup.Time); !ok {
			errs = append(errs, "backup.time must be HH:MM")
		}
	}
	if c.HA.MQTTURL != "" && !strings.HasPrefix(c.HA.MQTTURL, "tcp://") {
		errs = append(errs, "home_assistant.mqtt_url must start with tcp://")
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func ParseHHMM(s string) (h, m int, ok bool) {
	if _, err := fmt.Sscanf(s, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

func ReadSecret(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
