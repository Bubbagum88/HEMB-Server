package events

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAddKeepsRecentAndRotatesTheFile(t *testing.T) {
	dir := t.TempDir()
	oldFile, oldMax := file, MaxBytes
	defer func() { file, MaxBytes = oldFile, oldMax }()
	file, MaxBytes = filepath.Join(dir, "state", "events.jsonl"), 2000
	for i := 0; i < 200; i++ {
		Add("info", strings.Repeat("x", 50))
	}
	if r := Recent(5); len(r) != 5 || r[0].Level != "info" {
		t.Fatalf("recent: %+v", r)
	}
	for _, f := range []string{file, file + ".1", file + ".2", file + ".3"} {
		st, err := os.Stat(f)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if st.Size() > MaxBytes+200 {
			t.Errorf("%s is %d bytes", f, st.Size())
		}
	}
	if _, err := os.Stat(file + ".4"); !os.IsNotExist(err) {
		t.Error("more than 3 old files kept")
	}
	file = ""
	Add("info", "memory only") // no file: nothing written, nothing fails
}

func onDisk(t *testing.T) {
	t.Helper()
	old := []any{file, MaxBytes, HistoryBytes, HistoryBackups}
	file, ring, unsaved, problem = filepath.Join(t.TempDir(), "state", "events.jsonl"), nil, nil, ""
	t.Cleanup(func() {
		file, MaxBytes, HistoryBytes, HistoryBackups = old[0].(string), old[1].(int64), old[2].(int64), old[3].(int)
		ring, unsaved, problem = nil, nil, ""
	})
}

func texts(es []Event) string {
	var out []string
	for _, e := range es {
		out = append(out, e.Text)
	}
	return strings.Join(out, ",")
}

var isaac = Who{By: "isaac (web page)", From: "192.168.1.9", Job: "j1"}

// The history is on the disk, not in this process: another process (a restart, a terminal) reads it all, newest
// first, with both files in one order.
func TestHistoryIsReadFromTheDisk(t *testing.T) {
	onDisk(t)
	Record(isaac, Event{Kind: Job, Level: "info", Text: "a"})
	Add("broken", "b")
	Record(isaac, Event{Kind: Setting, Level: "done", Text: "c", Changes: []Change{{"jellyfin.vars.gpu", "none", "intel"}}})
	all, more, err := Find(Query{Limit: 2})
	if err != nil || !more || texts(all) != "c,b" {
		t.Fatalf("%v %v %+v", err, more, all)
	}
	older, more, _ := Find(Query{Limit: 2, Before: all[1].Time})
	if more || texts(older) != "a" || older[0].By != isaac.By || older[0].From != isaac.From || older[0].Job != "j1" {
		t.Fatalf("the next page: %v %+v", more, older)
	}
	for q, want := range map[Query]string{{Words: "INTEL isaac"}: "c", {Words: "intel nobody"}: "", {Kind: "changes"}: "c,a", {Kind: "checks"}: "b",
		{Kind: "problems"}: "b", {Kind: Setting}: "c", {Job: "j1"}: "c,a"} {
		if got, _, _ := Find(q); texts(got) != want {
			t.Errorf("%+v: %q, want %q", q, texts(got), want)
		}
	}
}

// Reading back to front works across the blocks it reads, lines longer than one, and rotated files.
func TestReadsLongLinesAndOldFiles(t *testing.T) {
	onDisk(t)
	HistoryBytes = 150 << 10
	var want []string
	for i := range 30 {
		text := fmt.Sprintf("%d%s", i, strings.Repeat("ö", i*2500))
		want = append([]string{text}, want...)
		Record(isaac, Event{Kind: Job, Text: text})
	}
	if _, err := os.Stat(historyFile() + ".2"); err != nil {
		t.Fatalf("nothing was rotated: %v", err)
	}
	if got, _, err := Find(Query{}); err != nil || texts(got) != strings.Join(want, ",") {
		t.Fatalf("%d entries, %v", len(got), err)
	}
}

