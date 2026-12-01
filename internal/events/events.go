// Package events is HEMB's log of what it did and found: kept in memory for the dashboard and appended
// to /var/lib/hemb/events.jsonl (one JSON object per line) when that's writable.
package events

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Event struct {
	Time  time.Time `json:"time"`
	Level string    `json:"level"` // done, needs-you, failed, info, ok, broken
	Text  string    `json:"text"`
}

var (
	mu   sync.Mutex
	ring []Event
	File = "/var/lib/hemb/events.jsonl"
)

const keep = 300

// The file is rotated when it passes MaxBytes, keeping Backups older files (events.jsonl.1 is the newest), so a
// small SD card never fills up with HEMB's log.
var (
	MaxBytes int64 = 1 << 20
	Backups        = 3
)

func Add(level, text string) {
	e := Event{Time: time.Now(), Level: level, Text: text}
	mu.Lock()
	ring = append(ring, e)
	if len(ring) > keep {
		ring = ring[len(ring)-keep:]
	}
	mu.Unlock()
	if File == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(File), 0o755); err != nil {
		return
	}
	fileMu.Lock()
	defer fileMu.Unlock()
	f, err := os.OpenFile(File, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	b, _ := json.Marshal(e)
	_, _ = f.Write(append(b, '\n'))
	st, err := f.Stat()
	f.Close()
	if err == nil && st.Size() > MaxBytes {
		rotate(File)
	}
}

var fileMu sync.Mutex // one writer at a time inside this process, so a rotation doesn't lose a line

// rotate moves events.jsonl to .1, .1 to .2 and so on, dropping the oldest.
func rotate(path string) {
	_ = os.Remove(fmt.Sprintf("%s.%d", path, Backups))
	for i := Backups - 1; i >= 1; i-- {
		_ = os.Rename(fmt.Sprintf("%s.%d", path, i), fmt.Sprintf("%s.%d", path, i+1))
	}
	if Backups > 0 {
		_ = os.Rename(path, path+".1")
	} else {
		_ = os.Remove(path)
	}
}

// Recent returns the newest events first.
func Recent(n int) []Event {
	mu.Lock()
	defer mu.Unlock()
	out := make([]Event, 0, n)
	for i := len(ring) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, ring[i])
	}
	return out
}
