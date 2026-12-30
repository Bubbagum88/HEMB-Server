// Package setupcopy keeps a copy of HEMB's own setup next to the apps' data, and brings one back on a rebuild.
//
// The apps' settings and databases live in the data folder, usually on its own drive and in the nightly backup.
// HEMB's setup (hemb.json) and the passwords it made for those databases don't: they are in /etc/hemb, on the
// system drive. Without them a restored database can't be opened. So after every change HEMB copies them to
// <data_dir>/.hemb-setup, readable by root only, and setup offers to bring that copy back.
package setupcopy

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/config"
)

// Dir is the copy's folder inside the data folder.
const Dir = ".hemb-setup"

const (
	configName = "hemb.json"
	tokenName  = "ha-token" // the Home Assistant token, wherever token_file keeps it
	secretsDir = "secrets"
	noteName   = "copy.json" // written last: which setup this is a copy of, and when
	idName     = "setup-id"  // beside hemb.json: tells this setup's copy from another's
	maxFile    = 1 << 20     // no file of a setup is near this
)

type note struct {
	ID    string    `json:"id"`
	Saved time.Time `json:"saved"`
}

// Save copies the setup at configPath into its data folder. It does nothing when there is no setup yet or its data
// folder isn't there. A copy that belongs to another setup is never overwritten: it's moved aside first.
func Save(configPath string) error {
	cfg, err := config.Load(configPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if st, err := os.Stat(cfg.DataDir); err != nil || !st.IsDir() {
		return nil
	}
	id, err := setupID(configPath)
	if err != nil {
		return err
	}
	dst := filepath.Join(cfg.DataDir, Dir)
	switch st, err := os.Lstat(dst); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case !st.IsDir(): // a link could point anywhere, and this writes as root
		return fmt.Errorf("%s isn't a folder: HEMB leaves it alone", dst)
	default:
		if n, _ := readNote(dst); n.ID != id && fileThere(filepath.Join(dst, configName)) {
			if err := os.Rename(dst, dst+".before-"+time.Now().Format("20060102-150405")); err != nil {
				return err
			}
		}
	}
	if err := os.MkdirAll(filepath.Join(dst, secretsDir), 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dst, 0o700); err != nil {
		return err
	}
	if err := copyFile(configPath, filepath.Join(dst, configName)); err != nil {
		return err
	}
	if err := copyFile(cfg.TokenPath(), filepath.Join(dst, tokenName)); err != nil {
		return err
	}
	if err := copySecrets(filepath.Join(filepath.Dir(configPath), secretsDir), filepath.Join(dst, secretsDir), true); err != nil {
		return err
	}
	b, _ := json.Marshal(note{ID: id, Saved: time.Now().UTC().Truncate(time.Second)})
	return atomicfile.Write(filepath.Join(dst, noteName), append(b, '\n'), 0o600)
}

// Copy is an earlier setup found on this machine.
type Copy struct {
	Path   string        // the folder it's in
	Saved  time.Time     // when it was kept (the file's own time for a plain hemb.json)
	Config config.Config // as saved
	// DataDir is where its apps' data is here: beside the copy when the copy is in a data folder, which may be
	// mounted somewhere else than before; otherwise where it was.
	DataDir string
	Secrets int // how many saved passwords and keys came with it
}

// At reads the setup in a folder the person named (or that folder's hemb.json): the folder itself, a data folder
// with a copy in it, a data folder as Backrest restores it, or an old system drive with etc/hemb on it.
func At(p string) (Copy, error) {
	p = filepath.Clean(p)
	if filepath.Base(p) == configName {
		p = filepath.Dir(p)
	}
	for _, sub := range []string{"", Dir, path.Join("hemb-data", Dir), "etc/hemb"} {
		dir := filepath.Join(p, filepath.FromSlash(sub))
		if fileThere(filepath.Join(dir, configName)) {
			return read(dir)
		}
	}
	return Copy{}, fmt.Errorf("no HEMB setup in %s: %w", p, fs.ErrNotExist)
}

func read(dir string) (Copy, error) {
	file := filepath.Join(dir, configName)
	cfg, err := config.Load(file)
	if err != nil {
		return Copy{}, fmt.Errorf("can't use the setup in %s (was it made by a newer HEMB?): %w", dir, err)
	}
	c := Copy{Path: dir, Config: cfg, DataDir: cfg.DataDir}
	if filepath.Base(dir) == Dir {
		c.DataDir = filepath.Dir(dir)
	}
	if n, err := readNote(dir); err == nil {
		c.Saved = n.Saved
	} else if st, err := os.Stat(file); err == nil {
		c.Saved = st.ModTime()
	}
	names, err := secretNames(filepath.Join(dir, secretsDir))
	c.Secrets = len(names)
	return c, err
}

// usual are the places a data folder is on common systems. They are looked at by name, never searched.
var usual = []string{"/srv/hemb", "/mnt/*", "/mnt/*/hemb", "/media/*", "/media/*/hemb", "/mnt/user/appdata/hemb", "/volume*/docker/hemb"}

