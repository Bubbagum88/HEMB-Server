package verbs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/engine"
)

// Folders are made before a component's first step (docs/lifecycle-and-data.md §3.1). Docker makes a missing
// bind-mount folder owned by root, which an app running as the media user can't write to, so HEMB makes them
// first: owned by {puid}:{pgid}, mode 2775 (new files keep the group). A database's folder is made empty and left
// to its image, which sets its own owner. Folders that exist already are never changed.

// FolderMode is the mode of the folders HEMB makes for the media user: group-writable, setgid.
const FolderMode = os.ModeSetgid | 0o775

// MountSources lists the absolute host paths bind-mounted by compose text after expansion (devices and files
// included). Text that isn't valid YAML has none: docker compose refuses it before any folder matters.
func MountSources(compose string) []string {
	cf, err := catalog.ParseCompose(compose)
	if err != nil {
		return nil
	}
	var out []string
	for _, s := range cf.Services {
		for _, v := range s.Volumes {
			if v.Type == "bind" && strings.HasPrefix(v.Source, "/") {
				out = append(out, filepath.Clean(v.Source))
			}
		}
		for _, d := range s.Devices {
			if strings.HasPrefix(d, "/") {
				out = append(out, filepath.Clean(d))
			}
		}
	}
	return out
}

// wantedFolder is one folder to make, and who gets it.
type wantedFolder struct {
	path     string
	uid, gid int  // -1: left to the image
	declared bool // named in the manifest (may sit outside HEMB's folders)
}

// folderRoots are the folders HEMB looks after: a bind mount under one of them is made by HEMB. "/" never counts
// (a media_dir of /media would make library_root "/").
func folderRoots(vars map[string]string) []string {
	var out []string
	for _, k := range []string{"data_dir", "media_dir", "downloads_dir", "library_root"} {
		if v := vars[k]; v != "" && filepath.IsAbs(v) && filepath.Clean(v) != "/" {
			out = append(out, filepath.Clean(v))
		}
	}
	return out
}