// A flapping connection never pushes a change out, and when the history itself drops its oldest part it says so.
func TestChecksDontPushOutChanges(t *testing.T) {
	onDisk(t)
	MaxBytes = 2000
	Record(isaac, Event{Kind: Setting, Text: "kept"})
	for range 500 {
		Add("broken", strings.Repeat("x", 50))
	}
	if got, _, _ := Find(Query{Kind: "changes"}); texts(got) != "kept" {
		t.Fatalf("%q", texts(got))
	}
	HistoryBytes, HistoryBackups = 1000, 1
	for range 60 {
		Record(isaac, Event{Kind: Setting, Text: "more"})
	}
	if got, _, _ := Find(Query{Kind: "changes"}); !strings.Contains(texts(got), "oldest part of the history was deleted") {
		t.Fatalf("%q", texts(got))
	}
}

// Half a line, from a power cut, costs only itself.
func TestHalfALine(t *testing.T) {
	onDisk(t)
	Record(isaac, Event{Kind: Job, Text: "a"})
	f, err := os.OpenFile(historyFile(), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"time":"2026-12-3`)
	f.Close()
	Record(isaac, Event{Kind: Job, Text: "b"})
	if got, _, _ := Find(Query{}); texts(got) != "b,a" {
		t.Fatalf("%q", texts(got))
	}
}

// What can't be written is said, still shown, and written once it can be.
func TestAFailedWriteIsSaidAndCaughtUp(t *testing.T) {
	onDisk(t)
	dir := filepath.Dir(file)
	if err := os.WriteFile(dir, nil, 0o600); err != nil { // a file where the folder should be: works as root too
		t.Fatal(err)
	}
	Record(isaac, Event{Kind: Job, Text: "a"})
	got, _, _ := Find(Query{})
	if Problem() == "" || texts(got) != "a" {
		t.Fatalf("problem %q, %q", Problem(), texts(got))
	}
	_ = os.Remove(dir)
	Record(isaac, Event{Kind: Job, Text: "b"})
	unsavedLeft := len(unsaved)
	if got, _, err := Find(Query{}); Problem() != "" || unsavedLeft != 0 || err != nil || texts(got) != "b,a" {
		t.Fatalf("problem %q, %d left, %v, %q", Problem(), unsavedLeft, err, texts(got))
	}
}

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"GET http://isaac:hunter2@nas/x failed":        "GET http://(hidden)@nas/x failed",
		"http://x/?api_key=abc123&y=1":                 "http://x/?api_key=(hidden)&y=1",
		`{"password": "hunter2", "a": 1}`:              `{"password": (hidden), "a": 1}`,
		"mount -o username=x,password=hunter2,ro":      "mount -o username=x,password=(hidden),ro",
		"Authorization: Bearer abcdef123456":           "Authorization: Bearer (hidden)",
		"wrong password: wait 5 seconds":               "wrong password: wait 5 seconds",
		"JELLYFIN_ADMIN_PASSWORD='a b' was refused":    "JELLYFIN_ADMIN_PASSWORD=(hidden) was refused",
		"on http://nas:8096 the pass works @ midnight": "on http://nas:8096 the pass works @ midnight",
	} {
		if got := Clean(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestCSV(t *testing.T) {
	onDisk(t)
	Record(isaac, Event{Kind: Setting, Text: `=HYPERLINK("x")`, Changes: []Change{{"tz", "", "UTC"}, {"puid", "1", ""}}})
	var b bytes.Buffer
	if err := WriteCSV(&b, Query{}); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&b).ReadAll()
	if err != nil || len(rows) != 2 || rows[1][6] != `'=HYPERLINK("x")` || rows[1][7] != "tz: UTC\npuid: not set any more (was 1)" {
		t.Fatalf("%v %q", err, rows)
	}
}

func TestSummary(t *testing.T) {
	got := summary([]Change{{"mealie", "", InHome}, {"mealie.install", "", "true"}, {"plex", InHome, ""}, {"plex.host", "nas", ""}, {"tz", "UTC", "CET"}})
	if got != "added mealie; took plex out of this home; changed tz" {
		t.Error(got)
	}
}
