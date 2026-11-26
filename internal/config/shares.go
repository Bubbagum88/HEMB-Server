package config

import (
	"fmt"
	"path"
	"strings"
)

// Share is a folder on another machine (a NAS) mounted on the machine the apps run on, so they see the library as
// a local folder. HEMB writes a systemd mount unit for it and has Docker wait for it at boot (docs/machines.md).
// It never copies or reads the files itself.
type Share struct {
	// Source is the share: nas.lan:/volume1/media for NFS, //nas.lan/media for SMB (Windows sharing, Samba).
	Source string `json:"source"`
	At     string `json:"at"` // where it is mounted: /mnt/media
	// ReadOnly mounts it so the apps can't change or delete what's there (family photos and videos).
	ReadOnly bool `json:"read_only,omitempty"`
	// Options are extra mount options, comma-separated (vers=4.1, a different SMB version).
	Options string `json:"options,omitempty"`
}

// Type is nfs or smb, from how Source is written.
func (s Share) Type() string {
	if strings.HasPrefix(s.Source, "//") {
		return "smb"
	}
	return "nfs"
}

// Server is the machine the share is on.
func (s Share) Server() string {
	if s.Type() == "smb" {
		h, _, _ := strings.Cut(strings.TrimPrefix(s.Source, "//"), "/")
		return h
	}
	h, _, _ := strings.Cut(s.Source, ":/")
	return h
}

// SecretName is where an SMB share's login is kept on the machine it is mounted on: secrets/<SecretName>.username
// and .password.
func (s Share) SecretName() string {
	return "share" + strings.ReplaceAll(path.Clean(s.At), "/", "-")
}

// ShareSecretName is where this HEMB keeps the login of a share mounted on host ("" for this machine).
func ShareSecretName(host string, s Share) string {
	if host == "" {
		return s.SecretName()
	}
	return "machine-" + strings.ToLower(host) + "." + s.SecretName()
}

func validateShares(where string, shares []Share) []string {
	var errs []string
	seen := map[string]bool{}
	for _, s := range shares {
		bad := func(f string, a ...any) { errs = append(errs, where+"share "+s.Source+": "+fmt.Sprintf(f, a...)) }
		smb := strings.HasPrefix(s.Source, "//")
		nfsOK := !smb && strings.Contains(s.Source, ":/") && !strings.HasPrefix(s.Source, ":")
		smbOK := smb && len(strings.SplitN(strings.TrimPrefix(s.Source, "//"), "/", 2)) == 2 && s.Server() != ""
		switch {
		case !nfsOK && !smbOK:
			bad("source must be like nas.lan:/volume1/media (NFS) or //nas.lan/media (SMB)")
		case strings.ContainsAny(s.Source, " \t\n,\\"):
			bad("source can't hold spaces, commas or backslashes (write SMB shares with forward slashes)")
		}
		at := path.Clean(s.At)
		switch {
		case !strings.HasPrefix(s.At, "/") || at == "/":
			bad("at must be an absolute folder like /mnt/media")
		case strings.ContainsAny(s.At, " \t\n\\"):
			bad("at can't hold spaces or backslashes")
		case at == "/etc" || at == "/usr" || at == "/var" || at == "/boot" || at == "/home" || strings.HasPrefix(at, "/proc") || strings.HasPrefix(at, "/sys") || strings.HasPrefix(at, "/dev"):
			bad("mount it under /mnt or /srv, not over %s", at)
		case seen[at]:
			bad("%s is used by two shares", at)
		}
		seen[at] = true
		if strings.ContainsAny(s.Options, " \t\n") {
			bad("options are comma-separated, without spaces")
		}
		for _, o := range strings.Split(s.Options, ",") {
			if k, _, _ := strings.Cut(o, "="); k == "credentials" || k == "password" || k == "username" || k == "user" || k == "pass" {
				bad("no login in options: hemb share login %s keeps it beside the config", s.At)
			}
		}
	}
	return errs
}
