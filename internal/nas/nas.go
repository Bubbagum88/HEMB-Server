// Package nas knows the NAS systems people run Docker on: how to tell which one this is, where its folders go, who
// owns the files there, and what the system doesn't let HEMB do. Detection is a hint for setup's first step; the
// person says what it is.
package nas

import (
	"bufio"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// The names setup offers (config.Home.PlatformDetail).
const (
	Synology = "Synology"
	QNAP     = "QNAP"
	TrueNAS  = "TrueNAS SCALE"
	Unraid   = "Unraid"
	OMV      = "OpenMediaVault"
)

// Detect says which NAS system root belongs to ("" when it's none HEMB knows).
func Detect(root string) string {
	at := func(p string) bool { _, err := os.Stat(filepath.Join(root, p)); return err == nil }
	switch {
	case at("etc/unraid-version"):
		return Unraid
	case at("etc/synoinfo.conf") || at("etc.defaults/synoinfo.conf"):
		return Synology
	case at("etc/config/uLinux.conf"):
		return QNAP
	case at("usr/bin/midclt"):
		return TrueNAS
	case at("etc/openmediavault/config.xml"):
		return OMV
	}
	return ""
}

// Preset is how HEMB should be set up on a NAS: suggestions the person can change.
type Preset struct {
	Name     string `json:"name"`
	DataDir  string `json:"data_dir"`
	MediaDir string `json:"media_dir"`
	StackDir string `json:"stack_dir"`
	PUID     int    `json:"puid"`
	PGID     int    `json:"pgid"`
	Owner    string `json:"owner"` // whose numbers those are, in words
	// Appliance: the system belongs to its maker. HEMB can't install packages or mount shares there, and what's
	// outside its data folders can be gone after an update (or, on some, a restart).
	Appliance bool     `json:"appliance"`
	Notes     []string `json:"notes"`
}

// For is the preset for one of the names above, with the folders that are there. ok is false for any other name.
func For(name, root, configPath string) (p Preset, ok bool) {
	p = Preset{Name: name, Appliance: true}
	var base, forgets string
	switch name {
	case Unraid:
		base, p.DataDir, p.MediaDir = "/mnt/user", "/mnt/user/appdata/hemb", "/mnt/user/media"
		p.PUID, p.PGID, p.Owner = 99, 100, "nobody and users, which Unraid's own apps use"
		forgets = "Unraid forgets at every restart"
		p.Notes = []string{"Start the array first: the folders under /mnt/user are only there while it runs."}
	case Synology:
		base = first(root, "/volume[0-9]*", "/volume1")
		p.DataDir, p.MediaDir = base+"/docker/hemb", base+"/media"
		p.PUID, p.PGID, p.Owner = user(root, 1026), 100, "the first person's account and the group users"
		forgets = "a DSM update can reset"
		p.Notes = []string{"DSM itself uses ports 80, 443, 5000 and 5001.", "Install Container Manager from the Package Center first: it brings Docker."}
	case TrueNAS:
		base = first(root, "/mnt/[^.]*", "/mnt/tank")
		p.DataDir, p.MediaDir = base+"/apps/hemb", base+"/media"
		p.PUID, p.PGID, p.Owner = 568, 568, "apps, the account TrueNAS makes for this"
		forgets = "a TrueNAS update replaces"
		p.Notes = []string{"TrueNAS's own page uses ports 80 and 443.", "Make a dataset for each of the two folders on TrueNAS's Datasets page first, and give the apps account access to them.", "Turn on Apps in TrueNAS and pick a pool for it first: that starts Docker."}
	case QNAP:
		base, p.DataDir, p.MediaDir = "/share", "/share/Container/hemb", "/share/Multimedia"
		p.PUID, p.PGID, p.Owner = user(root, 1000), 100, "the first person's account and the group everyone"
		forgets = "QTS forgets at every restart"
		p.Notes = []string{"QTS itself uses ports 443 and 8080.", "Install Container Station from the App Center first: it brings Docker."}
	case OMV:
		p.Appliance = false // Debian underneath: everything HEMB does on a computer works
		base = first(root, "/srv/dev-disk-by-*", "")
		p.DataDir, p.MediaDir = base+"/hemb", base+"/media"
		if base == "" {
			p.DataDir, p.MediaDir = "/srv/hemb", "/srv/hemb/media"
			p.Notes = []string{"No data drive is mounted yet. Mount one on OpenMediaVault's File Systems page, then pick this again."}
		}
		p.PUID, p.PGID, p.Owner = user(root, 1000), 100, "the first person's account and the group users"
	default:
		return Preset{}, false
	}
	p.StackDir = path.Join(p.DataDir, "stack")
	if p.Appliance && !strings.HasPrefix(filepath.ToSlash(configPath), base+"/") {
		p.Notes = append(p.Notes, "HEMB keeps its own setup in "+filepath.Dir(configPath)+", which "+forgets+". Start it with HEMB_CONFIG="+p.DataDir+"/config/hemb.json so it stays on your drives.")
	}
	return p, true
}

// first is the first folder that matches a pattern, by name, or def.
func first(root, pattern, def string) string {
	found, _ := filepath.Glob(filepath.Join(root, pattern))
	sort.Strings(found)
	for _, f := range found {
		if st, err := os.Stat(f); err == nil && st.IsDir() {
			rel, err := filepath.Rel(root, f)
			if err == nil {
				return "/" + filepath.ToSlash(rel)
			}
		}
	}
	return def
}

// user is the lowest account number from min on: the first account a person made on this system.
func user(root string, min int) int {
	f, err := os.Open(filepath.Join(root, "etc/passwd"))
	if err != nil {
		return min
	}
	defer f.Close()
	low := 0
	for sc := bufio.NewScanner(f); sc.Scan(); {
		fs := strings.Split(sc.Text(), ":")
		if len(fs) < 3 {
			continue
		}
		if id, err := strconv.Atoi(fs[2]); err == nil && id >= min && id < 60000 && (low == 0 || id < low) {
			low = id
		}
	}
	if low == 0 {
		return min
	}
	return low
}
