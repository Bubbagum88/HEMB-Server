package agent

// Copying an app's data folders machine to machine, for hemb move. The machine that has the data offers it (POST
// /v1/data/offer, from the HEMB that manages the home) and answers with a one-time ticket; the machine that gets
// it is asked to receive it (POST /v1/data/receive) and fetches it straight from the first one with that ticket
// (GET /v1/data/fetch), checking its certificate by the fingerprint the HEMB machine pinned at pairing. So the
// data goes from one machine to the other and never through a third. When the HEMB machine itself is one end, it
// sends (a tar stream as the receive request's body) or fetches the data itself.
//
// The stream is a tar archive: folder i of the request is "<i>/", everything in it below that, and a last entry
// with the SHA-256 of every file, so a copy cut off or changed on the way is never put in place. The receiving
// side writes into "<folder>.hemb-copy" next to the folder (through os.Root, so no entry can write outside it),
// and only renames it into place once everything arrived and checked out. It never writes over a folder that
// already holds files: one there (an older copy, left when the app moved away before) is renamed aside to
// "<folder>.before-move-<time>" and kept.

import (
	"archive/tar"
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/changelock"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// sumsEntry is the archive's last entry: what every file's SHA-256 was when it was read.
const sumsEntry = ".hemb-sums"

// copySuffix names the folder a copy is written into before it is renamed into place.
const copySuffix = ".hemb-copy"

// offerTTL is how long a ticket for fetching data stays good.
const offerTTL = 15 * time.Minute

// DataSize is what a set of folders holds.
type DataSize struct {
	Files   int      `json:"files"`
	Bytes   int64    `json:"bytes"`
	Missing []string `json:"missing,omitempty"` // folders that aren't there (the app never wrote them): nothing to copy
}

// OfferRequest asks the machine holding the data for a ticket to fetch these folders.
type OfferRequest struct {
	Version string   `json:"version"`
	Folders []string `json:"folders"`
}

// Offer is the answer: the ticket and what the folders hold.
type Offer struct {
	Ticket string `json:"ticket"`
	DataSize
}

// DataSource is where the receiving machine fetches the data: an agent's address, its pinned certificate and the
// ticket it gave.
type DataSource struct {
	Addr        string `json:"addr"`
	Fingerprint string `json:"fingerprint"`
	Ticket      string `json:"ticket"`
}

// ReceiveRequest asks a machine to fetch data folders from another one and put them in place.
type ReceiveRequest struct {
	Version string      `json:"version"`
	To      []string    `json:"to"` // folder i of the offer goes to To[i]
	From    *DataSource `json:"from,omitempty"`
}

const (
	hdrTo         = "X-Hemb-To" // a tar body's destination folders (JSON list)
	ticketScheme  = "Ticket "
	tarType       = "application/x-tar"
	dataStepLabel = "data"
)

type offer struct {
	folders []string
	expires time.Time
}

// MeasureData counts the files and bytes in folders, for the free-space check before a copy.
func MeasureData(folders []string) (DataSize, error) {
	var ds DataSize
	for _, f := range folders {
		if err := checkDataFolder(f); err != nil {
			return ds, err
		}
		fi, err := os.Lstat(f)
		if errors.Is(err, fs.ErrNotExist) {
			ds.Missing = append(ds.Missing, f)
			continue
		}
		if err != nil {
			return ds, err
		}
		if !fi.IsDir() {
			return ds, fmt.Errorf("%s isn't a folder", f)
		}
		err = filepath.WalkDir(f, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type().IsRegular() {
				info, err := d.Info()
				if err != nil {
					return err
				}
				ds.Files++
				ds.Bytes += info.Size()
			}
			return nil
		})
		if err != nil {
			return ds, err
		}
	}
	return ds, nil
}

// checkDataFolder refuses folders that can't be an app's data folder: relative paths and the top of a drive.
func checkDataFolder(f string) error {
	if !filepath.IsAbs(f) {
		return fmt.Errorf("%q isn't a full path", f)
	}
	c := filepath.Clean(f)
	if c == filepath.Dir(c) || strings.Count(filepath.ToSlash(c), "/") < 2 {
		return fmt.Errorf("%s is too near the top of the drive to be an app's data folder", f)
	}
	return nil
}

