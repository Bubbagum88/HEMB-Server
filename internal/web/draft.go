package web

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
)

// The wizard's draft: on a first setup the answers live in the page until Install, so a reload or a closed tab
// used to lose them. The page sends its answers after each step and the server keeps them beside the config,
// without passwords, tokens or keys; the next visit opens where the person was. Install (a successful save)
// removes the draft, since from then on the saved setup is the answers.

const draftMax = 256 << 10

func (s *Server) draftPath() string {
	return filepath.Join(filepath.Dir(s.ConfigPath), "setup-draft.json")
}

// readDraft is the saved draft, or nil when there is none or it can't be read (a broken draft only costs the
// person their unsaved answers; it never stops setup).
func (s *Server) readDraft() json.RawMessage {
	b, err := os.ReadFile(s.draftPath())
	if err != nil || len(b) > draftMax || !json.Valid(b) {
		return nil
	}
	return b
}

func (s *Server) dropDraft() {
	if err := os.Remove(s.draftPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return // left behind: the next save or Install tries again; a stale draft is never applied by itself
	}
}

// handleDraft: POST stores the page's draft (an empty body or {} deletes it).
func (s *Server) handleDraft(w http.ResponseWriter, r *http.Request) {
	var d map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, draftMax)).Decode(&d); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	if _, configured, err := s.loadConfig(); err == nil && configured {
		http.Error(w, "setup is saved already; change it on the Review page", http.StatusConflict)
		return
	}
	if len(d) == 0 {
		s.dropDraft()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	scrubSecrets(d)
	b, err := json.Marshal(d)
	if err == nil {
		if err = os.MkdirAll(filepath.Dir(s.draftPath()), 0o700); err == nil {
			err = atomicfile.Write(s.draftPath(), b, 0o600)
		}
	}
	if err != nil {
		http.Error(w, "couldn't keep the answers: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// scrubSecrets removes every value whose key names a secret, at any depth: the page never sends one, and the
// server makes sure a draft can't hold one anyway.
func scrubSecrets(v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			l := strings.ToLower(k)
			if strings.Contains(l, "pass") || strings.Contains(l, "secret") || strings.Contains(l, "token") || strings.Contains(l, "key") {
				delete(t, k)
				continue
			}
			scrubSecrets(x)
		}
	case []any:
		for _, x := range t {
			scrubSecrets(x)
		}
	}
}
