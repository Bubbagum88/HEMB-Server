package verbs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
)

// A program's API hands a password back masked, so api-ensure can't see that a password it once gave a program
// (qBittorrent's, in Sonarr's download client) has since changed: a new login set from the Logins tab, or
// hemb options. So HEMB remembers a fingerprint of each secret it sent, per object and field, and an object whose
// secret no longer matches what HEMB holds now is updated like any other difference.
//
// The fingerprints are SHA-256 of the value, kept in SentFile (mode 0600, in HEMB's state folder, beside files
// that hold the secrets themselves). No file (tests, a dry run): nothing is remembered, and secrets are never
// compared, as before.

// SentFile is where the fingerprints are kept; set by the hemb command. Empty: off.
var SentFile = ""

var sentMu sync.Mutex

func sentKey(c catalog.Component, s catalog.Step, vars map[string]string, what string) string {
	return fmt.Sprintf("%s>%s|%s|%s", c.ID, vars["provider.id"], s.Collection, what)
}

func fingerprint(key, field, value string) string {
	sum := sha256.Sum256([]byte(key + "\x00" + field + "\x00" + value))
	return hex.EncodeToString(sum[:])
}

func readSent() map[string]string {
	m := map[string]string{}
	if SentFile == "" {
		return m
	}
	if b, err := os.ReadFile(SentFile); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// changedSecrets names the secret fields whose value differs from the one HEMB last sent (never the values).
func changedSecrets(key string, data map[string]string, secret map[string]bool) []string {
	if SentFile == "" || len(secret) == 0 {
		return nil
	}
	sentMu.Lock()
	sent := readSent()
	sentMu.Unlock()
	var out []string
	for f := range secret {
		if was, ok := sent[key+"|"+f]; ok && was != fingerprint(key, f, data[f]) {
			out = append(out, f+" changed in HEMB (a new login)")
		}
	}
	sort.Strings(out)
	return out
}

// noteSent remembers the secrets an object now holds.
func noteSent(key string, data map[string]string, secret map[string]bool) {
	if SentFile == "" || len(secret) == 0 {
		return
	}
	sentMu.Lock()
	defer sentMu.Unlock()
	sent := readSent()
	changed := false
	for f := range secret {
		fp := fingerprint(key, f, data[f])
		if sent[key+"|"+f] != fp {
			sent[key+"|"+f], changed = fp, true
		}
	}
	if !changed {
		return
	}
	b, _ := json.MarshalIndent(sent, "", "  ")
	_ = os.MkdirAll(filepath.Dir(SentFile), 0o700)
	_ = atomicfile.Write(SentFile, b, 0o600)
}