// WriteData writes folders as a tar stream (folder i as "<i>/"), ending with every file's SHA-256. Owners,
// permissions, times, symbolic links and hard links are kept; sockets and devices are left out (an app makes
// those again when it starts).
func WriteData(w io.Writer, folders []string) error {
	tw := tar.NewWriter(w)
	sums := map[string]string{}
	buf := make([]byte, 1<<20)
	for i, root := range folders {
		if err := checkDataFolder(root); err != nil {
			return err
		}
		if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		links := map[[2]uint64]string{}
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			name := strconv.Itoa(i) + "/"
			if rel != "." {
				name += filepath.ToSlash(rel)
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			mode := info.Mode()
			if mode&(fs.ModeSocket|fs.ModeDevice|fs.ModeCharDevice|fs.ModeNamedPipe|fs.ModeIrregular) != 0 {
				return nil
			}
			target := ""
			if mode&fs.ModeSymlink != 0 {
				if target, err = os.Readlink(p); err != nil {
					return err
				}
			}
			h, err := tar.FileInfoHeader(info, target)
			if err != nil {
				return err
			}
			h.Name, h.Uname, h.Gname = name, "", ""
			if d.IsDir() {
				h.Name = strings.TrimSuffix(name, "/") + "/"
			}
			if mode.IsRegular() {
				if key, ok := inode(info); ok {
					if first, seen := links[key]; seen {
						h.Typeflag, h.Linkname, h.Size = tar.TypeLink, first, 0
						return tw.WriteHeader(h)
					}
					links[key] = name
				}
			}
			if err := tw.WriteHeader(h); err != nil {
				return err
			}
			if !mode.IsRegular() {
				return nil
			}
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			defer f.Close()
			sum := sha256.New()
			n, err := io.CopyBuffer(io.MultiWriter(tw, sum), io.LimitReader(f, h.Size), buf)
			if err != nil {
				return err
			}
			if n != h.Size {
				return fmt.Errorf("%s changed while it was being copied (is the app still running?)", p)
			}
			sums[name] = hex.EncodeToString(sum.Sum(nil))
			return nil
		})
		if err != nil {
			return err
		}
	}
	b, _ := json.Marshal(sums)
	if err := tw.WriteHeader(&tar.Header{Name: sumsEntry, Mode: 0o600, Size: int64(len(b)), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	if _, err := tw.Write(b); err != nil {
		return err
	}
	return tw.Close()
}

// Copied is one folder put in place.
type Copied struct {
	Folder string
	Files  int
	Bytes  int64
	KeptAs string // what was in the folder before, renamed aside ("" when it was empty or not there)
}

// ReadData reads a stream WriteData wrote into the folders to (folder i of the stream into to[i]). Each one is
// written beside its place first and renamed into place once the whole stream arrived and every file's SHA-256
// matched. A folder in to that already holds files is never written over: it is renamed aside and kept. done is
// told each folder put in place.
func ReadData(r io.Reader, to []string, done func(Copied)) error {
	for _, d := range to {
		if err := checkDataFolder(d); err != nil {
			return err
		}
	}
	roots := make([]*os.Root, len(to))
	defer func() {
		for _, rt := range roots {
			if rt != nil {
				_ = rt.Close()
			}
		}
	}()
	cleanup := func() {
		for i, rt := range roots {
			if rt != nil {
				_ = rt.Close()
				roots[i] = nil
				_ = os.RemoveAll(to[i] + copySuffix)
			}
		}
	}
	type dirTimes struct {
		root  int
		name  string
		mtime time.Time
	}
	var dirs []dirTimes
	files := make([]int, len(to))
	sizes := make([]int64, len(to))
	got := map[string]string{}
	var want map[string]string
	asRoot := runtime.GOOS != "windows" && os.Geteuid() == 0
	buf := make([]byte, 1<<20)
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			cleanup()
			return fmt.Errorf("the copy was cut off: %w", err)
		}
		if h.Name == sumsEntry {
			b, err := io.ReadAll(io.LimitReader(tr, 64<<20))
			if err == nil {
				err = json.Unmarshal(b, &want)
			}
			if err != nil {
				cleanup()
				return fmt.Errorf("the copy's checksums: %w", err)
			}
			continue
		}
		i, rel, err := entryName(h.Name, len(to))
		if err != nil {
			cleanup()
			return err
		}
		if roots[i] == nil {
			staging := to[i] + copySuffix
			if err := os.RemoveAll(staging); err != nil { // what an earlier, cut-off copy left
				cleanup()
				return err
			}
			if err := os.MkdirAll(staging, 0o755); err != nil {
				cleanup()
				return err
			}
			if roots[i], err = os.OpenRoot(staging); err != nil {
				cleanup()
				return err
			}
		}
		rt := roots[i]
		mode := fs.FileMode(h.Mode).Perm()
		if h.Mode&0o4000 != 0 {
			mode |= fs.ModeSetuid
		}
		if h.Mode&0o2000 != 0 {
			mode |= fs.ModeSetgid
		}
		if h.Mode&0o1000 != 0 {
			mode |= fs.ModeSticky
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if rel != "." {
				if err := rt.Mkdir(rel, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
					cleanup()
					return err
				}
			}
			dirs = append(dirs, dirTimes{i, rel, h.ModTime})
		case tar.TypeReg:
			f, err := rt.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				cleanup()
				return err
			}
			sum := sha256.New()
			_, err = io.CopyBuffer(io.MultiWriter(f, sum), tr, buf)
			if err == nil {
				err = f.Sync()
			}
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				cleanup()
				return fmt.Errorf("writing %s: %w", path.Join(to[i], rel), err)
			}
			got[h.Name] = hex.EncodeToString(sum.Sum(nil))
			files[i]++
			sizes[i] += h.Size
		case tar.TypeSymlink:
			if err := rt.Symlink(h.Linkname, rel); err != nil {
				cleanup()
				return err
			}
		case tar.TypeLink:
			j, first, err := entryName(h.Linkname, len(to))
			if err != nil || j != i {
				cleanup()
				return fmt.Errorf("the copy has a bad hard link %q", h.Linkname)
			}
			if err := rt.Link(first, rel); err != nil {
				cleanup()
				return err
			}
			continue // the first name already has its owner, permissions and times
		default:
			continue
		}
		if asRoot {
			if err := rt.Lchown(rel, h.Uid, h.Gid); err != nil {
				cleanup()
				return err
			}
		}
		if h.Typeflag == tar.TypeSymlink {
			continue
		}
		if err := rt.Chmod(rel, mode); err != nil {
			cleanup()
			return err
		}
		if h.Typeflag == tar.TypeReg {
			if err := rt.Chtimes(rel, h.ModTime, h.ModTime); err != nil {
				cleanup()
				return err
			}
		}
	}
	if want == nil {
		cleanup()
		return errors.New("the copy was cut off before its end (no checksums came)")
	}
	if len(want) != len(got) {
		cleanup()
		return fmt.Errorf("the copy has %d files but %d were sent", len(got), len(want))
	}
	for name, sum := range want {
		if subtle.ConstantTimeCompare([]byte(got[name]), []byte(sum)) != 1 {
			cleanup()
			return fmt.Errorf("%s arrived different from what was sent", name)
		}
	}
	for k := len(dirs) - 1; k >= 0; k-- { // innermost first: writing into a folder changes its time
		d := dirs[k]
		_ = roots[d.root].Chtimes(d.name, d.mtime, d.mtime)
	}
	for i, rt := range roots {
		if rt == nil {
			continue // the folder wasn't there on the other side
		}
		_ = rt.Close()
		roots[i] = nil
		staging := to[i] + copySuffix
		if err := syncDir(staging); err != nil {
			return err
		}
		kept := ""
		if full, err := holdsFiles(to[i]); err != nil {
			return err
		} else if full {
			kept = to[i] + ".before-move-" + time.Now().Format("20060102-150405")
			if err := os.Rename(to[i], kept); err != nil {
				return fmt.Errorf("%s already holds files and couldn't be renamed aside: %w (the copy is in %s)", to[i], err, staging)
			}
		} else {
			_ = os.Remove(to[i]) // an empty folder made before
		}
		if err := os.Rename(staging, to[i]); err != nil {
			return err
		}
		_ = syncDir(filepath.Dir(to[i]))
		if done != nil {
			done(Copied{Folder: to[i], Files: files[i], Bytes: sizes[i], KeptAs: kept})
		}
	}
	return nil
}

