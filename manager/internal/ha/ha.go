// Package ha publishes HEMB to Home Assistant with MQTT discovery: every value appears in HA as a
// sensor on its own (no YAML), grouped under one device per server, plus buttons and a switch HA
// (and voice assistants through it) can use.
package ha

import (
	"encoding/json"
	"fmt"
	"strings"
)

// State is the single JSON document published to <base>/state; every entity reads one field of it.
type State struct {
	Status         string  `json:"status"` // ok, warning, problem
	Summary        string  `json:"summary"`
	BackupState    string  `json:"backup_state"` // ok, failed, running, never, paused
	BackupLast     string  `json:"backup_last"`
	BackupLastOK   string  `json:"backup_last_ok"`
	BackupAgeHours float64 `json:"backup_age_hours"`
	BackupAdded    float64 `json:"backup_added_mb"`
	BackupSize     float64 `json:"backup_size_gb"`
	BackupMessage  string  `json:"backup_message"`
	BackupTarget   string  `json:"backup_target"` // ON/OFF
	BackupPaused   string  `json:"backup_paused"` // ON/OFF
	RestoreTest    string  `json:"restore_test"`
	RestoreOK      string  `json:"restore_ok"` // ON = problem (binary_sensor device_class problem)
	RestoreMessage string  `json:"restore_message"`
	NextBackup     string  `json:"next_backup"`
	DrivesProblem  string  `json:"drives_problem"` // ON/OFF
	DrivesSummary  string  `json:"drives_summary"`
	DriveTempMax   int     `json:"drive_temp_max"`
	DataFreeGB     float64 `json:"data_free_gb"`
	DataUsedPct    float64 `json:"data_used_pct"`
	MediaFreeGB    float64 `json:"media_free_gb"`
	MediaUsedPct   float64 `json:"media_used_pct"`
	CPUPct         float64 `json:"cpu_pct"`
	MemUsedPct     float64 `json:"mem_used_pct"`
	Load1          float64 `json:"load1"`
	UptimeHours    float64 `json:"uptime_hours"`
	AppsRunning    int     `json:"apps_running"`
	AppsTotal      int     `json:"apps_total"`
	AppsDown       string  `json:"apps_down"`
	Battery        *int    `json:"battery,omitempty"`
	OnBattery      string  `json:"on_battery"` // ON/OFF
}

type Entity struct {
	Component string // sensor, binary_sensor, button, switch
	Key       string
	Name      string
	Extra     map[string]any
}

// Entities lists everything HEMB shows in Home Assistant.
func Entities(hasBattery bool) []Entity {
	s := func(key, name string, extra map[string]any) Entity { return Entity{"sensor", key, name, extra} }
	b := func(key, name string, extra map[string]any) Entity { return Entity{"binary_sensor", key, name, extra} }
	m := func(kv ...any) map[string]any {
		out := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			out[kv[i].(string)] = kv[i+1]
		}
		return out
	}
	list := []Entity{
		s("status", "Status", m("icon", "mdi:server")),
		s("summary", "Summary", m("icon", "mdi:text-box-outline")),
		s("backup_state", "Backup", m("icon", "mdi:backup-restore")),
		s("backup_last_ok", "Last good backup", m("device_class", "timestamp")),
		s("backup_age_hours", "Backup age", m("unit_of_measurement", "h", "state_class", "measurement", "icon", "mdi:clock-outline")),
		s("backup_added_mb", "Backup added", m("unit_of_measurement", "MB", "icon", "mdi:plus-box-outline")),
		s("backup_size_gb", "Backed-up data", m("unit_of_measurement", "GB", "icon", "mdi:database")),
		s("backup_message", "Backup message", m("icon", "mdi:message-text-outline", "entity_category", "diagnostic")),
		s("next_backup", "Next backup", m("device_class", "timestamp")),
		b("backup_target", "Backup target reachable", m("device_class", "connectivity")),
		s("restore_test", "Last restore test", m("device_class", "timestamp", "entity_category", "diagnostic")),
		b("restore_ok", "Restore test problem", m("device_class", "problem")),
		s("restore_message", "Restore test message", m("entity_category", "diagnostic")),
		b("drives_problem", "Drive health problem", m("device_class", "problem")),
		s("drives_summary", "Drives", m("icon", "mdi:harddisk")),
		s("drive_temp_max", "Hottest drive", m("device_class", "temperature", "unit_of_measurement", "°C", "state_class", "measurement")),
		s("data_free_gb", "Data free", m("unit_of_measurement", "GB", "device_class", "data_size", "state_class", "measurement")),
		s("data_used_pct", "Data used", m("unit_of_measurement", "%", "state_class", "measurement", "icon", "mdi:harddisk")),
		s("media_free_gb", "Media free", m("unit_of_measurement", "GB", "device_class", "data_size", "state_class", "measurement")),
		s("media_used_pct", "Media used", m("unit_of_measurement", "%", "state_class", "measurement", "icon", "mdi:filmstrip-box-multiple")),
		s("cpu_pct", "CPU", m("unit_of_measurement", "%", "state_class", "measurement", "icon", "mdi:cpu-64-bit")),
		s("mem_used_pct", "Memory used", m("unit_of_measurement", "%", "state_class", "measurement", "icon", "mdi:memory")),
		s("load1", "Load", m("state_class", "measurement", "entity_category", "diagnostic")),
		s("uptime_hours", "Uptime", m("unit_of_measurement", "h", "state_class", "measurement", "entity_category", "diagnostic")),
		s("apps_running", "Apps running", m("icon", "mdi:apps", "state_class", "measurement")),
		s("apps_down", "Apps down", m("icon", "mdi:alert-circle-outline")),
	}
	if hasBattery {
		list = append(list,
			s("battery", "Battery", m("device_class", "battery", "unit_of_measurement", "%", "state_class", "measurement")),
			b("on_battery", "On battery (power out?)", m("device_class", "problem")))
	}
	list = append(list,
		Entity{"button", "backup_now", "Back up now", m("icon", "mdi:backup-restore")},
		Entity{"button", "restore_test_now", "Test a restore", m("icon", "mdi:file-check-outline")},
		Entity{"button", "drive_test_now", "Test drives (short)", m("icon", "mdi:harddisk", "entity_category", "config")},
		Entity{"switch", "backup_paused", "Pause backups", m("icon", "mdi:pause-circle-outline")},
	)
	return list
}