func under(p string, roots []string) bool {
	for _, r := range roots {
		if p == r || strings.HasPrefix(p, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// shared says whether p is one of HEMB's folders or above one (/srv/hemb, /srv): made for every app, so it
// belongs in no app's ledger.
func shared(p string, roots []string) bool {
	for _, r := range roots {
		if r == p || strings.HasPrefix(r, p+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// componentFolders works out the folders a component needs, from its compose files (the base file of each install
// step that applies, plus the overlays its answers turn on) and its folders list.
func componentFolders(c catalog.Component, vars map[string]string) ([]wantedFolder, error) {
	x := func(v string) string { return engine.Expand(v, vars) }
	puid, err1 := strconv.Atoi(vars["puid"])
	pgid, err2 := strconv.Atoi(vars["pgid"])
	if err1 != nil || err2 != nil {
		return nil, fmt.Errorf("puid and pgid must be numbers (puid %q, pgid %q)", vars["puid"], vars["pgid"])
	}
	// Files a template step writes are bind-mounted too (a login script); those aren't folders.
	files := map[string]bool{}
	var texts []string
	for _, s := range c.Install {
		if !s.Applies(vars) {
			continue
		}
		switch s.Verb {
		case "template":
			files[filepath.Clean(x(s.Dest))] = true
		case "install":
			names := []string{s.File}
			for _, o := range c.Options {
				if f, ok := o.Overlay[vars[o.Name]]; ok {
					names = append(names, f)
				}
			}
			for _, n := range names {
				b, err := c.File(n)
				if err != nil {
					return nil, err
				}
				texts = append(texts, x(string(b)))
			}
		}
	}
	byPath := map[string]*wantedFolder{}
	var order []string
	add := func(p string, uid, gid int, declared bool) {
		if w, ok := byPath[p]; ok {
			if declared { // the manifest's owner wins over the default
				w.uid, w.gid, w.declared = uid, gid, true
			}
			return
		}
		byPath[p] = &wantedFolder{path: p, uid: uid, gid: gid, declared: declared}
		order = append(order, p)
	}
	roots := folderRoots(vars)
	for _, t := range texts {
		for _, p := range MountSources(t) {
			if under(p, roots) && !files[p] {
				add(p, puid, pgid, false)
			}
			// The folder above the library is /data in the download clients and *arr apps, which expect the
			// library and the downloads folder inside it (hemb check's hardlink check looks for both).
			if lr := vars["library_root"]; lr != "" && p == filepath.Clean(lr) {
				for _, k := range []string{"media_dir", "downloads_dir"} {
					if d := vars[k]; d != "" && under(filepath.Clean(d), roots) {
						add(filepath.Clean(d), puid, pgid, false)
					}
				}
			}
		}
	}
	for _, f := range c.Folders {
		if !f.Applies(vars) {
			continue
		}
		p := x(f.Path)
		if !filepath.IsAbs(p) || filepath.Clean(p) == "/" {
			return nil, fmt.Errorf("folder %q must be an absolute path below /", p)
		}
		uid, gid, err := folderOwner(f.Owner, puid, pgid)
		if err != nil {
			return nil, err
		}
		add(filepath.Clean(p), uid, gid, true)
	}
	out := make([]wantedFolder, 0, len(order))
	for _, p := range order {
		out = append(out, *byPath[p])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out, nil
}

// folderOwner reads a Folder's owner: "" is the media user, "image" is -1 (left to the image), or "uid:gid".
func folderOwner(owner string, puid, pgid int) (int, int, error) {
	switch owner {
	case "":
		return puid, pgid, nil
	case "image":
		return -1, -1, nil
	}
	u, g, ok := strings.Cut(owner, ":")
	uid, err1 := strconv.Atoi(u)
	gid, err2 := strconv.Atoi(g)
	if !ok || err1 != nil || err2 != nil || uid < 0 || gid < 0 {
		return 0, 0, fmt.Errorf("folder owner %q: want \"\", \"image\" or \"uid:gid\"", owner)
	}
	return uid, gid, nil
}

// FoldersToMake lists the folders Folders would make for the app now: every missing level that is the app's own
// (not a shared root like media_dir). Apply writes them into the install ledger before making them, so a power cut
// between mkdir and the ledger write can't leave folders HEMB made but no longer knows about.
func FoldersToMake(c catalog.Component, vars map[string]string) ([]string, error) {
	want, err := componentFolders(c, vars)
	if err != nil {
		return nil, err
	}
	roots := folderRoots(vars)
	seen := map[string]bool{}
	var out []string
	for _, w := range want {
		for p := w.path; ; p = filepath.Dir(p) {
			if _, err := os.Stat(p); err == nil || p == filepath.Dir(p) {
				break
			}
			if !shared(p, roots) && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// Folders makes the folders a component needs before its first step, and returns the ones it made (only those:
// a folder that was there already is never HEMB's to remove). HEMB's own folders (data_dir, media_dir and the
// folders above them) are made too, but aren't returned: they belong to no one app. A dry run says what it would make.
func (r *Runner) Folders(ctx context.Context, c catalog.Component, vars map[string]string) (Outcome, []string) {
	want, err := componentFolders(c, vars)
	if err != nil {
		return Outcome{Status: Failed, Detail: err.Error()}, nil
	}
	chown := r.Chown
	if chown == nil {
		chown = os.Chown
	}
	roots := folderRoots(vars)
	var made []string
	var missing []string
	for _, w := range want {
		if _, err := os.Stat(w.path); err == nil {
			continue
		}
		switch {
		case w.uid < 0:
			missing = append(missing, w.path+" (left to the image)")
		case strconv.Itoa(w.uid) == vars["puid"] && strconv.Itoa(w.gid) == vars["pgid"]:
			missing = append(missing, w.path)
		default:
			missing = append(missing, fmt.Sprintf("%s (owned by %d:%d)", w.path, w.uid, w.gid))
		}
		if r.DryRun {
			continue
		}
		// Make each missing level from the top down. The folder itself gets its owner; a missing parent under
		// HEMB's folders (data_dir/immich above data_dir/immich/postgres) goes to the media user; a parent
		// outside them stays as mkdir makes it (root, 0755), the way Docker would have made it.
		var levels []string
		for p := w.path; ; p = filepath.Dir(p) {
			if _, err := os.Stat(p); err == nil || p == filepath.Dir(p) {
				break
			}
			levels = append([]string{p}, levels...)
		}
		puid, _ := strconv.Atoi(vars["puid"])
		pgid, _ := strconv.Atoi(vars["pgid"])
		for _, p := range levels {
			if err := os.Mkdir(p, 0o755); err != nil && !os.IsExist(err) {
				return Outcome{Status: Failed, Detail: "couldn't make " + p + ": " + err.Error()}, made
			}
			if !shared(p, roots) {
				made = append(made, p)
			}
			uid, gid := puid, pgid
			if p == w.path {
				uid, gid = w.uid, w.gid
			} else if !under(p, roots) {
				continue
			}
			if uid < 0 || runtime.GOOS == "windows" {
				continue // the image's own folder: it sets the owner on first start
			}
			if err := chown(p, uid, gid); err != nil {
				return Outcome{Status: Failed, Detail: fmt.Sprintf("couldn't give %s to %d:%d (run apply as root): %v", p, uid, gid, err)}, made
			}
			if err := os.Chmod(p, FolderMode); err != nil {
				return Outcome{Status: Failed, Detail: "couldn't set the mode of " + p + ": " + err.Error()}, made
			}
		}
	}
	if len(missing) == 0 {
		return Outcome{Status: Done, Detail: "its folders are there already"}, nil
	}
	if r.DryRun {
		return Outcome{Status: Planned, Detail: "make " + strings.Join(missing, ", ") + "; owned by the media user (" + vars["puid"] + ":" + vars["pgid"] + ", mode 2775) unless it says otherwise"}, nil
	}
	return Outcome{Status: Done, Detail: "made " + strings.Join(made, ", ")}, made
}

// DataFolders are the folders under data_dir that hold a component's own data (its settings and databases, not the
// shared media library), outermost only: what has to go with it when it moves to another machine.
func DataFolders(c catalog.Component, vars map[string]string) ([]string, error) {
	want, err := componentFolders(c, vars)
	if err != nil {
		return nil, err
	}
	data := filepath.Clean(vars["data_dir"])
	if !filepath.IsAbs(data) || data == "/" {
		return nil, nil
	}
	var all []string
	for _, w := range want {
		if strings.HasPrefix(w.path, data+string(filepath.Separator)) && !under(w.path, otherRoots(vars)) {
			all = append(all, w.path)
		}
	}
	sort.Strings(all)
	var out []string
	for _, p := range all {
		if len(out) > 0 && (p == out[len(out)-1] || strings.HasPrefix(p, out[len(out)-1]+string(filepath.Separator))) {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// otherRoots are the shared folders other than data_dir (a library inside data_dir is still the library).
func otherRoots(vars map[string]string) []string {
	var out []string
	for _, k := range []string{"media_dir", "downloads_dir"} {
		if v := vars[k]; v != "" && filepath.IsAbs(v) && filepath.Clean(v) != "/" && filepath.Clean(v) != filepath.Clean(vars["data_dir"]) {
			out = append(out, filepath.Clean(v))
		}
	}
	return out
}
