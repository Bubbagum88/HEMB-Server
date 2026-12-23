package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

// Shared folders the wizard mounts on this machine, so nothing is left to do by hand (no /etc/fstab line):
// the media library on a NAS or a router's USB drive (at /mnt/media), and the backup folder on another computer
// (at /mnt/hemb-backup). Both become config.Share entries, which apply turns into systemd mount units that
// Docker waits for (internal/ops/shares.go). The logins are secrets beside the config.

// wizardShares puts the two shares the wizard manages into cfg (or takes them out) from the answers. Shares
// at other mount points, added with hemb share, are left as they are.
func wizardShares(cfg *config.Config, ans wizAnswers) error {
	set := func(at string, sh *config.Share) {
		out := cfg.Shares[:0:0]
		for _, x := range cfg.Shares {
			if filepath.Clean(x.At) != at {
				out = append(out, x)
			}
		}
		if sh != nil {
			out = append(out, *sh)
		}
		cfg.Shares = out
	}
	if ans.Proxmox == nil || !ans.Proxmox.Use { // with the cluster, the library goes into the guests (proxmox.go)
		if m := ans.MediaShare; m != nil && strings.TrimSpace(m.Source) != "" {
			src, err := shareSource(m.Source)
			if err != nil {
				return err
			}
			if strings.ContainsAny(m.Options, " \t\r\n\"") {
				return errors.New("the share's mount options can't have spaces or quotes")
			}
			sh := config.Share{Source: src, At: mediaShareAt, ReadOnly: m.ReadOnly, Options: strings.TrimSpace(m.Options)}
			if err := shareLoginOK(*cfg, sh, m.User, m.Pass); err != nil {
				return err
			}
			set(mediaShareAt, &sh)
			cfg.MediaDir = mediaShareAt
		} else {
			set(mediaShareAt, nil)
		}
	}
	b := ans.Backups
	loc := strings.TrimSpace(b.Location)
	_, saved := cfg.Secret(config.Share{At: defaultShareMount}.SecretName(), "password")
	smb := strings.HasPrefix(loc, "//") || strings.HasPrefix(loc, `\\`)
	// a Windows share with no login given: the person mounts it at backup_dir themselves, as before (HEMB waits)
	byHand := smb && strings.TrimSpace(b.User) == "" && strings.TrimSpace(b.Pass) == "" && !saved
	if b.Enabled && b.Target == "share" && loc != "" && !byHand {
		src, err := shareSource(loc)
		if err != nil {
			return fmt.Errorf("the backup folder: %v", err)
		}
		sh := config.Share{Source: src, At: defaultShareMount}
		if err := shareLoginOK(*cfg, sh, b.User, b.Pass); err != nil {
			return fmt.Errorf("the backup folder: %v", err)
		}
		set(defaultShareMount, &sh)
	} else {
		set(defaultShareMount, nil)
	}
	return nil
}

// shareLoginOK: a Windows share needs a user name and password, typed now or saved before (NFS has no login).
func shareLoginOK(cfg config.Config, sh config.Share, user, pass string) error {
	if sh.Type() != "smb" {
		return nil
	}
	user, pass = strings.TrimSpace(user), strings.TrimSpace(pass)
	_, saved := cfg.Secret(sh.SecretName(), "password")
	switch {
	case user == "" && pass == "" && saved:
		return nil
	case user == "" || pass == "":
		return fmt.Errorf("%s needs the user name and password it is shared with", sh.Source)
	case strings.ContainsAny(user+pass, "\r\n"):
		return errors.New("a share's login can't contain line breaks")
	}
	return nil
}

// shareSource is a shared folder as config.Share writes it: //host/share (Windows sharing, also written
// \\host\share) or host:/path (NFS).
func shareSource(s string) (string, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, `\\`) {
		s = strings.ReplaceAll(s, `\`, "/")
	}
	smb := strings.HasPrefix(s, "//")
	host, rest, _ := strings.Cut(strings.TrimPrefix(s, "//"), "/")
	if !smb {
		host, rest, _ = strings.Cut(s, ":/")
	}
	if host == "" || rest == "" || strings.ContainsAny(s, " \t\r\n\"'") {
		return "", errors.New("write the shared folder like //192.168.1.1/usb (Windows sharing) or nas:/volume1/media (NFS)")
	}
	return strings.TrimRight(s, "/"), nil
}

// saveShareLogins keeps the logins typed for the wizard's SMB shares (only after the config is saved).
func saveShareLogins(cfg config.Config, ans wizAnswers) error {
	save := func(at, user, pass string) error {
		user, pass = strings.TrimSpace(user), strings.TrimSpace(pass)
		if user == "" && pass == "" {
			return nil
		}
		for _, sh := range cfg.Shares {
			if filepath.Clean(sh.At) == at && sh.Type() == "smb" {
				if err := cfg.SetSecret(sh.SecretName(), "username", user); err != nil {
					return err
				}
				return cfg.SetSecret(sh.SecretName(), "password", pass)
			}
		}
		return nil
	}
	if m := ans.MediaShare; m != nil {
		if err := save(mediaShareAt, m.User, m.Pass); err != nil {
			return err
		}
	}
	return save(defaultShareMount, ans.Backups.User, ans.Backups.Pass)
}

// handleFolder looks inside one folder on this machine (one level, folders only), so the Storage step can say
// which media folders are there: the apps look for movies, tv, music... under the media folder.
func (s *Server) handleFolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	p := filepath.Clean(strings.TrimSpace(req.Path))
	if !strings.HasPrefix(req.Path, "/") || strings.Contains(req.Path, "..") {
		http.Error(w, "write a full path, like /srv/media", http.StatusBadRequest)
		return
	}
	out := map[string]any{"path": p, "exists": false, "folders": []string{}}
	es, err := os.ReadDir(p)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			out["error"] = err.Error()
		}
		writeJSON(w, out)
		return
	}
	var dirs []string
	files := 0
	for _, e := range es {
		switch {
		case strings.HasPrefix(e.Name(), "."):
		case e.IsDir():
			dirs = append(dirs, e.Name())
		default:
			files++
		}
	}
	sort.Strings(dirs)
	more := len(dirs) > 200
	if more {
		dirs = dirs[:200]
	}
	out["exists"], out["folders"], out["files"], out["more"] = true, dirs, files, more
	if d := diskUsage(p, p); len(d) > 0 {
		out["free_gb"], out["size_gb"] = d[0].FreeGB, d[0].SizeGB
	}
	writeJSON(w, out)
}