// entryName splits an archive name "<i>/<rest>" into the folder index and a path inside it.
func entryName(name string, n int) (int, string, error) {
	first, rest, _ := strings.Cut(name, "/")
	i, err := strconv.Atoi(first)
	if err != nil || i < 0 || i >= n {
		return 0, "", fmt.Errorf("the copy has an entry outside its folders: %q", name)
	}
	rest = strings.TrimSuffix(rest, "/")
	if rest == "" {
		return i, ".", nil
	}
	if !filepath.IsLocal(filepath.FromSlash(rest)) {
		return 0, "", fmt.Errorf("the copy has an entry outside its folders: %q", name)
	}
	return i, filepath.FromSlash(rest), nil
}

// holdsFiles: the folder exists and isn't empty.
func holdsFiles(dir string) (bool, error) {
	f, err := os.Open(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	names, err := f.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s: %w", dir, err)
	}
	return len(names) > 0, nil
}

func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Sync(); err != nil && !errors.Is(err, os.ErrInvalid) {
		return err
	}
	return nil
}

// --- the agent's side ---

func (s *Server) offerData(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST", http.StatusMethodNotAllowed)
		return
	}
	var req OfferRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Folders) == 0 {
		http.Error(w, "bad offer request", http.StatusBadRequest)
		return
	}
	if !s.sameVersion(w, req.Version) {
		return
	}
	size, err := MeasureData(req.Folders)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	t, err := randomHex(32)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	if s.offers == nil {
		s.offers = map[string]offer{}
	}
	now := s.clock()
	for k, o := range s.offers {
		if now.After(o.expires) {
			delete(s.offers, k)
		}
	}
	s.offers[ticketKey(t)] = offer{folders: req.Folders, expires: now.Add(offerTTL)}
	s.mu.Unlock()
	writeJSON(w, Offer{Ticket: t, DataSize: size})
}

