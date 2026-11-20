package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
)

// Practices are the standard server practices people know from running Docker at home, as settings named after
// the practice (docs/practices.md). Every one is optional and has a safe default, so a config without this
// section means the defaults. More settings arrive here with the features that use them.
type Practices struct {
	// LogRotation caps each container's log. Docker's default json-file log grows without limit, and a full
	// disk is the most common way a home server stops. false turns it off.
	LogRotation *LogRotation `json:"log_rotation,omitempty"`
	// HABackup: before apply first changes Home Assistant on a day, HEMB has Home Assistant back itself up to its
	// own disk (once a day at most). false turns it off.
	HABackup *bool `json:"ha_backup,omitempty"`
}

// BackupHA: back up Home Assistant before apply changes it (on unless practices.ha_backup is false).
func (c Config) BackupHA() bool {
	return c.Practices == nil || c.Practices.HABackup == nil || *c.Practices.HABackup
}

// LogRotation is Docker's own max-size and max-file log options.
type LogRotation struct {
	Off     bool   `json:"-"`
	MaxSize string `json:"max_size,omitempty"` // like Docker's max-size: 10m, 500k, 1g
	MaxFile int    `json:"max_file,omitempty"` // how many files to keep, including the current one
}

// DefaultLogRotation is used when the config doesn't say: three files of 10 MB per container.
var DefaultLogRotation = LogRotation{MaxSize: "10m", MaxFile: 3}

// UnmarshalJSON takes false (off), true (the defaults) or {"max_size": "10m", "max_file": 3}.
func (l *LogRotation) UnmarshalJSON(b []byte) error {
	switch string(bytes.TrimSpace(b)) {
	case "false":
		*l = LogRotation{Off: true}
		return nil
	case "true", "null":
		*l = LogRotation{}
		return nil
	}
	type plain LogRotation
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var p plain
	if err := dec.Decode(&p); err != nil {
		return fmt.Errorf("log_rotation: false, true or {\"max_size\": \"10m\", \"max_file\": 3}: %w", err)
	}
	*l = LogRotation(p)
	return nil
}

func (l LogRotation) MarshalJSON() ([]byte, error) {
	if l.Off {
		return []byte("false"), nil
	}
	type plain LogRotation
	return json.Marshal(plain(l))
}

var logSize = regexp.MustCompile(`^[1-9][0-9]*[kmg]$`)

// Logs is the log rotation to apply: the size and file count, and whether it is on at all.
func (c Config) Logs() (maxSize string, maxFile int, on bool) {
	l := DefaultLogRotation
	if c.Practices != nil && c.Practices.LogRotation != nil {
		set := *c.Practices.LogRotation
		if set.Off {
			return "", 0, false
		}
		if set.MaxSize != "" {
			l.MaxSize = set.MaxSize
		}
		if set.MaxFile != 0 {
			l.MaxFile = set.MaxFile
		}
	}
	return l.MaxSize, l.MaxFile, true
}

func (p *Practices) validate() []string {
	var errs []string
	if p == nil || p.LogRotation == nil || p.LogRotation.Off {
		return nil
	}
	if s := p.LogRotation.MaxSize; s != "" && !logSize.MatchString(s) {
		errs = append(errs, "practices.log_rotation.max_size must be a number and k, m or g, like 10m (got "+s+")")
	}
	if n := p.LogRotation.MaxFile; n < 0 || n > 100 {
		errs = append(errs, fmt.Sprintf("practices.log_rotation.max_file must be between 1 and 100 (got %d)", n))
	}
	return errs
}
