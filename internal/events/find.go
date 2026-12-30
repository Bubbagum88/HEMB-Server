package events

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// Query picks events; zero values pick everything.
type Query struct {
	Words  string    // every word must be somewhere in the entry
	Kind   string    // setting, job, step, access; "changes": all of those; "checks": what checks saw; "problems"
	Job    string    // one job's entries
	Before time.Time // older than this: the next page
	Since  time.Time
	Limit  int // 0: all
}

func (q Query) matches(e Event) bool {
	switch q.Kind {
	case "":
	case "changes":
		if e.Kind == "" {
			return false
		}
	case "checks":
		if e.Kind != "" {
			return false
		}
	case "problems":
		if e.Level != "failed" && e.Level != "broken" {
			return false
		}
	default:
		if e.Kind != q.Kind {
			return false
		}
	}
	if (q.Job != "" && e.Job != q.Job) || (!q.Before.IsZero() && !e.Time.Before(q.Before)) {
		return false
	}
	if q.Words == "" {
		return true
	}
	hay := []string{e.Text, e.By, e.From, e.Job, e.Level}
	for _, c := range e.Changes {
		hay = append(hay, c.What, c.Old, c.New)
	}
	all := strings.ToLower(strings.Join(hay, "\n"))
	for _, w := range strings.Fields(strings.ToLower(q.Words)) {
		if !strings.Contains(all, w) {
			return false
		}
	}
	return true
}

// Find returns the matching events, newest first, read from the disk; more says older ones match too.
func Find(q Query) (out []Event, more bool, err error) {
	err = Each(q, func(e Event) bool {
		if q.Limit > 0 && len(out) == q.Limit {
			more = true
			return false
		}
		out = append(out, e)
		return true
	})
	return out, more, err
}

// Each calls f with every matching event, newest first, until f returns false.
func Each(q Query, f func(Event) bool) error {
	mu.Lock()
	waiting := append([]Event(nil), unsaved...)
	if file == "" {
		waiting = append([]Event(nil), ring...)
	}
	streams := []*stream{{mem: waiting}}
	if file != "" {
		streams = append(streams, open(historyFile(), HistoryBackups), open(file, Backups))
	}
	mu.Unlock() // the files are open: a rotation from now on doesn't move them under the reader
	defer func() {
		for _, s := range streams {
			s.close()
		}
	}()
	for {
		var newest *stream
		for _, s := range streams {
			if e, ok := s.peek(); ok && (newest == nil || e.Time.After(newest.head.Time)) {
				newest = s
			}
		}
		if newest == nil {
			break
		}
		e := *newest.head
		newest.head = nil
		if !q.Since.IsZero() && e.Time.Before(q.Since) {
			break
		}
		if q.matches(e) && !f(e) {
			break
		}
	}
	for _, s := range streams {
		if s.err != nil {
			return s.err
		}
	}
	return nil
}

// stream reads one record from its end: the entries in memory, or a file and its older ones, back to front.
type stream struct {
	mem   []Event
	files []*os.File // newest first
	head  *Event
	pos   int64  // where the unread part of files[0] ends; -1: not looked at yet
	buf   []byte // read, not handed out yet: the end of it is the newest
	err   error
}

func open(path string, backups int) *stream {
	s := &stream{pos: -1}
	for i := 0; i <= backups; i++ {
		p := path
		if i > 0 {
			p = fmt.Sprintf("%s.%d", path, i)
		}
		f, err := os.Open(p)
		if err == nil {
			s.files = append(s.files, f)
		} else if !missing(err) {
			s.err = err
		}
	}
	return s
}

func (s *stream) close() {
	for _, f := range s.files {
		f.Close()
	}
}

func (s *stream) peek() (*Event, bool) {
	for s.head == nil {
		if n := len(s.mem); n > 0 {
			s.head, s.mem = &s.mem[n-1], s.mem[:n-1]
			break
		}
		line, ok := s.line()
		if !ok {
			return nil, false
		}
		var e Event
		if json.Unmarshal(line, &e) == nil && !e.Time.IsZero() { // half a line, from a power cut, is skipped
			s.head = &e
		}
	}
	return s.head, true
}

// line is the next line, from the end of the newest file to the start of the oldest.
func (s *stream) line() ([]byte, bool) {
	for {
		if i := bytes.LastIndexByte(s.buf, '\n'); i >= 0 {
			l := s.buf[i+1:]
			s.buf = s.buf[:i]
			if len(l) > 0 {
				return l, true
			}
			continue
		}
		if len(s.files) == 0 {
			return nil, false
		}
		if s.pos < 0 {
			st, err := s.files[0].Stat()
			if err != nil {
				s.err = err
				return nil, false
			}
			s.pos = st.Size()
		}
		if s.pos == 0 { // the start of this file
			l := s.buf
			s.files[0].Close()
			s.files, s.buf, s.pos = s.files[1:], nil, -1
			if len(l) > 0 {
				return l, true
			}
			continue
		}
		n := min(s.pos, 64<<10)
		chunk := make([]byte, n, n+int64(len(s.buf)))
		if _, err := s.files[0].ReadAt(chunk, s.pos-n); err != nil && err != io.EOF {
			s.err = err
			return nil, false
		}
		s.pos -= n
		s.buf = append(chunk, s.buf...)
	}
}

// WriteCSV writes the matching events for a spreadsheet, newest first.
func WriteCSV(w io.Writer, q Query) error {
	c := csv.NewWriter(w)
	_ = c.Write([]string{"time", "kind", "result", "who", "from", "job", "what", "changes"})
	err := Each(q, func(e Event) bool {
		var ch []string
		for _, x := range e.Changes {
			ch = append(ch, x.String())
		}
		row := []string{e.Time.Format(time.RFC3339), e.Kind, e.Level, e.By, e.From, e.Job, e.Text, strings.Join(ch, "\n")}
		for i, v := range row {
			if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) { // a spreadsheet would run it as a formula
				row[i] = "'" + v
			}
		}
		return c.Write(row) == nil
	})
	c.Flush()
	if err == nil {
		err = c.Error()
	}
	return err
}

// WriteJSON writes the matching events as they are kept: one JSON object per line, newest first.
func WriteJSON(w io.Writer, q Query) error {
	enc := json.NewEncoder(w)
	var werr error
	if err := Each(q, func(e Event) bool { werr = enc.Encode(e); return werr == nil }); err != nil {
		return err
	}
	return werr
}

func (c Change) String() string {
	switch {
	case c.Old == "":
		return c.What + ": " + c.New
	case c.New == "":
		return c.What + ": not set any more (was " + c.Old + ")"
	}
	return c.What + ": " + c.Old + " → " + c.New
}