// Usual finds the copies in the places a data folder usually is, newest first. A mount that doesn't answer ends the
// look after wait, with what was found by then.
func Usual(wait time.Duration) []Copy {
	ch := make(chan Copy)
	done, stop := make(chan struct{}), make(chan struct{})
	defer close(stop)
	go func() {
		defer close(done)
		for _, pat := range usual {
			dirs, _ := filepath.Glob(pat)
			for _, d := range dirs {
				if !fileThere(filepath.Join(d, Dir, configName)) {
					continue
				}
				if c, err := read(filepath.Join(d, Dir)); err == nil {
					select {
					case ch <- c:
					case <-stop:
						return
					}
				}
			}
		}
	}()
	var out []Copy
	timeout := time.After(wait)
	for {
		select {
		case c := <-ch:
			out = append(out, c)
			continue
		case <-done:
		case <-timeout:
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].Saved.After(out[j].Saved) })
		return out
	}
}

// Moved is the copy's config for this machine: its data at dataDir ("" keeps where the copy says), with the folders
// that were inside the old data folder moved along, and the old machine's address left out when it isn't this one's.
func (c Copy) Moved(configPath, dataDir string) config.Config {
	cfg := c.Config.WithPath(configPath)
	if dataDir == "" {
		dataDir = c.DataDir
	}
	from, to := path.Clean(filepath.ToSlash(cfg.DataDir)), path.Clean(filepath.ToSlash(dataDir))
	for _, p := range []*string{&cfg.DataDir, &cfg.MediaDir, &cfg.DownloadsDir} {
		if rest, ok := strings.CutPrefix(path.Clean(*p), from); ok && from != to && (rest == "" || rest[0] == '/') {
			*p = to + rest
		}
	}
	if cfg.ServerIP != "" && !ownAddress(cfg.ServerIP) {
		cfg.ServerIP = ""
	}
	home := config.Home{}
	if cfg.Home != nil {
		home = *cfg.Home
	}
	home.Kind = "reinstall"
	cfg.Home = &home
	return cfg
}

// Restore puts the copy in place as this machine's setup. The config goes last: until it's there, HEMB still says
// nothing is set up, so a power cut in between only means doing it again.
func (c Copy) Restore(configPath, dataDir string) error {
	if fileThere(configPath) {
		return errors.New("this machine has a setup already")
	}
	cfg := c.Moved(configPath, dataDir)
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := c.BringSecrets(cfg, true); err != nil {
		return err
	}
	if err := copyFile(filepath.Join(c.Path, idName), filepath.Join(filepath.Dir(configPath), idName)); err != nil {
		return err
	}
	if n, err := readNote(c.Path); err == nil && n.ID != "" { // still the same setup: its copy is updated, not moved aside
		if err := atomicfile.Write(filepath.Join(filepath.Dir(configPath), idName), []byte(n.ID+"\n"), 0o600); err != nil {
			return err
		}
	}
	return cfg.Save(configPath)
}

// BringSecrets copies the setup's saved passwords, keys and Home Assistant token beside cfg's file. Without
// overwrite, the ones already there are kept.
func (c Copy) BringSecrets(cfg config.Config, overwrite bool) error {
	dir := filepath.Dir(cfg.Path())
	if err := os.MkdirAll(filepath.Join(dir, secretsDir), 0o700); err != nil {
		return err
	}
	if err := copySecrets(filepath.Join(c.Path, secretsDir), filepath.Join(dir, secretsDir), overwrite); err != nil {
		return err
	}
	from := filepath.Join(c.Path, tokenName) // where Save puts it
	if !fileThere(from) {
		from = c.Config.TokenPath()
	}
	if to := cfg.TokenPath(); from != to && (overwrite || !fileThere(to)) {
		return copyFile(from, to)
	}
	return nil
}

// copySecrets copies the files of a secrets folder. With exact, a file that's already there is replaced, and one the
// source doesn't have any more is removed from a copy.
func copySecrets(from, to string, exact bool) error {
	names, err := secretNames(from)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, n := range names {
		keep[n] = true
		dst := filepath.Join(to, n)
		if !exact && fileThere(dst) {
			continue
		}
		if err := copyFile(filepath.Join(from, n), dst); err != nil {
			return err
		}
	}
	if !exact || filepath.Base(filepath.Dir(to)) != Dir {
		return nil // only HEMB's own copy is tidied, never the live secrets
	}
	old, err := secretNames(to)
	for _, n := range old {
		if !keep[n] {
			err = errors.Join(err, os.Remove(filepath.Join(to, n)))
		}
	}
	return err
}

func secretNames(dir string) ([]string, error) {
	es, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var out []string
	for _, e := range es {
		if e.Type().IsRegular() && !strings.HasPrefix(e.Name(), ".") { // dot files: a write that was cut off
			out = append(out, e.Name())
		}
	}
	return out, err
}

// copyFile copies one small file, readable by its owner only, when it changed. A missing source is fine.
func copyFile(from, to string) error {
	st, err := os.Lstat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() > maxFile {
		return fmt.Errorf("%s isn't a file HEMB made", from)
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(to); err == nil && string(old) == string(b) {
		return nil
	}
	return atomicfile.Write(to, b, 0o600)
}

func setupID(configPath string) (string, error) {
	p := filepath.Join(filepath.Dir(configPath), idName)
	if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return strings.TrimSpace(string(b)), nil
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	return id, atomicfile.Write(p, []byte(id+"\n"), 0o600)
}

func readNote(dir string) (note, error) {
	var n note
	b, err := os.ReadFile(filepath.Join(dir, noteName))
	if err != nil {
		return n, err
	}
	return n, json.Unmarshal(b, &n)
}

func fileThere(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func ownAddress(ip string) bool {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.String() == ip {
			return true
		}
	}
	return false
}
