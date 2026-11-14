package backup

import (
	"testing"
	"time"
)

func TestParseSummary(t *testing.T) {
	out := []byte(`{"message_type":"status","percent_done":0.5}
{"message_type":"summary","files_new":3,"data_added":1048576,"total_bytes_processed":5000000000,"snapshot_id":"abc123"}
`)
	s := ParseSummary(out)
	if s.SnapshotID != "abc123" || s.DataAdded != 1048576 || s.TotalBytes != 5000000000 {
		t.Fatalf("got %+v", s)
	}
}

func TestNextRun(t *testing.T) {
	loc := time.FixedZone("CST", -6*3600)
	before := time.Date(2026, 11, 14, 2, 0, 0, 0, loc)
	if got := NextRun(before, "03:30"); !got.Equal(time.Date(2026, 11, 14, 3, 30, 0, 0, loc)) {
		t.Errorf("same day: %v", got)
	}
	after := time.Date(2026, 11, 14, 4, 0, 0, 0, loc)
	if got := NextRun(after, "03:30"); !got.Equal(time.Date(2026, 11, 15, 3, 30, 0, 0, loc)) {
		t.Errorf("next day: %v", got)
	}
}

func TestHumanBytes(t *testing.T) {
	for in, want := range map[int64]string{999: "999 B", 1500: "1.5 kB", 2_500_000_000: "2.5 GB"} {
		if got := HumanBytes(in); got != want {
			t.Errorf("%d: %q want %q", in, got, want)
		}
	}
}