func ticketKey(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// fetchData sends the folders a ticket names, once: the ticket is the only key it takes.
func (s *Server) fetchData(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET", http.StatusMethodNotAllowed)
		return
	}
	t, _ := strings.CutPrefix(r.Header.Get("Authorization"), ticketScheme)
	s.mu.Lock()
	o, ok := s.offers[ticketKey(t)]
	delete(s.offers, ticketKey(t))
	s.mu.Unlock()
	if t == "" || !ok || s.clock().After(o.expires) {
		http.Error(w, "that ticket isn't good (used already, or older than 15 minutes): run the move again", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", tarType)
	if err := WriteData(w, o.folders); err != nil {
		// headers are gone: cutting the stream short makes the other side throw the copy away
		panic(http.ErrAbortHandler)
	}
}

// receiveData puts data folders in place on this machine: fetched from another agent (a JSON request naming it),
// or sent as the request's body (a tar stream, from the HEMB machine).
func (s *Server) receiveData(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST", http.StatusMethodNotAllowed)
		return
	}
	var req ReceiveRequest
	var body io.Reader
	if strings.HasPrefix(r.Header.Get("Content-Type"), tarType) {
		req.Version = r.Header.Get(hdrVersion)
		if err := json.Unmarshal([]byte(r.Header.Get(hdrTo)), &req.To); err != nil {
			http.Error(w, "bad receive request", http.StatusBadRequest)
			return
		}
		body = r.Body
	} else if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.From == nil {
		http.Error(w, "bad receive request", http.StatusBadRequest)
		return
	}
	if len(req.To) == 0 {
		http.Error(w, "bad receive request: no folders", http.StatusBadRequest)
		return
	}
	if !s.sameVersion(w, req.Version) {
		return
	}
	if !s.install.TryLock() {
		http.Error(w, "this machine is already installing something: try again when it's done", http.StatusConflict)
		return
	}
	var change *changelock.Lock
	var once sync.Once
	unlock := func() { once.Do(func() { change.Release(); s.install.Unlock() }) }
	defer unlock()
	change, err := s.lock("receiving an app's data")
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	for _, d := range req.To {
		if err := checkDataFolder(d); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
	}
	if req.From != nil {
		resp, err := fetchFrom(r.Context(), *req.From)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		body = resp.Body
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	enc := json.NewEncoder(w)
	fl, _ := w.(http.Flusher)
	send := func(l installLine) {
		_ = enc.Encode(l)
		if fl != nil {
			fl.Flush()
		}
	}
	err = ReadData(bufio.NewReaderSize(body, 1<<20), req.To, func(c Copied) {
		send(installLine{Step: &Step{Label: dataStepLabel, Outcome: verbs.Outcome{Status: verbs.Done, Detail: c.Detail()}}})
	})
	unlock() // before the last line: the controller may ask for the next thing as soon as it reads it
	if err != nil {
		send(installLine{Error: err.Error()})
		return
	}
	send(installLine{Done: true})
}

// Detail is the line said for one folder copied.
func (c Copied) Detail() string {
	d := fmt.Sprintf("%s: %d files, %s, checked", c.Folder, c.Files, HumanBytes(c.Bytes))
	if c.KeptAs != "" {
		d += "; what was there before is kept as " + c.KeptAs
	}
	return d
}

// HumanBytes writes a size the way people read it.
func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

func (s *Server) sameVersion(w http.ResponseWriter, v string) bool {
	if v != s.Version && v != "dev" && s.Version != "dev" {
		http.Error(w, fmt.Sprintf("this machine runs HEMB %s and the one asking runs %s: installs need the same version on both (on the HEMB machine: hemb machine update)", s.Version, v), http.StatusConflict)
		return false
	}
	return true
}

// fetchFrom opens the data stream another agent offers.
func fetchFrom(ctx context.Context, src DataSource) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+src.Addr+"/v1/data/fetch", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", ticketScheme+src.Ticket)
	resp, err := streaming(src.Fingerprint).Do(req)
	if err != nil {
		return nil, fmt.Errorf("the machine with the data (%s): %w", src.Addr, err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, fmt.Errorf("the machine with the data (%s): %w", src.Addr, answerError(resp))
	}
	return resp, nil
}

// streaming is a pinned client with no limit on the whole request (a copy can take hours), only on the wait for
// an answer to start.
func streaming(fp string) *http.Client {
	c := pinned(fp, 0)
	c.Transport.(*http.Transport).ResponseHeaderTimeout = 2 * time.Minute
	return c
}

// --- the HEMB machine's side ---

// OfferData asks the agent for a ticket to fetch folders from its machine.
func (c *Client) OfferData(ctx context.Context, req OfferRequest) (Offer, error) {
	var o Offer
	resp, err := c.do(ctx, http.MethodPost, "/v1/data/offer", req)
	if err != nil {
		var nf notFound
		if errors.As(err, &nf) {
			return o, ErrOldAgent
		}
		return o, err
	}
	defer resp.Body.Close()
	return o, json.NewDecoder(resp.Body).Decode(&o)
}

// Source is where another agent fetches what this one offered.
func (c *Client) Source(o Offer) DataSource {
	return DataSource{Addr: c.Addr, Fingerprint: c.Fingerprint, Ticket: o.Ticket}
}

// FetchData opens the stream of what the agent offered, for this machine to read (ReadData).
func (c *Client) FetchData(ctx context.Context, o Offer) (io.ReadCloser, error) {
	resp, err := fetchFrom(ctx, c.Source(o))
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// ReceiveData has the agent fetch data folders from another agent and put them in place, reporting each folder.
func (c *Client) ReceiveData(ctx context.Context, req ReceiveRequest, progress func(Step)) error {
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return c.receive(ctx, strings.NewReader(string(b)), "application/json", nil, progress)
}

// SendData sends this machine's data folders (WriteData's stream) to the agent, which puts them at to.
func (c *Client) SendData(ctx context.Context, version string, folders, to []string, progress func(Step)) error {
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(WriteData(pw, folders)) }()
	defer pr.Close()
	dest, _ := json.Marshal(to)
	return c.receive(ctx, pr, tarType, map[string]string{hdrVersion: version, hdrTo: string(dest)}, progress)
}

func (c *Client) receive(ctx context.Context, body io.Reader, ctype string, hdr map[string]string, progress func(Step)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+c.Addr+"/v1/data/receive", body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", ctype)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := streaming(c.Fingerprint).Do(req)
	if err != nil {
		return fmt.Errorf("the agent at %s: %w", c.Addr, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return ErrOldAgent
	default:
		return answerError(resp)
	}
	_, err = readSteps(ctx, resp.Body, "copy", progress)
	return err
}