type Device struct {
	ID, Name, Model, SW, ConfigURL string
}

func Base(id string) string { return "hemb/" + id }

// Discovery returns (topic, payload) pairs announcing every entity to Home Assistant.
func Discovery(prefix string, d Device, hasBattery bool) map[string][]byte {
	out := map[string][]byte{}
	base := Base(d.ID)
	dev := map[string]any{"identifiers": []string{"hemb_" + d.ID}, "name": d.Name, "manufacturer": "HEMB",
		"model": d.Model, "sw_version": d.SW}
	if d.ConfigURL != "" {
		dev["configuration_url"] = d.ConfigURL
	}
	for _, e := range Entities(hasBattery) {
		uid := "hemb_" + d.ID + "_" + e.Key
		p := map[string]any{"name": e.Name, "unique_id": uid, "default_entity_id": e.Component + ".hemb_" + d.ID + "_" + e.Key,
			"device": dev, "availability_topic": base + "/availability"}
		switch e.Component {
		case "sensor":
			p["state_topic"] = base + "/state"
			p["value_template"] = fmt.Sprintf("{{ value_json.%s }}", e.Key)
			if e.Extra["device_class"] == "timestamp" { // empty until the first run: show as unknown
				p["value_template"] = fmt.Sprintf("{{ value_json.%s if value_json.%s else None }}", e.Key, e.Key)
			}
		case "binary_sensor":
			p["state_topic"] = base + "/state"
			p["value_template"] = fmt.Sprintf("{{ value_json.%s }}", e.Key)
			p["payload_on"], p["payload_off"] = "ON", "OFF"
		case "button":
			p["command_topic"] = base + "/cmd/" + e.Key
			p["payload_press"] = "PRESS"
		case "switch":
			p["state_topic"] = base + "/state"
			p["value_template"] = fmt.Sprintf("{{ value_json.%s }}", e.Key)
			p["command_topic"] = base + "/cmd/" + e.Key
			p["payload_on"], p["payload_off"] = "ON", "OFF"
		}
		for k, v := range e.Extra {
			p[k] = v
		}
		b, _ := json.Marshal(p)
		out[fmt.Sprintf("%s/%s/hemb_%s/%s/config", strings.TrimSuffix(prefix, "/"), e.Component, d.ID, e.Key)] = b
	}
	return out
}

// Commands are the topics HEMB listens on, keyed by command name.
func Commands(id string) map[string]string {
	base := Base(id)
	return map[string]string{
		"backup_now":       base + "/cmd/backup_now",
		"restore_test_now": base + "/cmd/restore_test_now",
		"drive_test_now":   base + "/cmd/drive_test_now",
		"backup_paused":    base + "/cmd/backup_paused",
	}
}

func OnOff(b bool) string {
	if b {
		return "ON"
	}
	return "OFF"
}
