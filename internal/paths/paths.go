// Package paths decides where HEMB keeps its config and its state on this machine, so the same binary
// works as a root service on a Linux server, as a normal user on a laptop, and on Windows.
//
// Config file, first match wins:
//  1. HEMB_CONFIG
//  2. hemb.json in the current folder (carry HEMB on a USB stick, or keep it in a project folder)
//  3. /etc/hemb/hemb.json on Linux, when running as root or when that file already exists
//  4. the user's config folder: ~/.config/hemb/hemb.json, %APPDATA%\hemb\hemb.json, ~/Library/Application Support/hemb
//
// State (events log, last apply) lives in /var/lib/hemb next to a /etc/hemb config, otherwise in a
// "state" folder beside the config file.
package paths

import (
	"os"
	"path/filepath"
	"runtime"
)

const (
	systemConfig = "/etc/hemb/hemb.json"
	systemState  = "/var/lib/hemb"
)

// Config returns the config file to use.
func Config() string {
	if p := os.Getenv("HEMB_CONFIG"); p != "" {
		return p
	}
	if fileExists("hemb.json") {
		if abs, err := filepath.Abs("hemb.json"); err == nil {
			return abs
		}
	}
	if runtime.GOOS == "linux" && (os.Geteuid() == 0 || fileExists(systemConfig)) {
		return systemConfig
	}
	if dir, err := os.UserConfigDir(); err == nil {
		return filepath.Join(dir, "hemb", "hemb.json")
	}
	return "hemb.json"
}

// State returns the folder for HEMB's own records, given the config file in use.
func State(config string) string {
	if filepath.ToSlash(config) == systemConfig {
		return systemState
	}
	return filepath.Join(filepath.Dir(config), "state")
}

// Resolve makes a path from the config file (like token_file) relative to the config's folder.
func Resolve(config, p string) string {
	if p == "" || filepath.IsAbs(p) || (len(p) > 0 && p[0] == '/') {
		return p
	}
	return filepath.Join(filepath.Dir(config), p)
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
