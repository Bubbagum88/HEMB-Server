package agent

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
)

// CodeTTL is how long a pairing code works.
const CodeTTL = 15 * time.Minute

// maxTries is how many wrong pairing attempts a code survives.
const maxTries = 5

var codeAlphabet = base32.NewEncoding("ABCDEFGHJKLMNPQRSTUVWXYZ23456789").WithPadding(base32.NoPadding) // no I, O, 0, 1

// NewCode makes a pairing code (60 random bits, like K7QM-2XRA-PDNE) and saves it in dir/pair-code (0600), where
// the running agent reads it. A new code replaces the old one.
func NewCode(dir string) (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	s := codeAlphabet.EncodeToString(b)[:12]
	code := s[:4] + "-" + s[4:8] + "-" + s[8:]
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return code, atomicfile.Write(filepath.Join(dir, "pair-code"), []byte(code+"\n"), 0o600)
}

// currentCode is the saved code while it is fresh ("" when there is none or it expired).
func currentCode(dir string, now time.Time) string {
	p := filepath.Join(dir, "pair-code")
	st, err := os.Stat(p)
	if err != nil || now.Sub(st.ModTime()) > CodeTTL {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return normalize(string(b))
}

func dropCode(dir string) { _ = os.Remove(filepath.Join(dir, "pair-code")) }

// normalize lets the code be typed in any case, with or without dashes and spaces.
func normalize(code string) string {
	r := strings.NewReplacer("-", "", " ", "", "\n", "", "\r", "", "\t", "")
	return strings.ToUpper(r.Replace(code))
}

// proof is what one side sends to show it knows the code, bound to this attempt (nonce) and to the agent's
// certificate as the controller saw it (fingerprint).
func proof(code, role, nonce, fingerprint string) string {
	m := hmac.New(sha256.New, []byte(normalize(code)))
	m.Write([]byte("hemb-pair-v1\x00" + role + "\x00" + nonce + "\x00" + fingerprint))
	return hex.EncodeToString(m.Sum(nil))
}

func proofOK(code, role, nonce, fingerprint, got string) bool {
	want := proof(code, role, nonce, fingerprint)
	return hmac.Equal([]byte(want), []byte(got))
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

var errBadCode = errors.New("the pairing code doesn't match (or it expired: run sudo hemb agent code on that machine for a new one)")
