package agent

// Updating an agent: the HEMB that manages the home sends its own build, the agent checks that the build runs on
// this machine and reports the version it was sent for, keeps the build it runs now as <exe>.old, swaps the new one
// in with one rename, answers, and then starts again as the new build. Without this every HEMB update left each
// paired machine refusing installs ("update both to the same version") until someone copied the binary by hand.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// MaxBuild is the largest build an agent accepts (a HEMB build is about 20 MB; the catalog is inside it).
const MaxBuild = 256 << 20

// UpdateAnswer is what the agent says after an update.
type UpdateAnswer struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Already bool   `json:"already,omitempty"` // it already ran that version: nothing changed
}

const (
	hdrVersion = "X-Hemb-Version" // the version the build says it is (hemb version)
	hdrSHA256  = "X-Hemb-Sha256"  // of the build, so a cut-off upload is never swapped in
	hdrArch    = "X-Hemb-Arch"    // GOARCH of the build
)

// ErrOldAgent: the agent is older than updates; it has to be updated by hand once.
var ErrOldAgent = errors.New("that machine's agent is older than this HEMB: update it (hemb machine update; an agent from before that command is copied there by hand once, docs/machines.md)")

// runVersion runs `<exe> version` and returns what it printed.
var runVersion = func(ctx context.Context, exe string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "version").CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (s *Server) executable() (string, error) {
	exe := s.Executable
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return "", err
		}
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return exe, nil
}

func (s *Server) update(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST", http.StatusMethodNotAllowed)
		return
	}
	want := strings.TrimSpace(r.Header.Get(hdrVersion))
	sum := strings.ToLower(strings.TrimSpace(r.Header.Get(hdrSHA256)))
	if want == "" || len(sum) != 64 {
		http.Error(w, "bad update request", http.StatusBadRequest)
		return
	}
	if a := r.Header.Get(hdrArch); a != "" && a != runtime.GOARCH {
		http.Error(w, fmt.Sprintf("that build is for %s and this machine is %s: send a build made for %s", a, runtime.GOARCH, runtime.GOARCH), http.StatusUnprocessableEntity)
		return
	}
	if want == s.Version && want != "dev" && r.URL.Query().Get("force") == "" {
		writeJSON(w, UpdateAnswer{From: s.Version, To: want, Already: true})
		return
	}
	got, err := s.updateLocked(r.Context(), r.Body, sum, want)
	if err != nil {
		var bad badBuild
		var b busy
		switch {
		case errors.As(err, &bad):
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		case errors.As(err, &b):
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, UpdateAnswer{From: s.Version, To: got}) // the locks are free by now: the next request isn't refused
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
	if s.Restart != nil {
		s.Restart() // after this answer is out: the program then stops serving and starts again as the new build
	}
}

// updateLocked swaps the build in while holding the install and change locks.
func (s *Server) updateLocked(ctx context.Context, body io.Reader, sum, want string) (string, error) {
	if !s.install.TryLock() {
		return "", busy{"this machine is installing something: try again when it's done"}
	}
	defer s.install.Unlock()
	l, err := s.lock("updating HEMB")
	if err != nil {
		return "", busy{err.Error()}
	}
	defer l.Release()
	exe, err := s.executable()
	if err != nil {
		return "", fmt.Errorf("can't tell where this agent's program is: %w", err)
	}
	return s.swapIn(ctx, exe, io.LimitReader(body, MaxBuild+1), sum, want)
}

// busy: another change is running on this machine.
type busy struct{ msg string }

func (b busy) Error() string { return b.msg }

// badBuild is an update that was refused because of the build itself (cut off, doesn't run here, wrong version).
type badBuild struct{ msg string }

func (b badBuild) Error() string { return b.msg }

// swapIn writes the build beside exe, checks it, keeps exe as exe.old and renames the build over exe. It returns
// the version the new build reports.
func (s *Server) swapIn(ctx context.Context, exe string, body io.Reader, sum, want string) (string, error) {
	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, ".hemb-update-*")
	if err != nil {
		return "", fmt.Errorf("can't write the new build beside %s: %w", exe, err)
	}
	keep := false
	defer func() {
		if !keep {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), body)
	if err != nil {
		return "", fmt.Errorf("receiving the build: %w", err)
	}
	if n > MaxBuild {
		return "", badBuild{fmt.Sprintf("the build is bigger than %d MB", MaxBuild>>20)}
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return "", badBuild{"the build arrived damaged or cut off (checksum differs): nothing was changed"}
	}
	if err := tmp.Chmod(0o755); err != nil {
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	run := s.RunVersion
	if run == nil {
		run = runVersion
	}
	out, err := run(ctx, tmp.Name())
	if err != nil {
		if out == "" {
			out = err.Error()
		}
		return "", badBuild{"the new build doesn't run on this machine (" + firstLineOf(out) + "): build it for this machine's processor (an old Intel or AMD needs GOAMD64=v1), nothing was changed"}
	}
	got := strings.TrimSpace(strings.TrimPrefix(firstLineOf(out), "hemb"))
	if got != want {
		return "", badBuild{fmt.Sprintf("the new build says it is %q, not %s: nothing was changed", got, want)}
	}
	old := exe + ".old"
	if err := os.Remove(old); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if err := os.Link(exe, old); err != nil { // a second name for the build running now: exe is never missing
		if err := copyFile(exe, old); err != nil {
			return "", fmt.Errorf("keeping the old build as %s: %w", old, err)
		}
	}
	if err := os.Rename(tmp.Name(), exe); err != nil {
		return "", fmt.Errorf("putting the new build in place: %w", err)
	}
	keep = true
	if d, err := os.Open(dir); err == nil { // the rename survives a power cut
		_ = d.Sync()
		d.Close()
	}
	return got, nil
}

func copyFile(from, to string) error {
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, b, 0o755)
}

func firstLineOf(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// Update sends the build at exe (which reports version, and is built for arch) to the agent, which swaps it in
// and starts again. It returns the agent's answer.
func (c *Client) Update(ctx context.Context, exe, version, arch string, force bool) (UpdateAnswer, error) {
	var a UpdateAnswer
	b, err := os.ReadFile(exe)
	if err != nil {
		return a, err
	}
	sum := sha256.Sum256(b)
	path := "/v1/update"
	if force {
		path += "?force=1"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+c.Addr+path, bytes.NewReader(b))
	if err != nil {
		return a, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(hdrVersion, version)
	req.Header.Set(hdrSHA256, hex.EncodeToString(sum[:]))
	req.Header.Set(hdrArch, arch)
	t := c.Timeout
	if t == 0 {
		t = 5 * time.Minute
	}
	resp, err := pinned(c.Fingerprint, t).Do(req)
	if err != nil {
		return a, fmt.Errorf("the agent at %s: %w", c.Addr, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return a, ErrOldAgent
	default:
		return a, answerError(resp)
	}
	return a, json.NewDecoder(resp.Body).Decode(&a)
}
