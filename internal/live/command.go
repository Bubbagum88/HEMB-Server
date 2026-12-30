package live

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// StopGrace is how long a command gets to end by itself once it's asked to stop.
const StopGrace = 10 * time.Second

// keepOutput is how much of a command's output is kept for its result: a long download prints megabytes, and only
// the end is ever read.
const keepOutput = 256 << 10

// Command runs a program and returns its output (the last part of a very long one), like CombinedOutput, reporting
// each line as it comes. When ctx ends, the program and everything it started are asked to stop, then made to:
// `docker compose` runs its work in a second process that would otherwise carry on, and keep HEMB waiting for it.
func Command(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out := &output{ctx: ctx}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = StopGrace
	ownGroup(cmd)
	err := cmd.Run()
	if ctx.Err() != nil {
		killGroup(cmd)
	}
	out.flush()
	if errors.Is(err, exec.ErrWaitDelay) && ctx.Err() == nil {
		err = nil // it ended well; something it left running still holds its output
	}
	return out.kept(), err
}

// output keeps a command's output and reports it line by line. Docker's download progress, many lines a second,
// is summed up in one note instead.
type output struct {
	ctx  context.Context
	mu   sync.Mutex
	all  []byte
	line []byte
	pull pull
	said time.Time
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.all = append(o.all, p...)
	if len(o.all) > 2*keepOutput {
		o.all = append([]byte(nil), o.all[len(o.all)-keepOutput:]...)
	}
	for _, c := range p {
		if c == '\n' || c == '\r' {
			o.end()
		} else if len(o.line) < 2000 {
			o.line = append(o.line, c)
		}
	}
	return len(p), nil
}

func (o *output) end() {
	s := strings.TrimSpace(ansi.ReplaceAllString(string(o.line), ""))
	o.line = o.line[:0]
	if s == "" {
		return
	}
	if o.pull.add(s) {
		touch(o.ctx, "")
		if time.Since(o.said) >= time.Second {
			o.said = time.Now()
			Say(o.ctx, o.pull.String())
		}
		return
	}
	Send(o.ctx, Event{Kind: Line, Text: s})
}

func (o *output) flush() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.end()
}

func (o *output) kept() []byte {
	o.mu.Lock()
	defer o.mu.Unlock()
	return bytes.Clone(o.all)
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

// pull follows an image download from docker compose's plain output: "<layer> Downloading 8.389MB".
type pull struct {
	parts map[string]*part
}

type part struct {
	bytes         float64
	fetched, done bool
}

var layerLine = regexp.MustCompile(`^([0-9a-f]{12}):? (Pulling fs layer|Waiting|Downloading|Verifying Checksum|Download complete|Extracting|Pull complete|Already exists)(.*)$`)
var size = regexp.MustCompile(`([\d.]+) ?([kKMG]?i?B)`)

// add takes a line in, and says whether it was about a download.
func (p *pull) add(line string) bool {
	m := layerLine.FindStringSubmatch(line)
	if m == nil {
		return false
	}
	if p.parts == nil {
		p.parts = map[string]*part{}
	}
	x := p.parts[m[1]]
	if x == nil {
		x = &part{}
		p.parts[m[1]] = x
	}
	switch m[2] {
	case "Downloading":
		if s := size.FindStringSubmatch(m[3]); s != nil {
			n, _ := strconv.ParseFloat(s[1], 64)
			x.bytes = max(x.bytes, n*map[byte]float64{'k': 1e3, 'K': 1e3, 'M': 1e6, 'G': 1e9, 'B': 1}[s[2][0]])
		}
	case "Verifying Checksum", "Download complete", "Extracting":
		x.fetched = true
	case "Pull complete", "Already exists":
		x.fetched, x.done = true, true
	}
	return true
}

func (p *pull) String() string {
	fetched, done, bytes := 0, 0, 0.0
	for _, x := range p.parts {
		bytes += x.bytes
		if x.fetched {
			fetched++
		}
		if x.done {
			done++
		}
	}
	n := len(p.parts)
	if fetched == n {
		return fmt.Sprintf("downloaded; unpacking, %d of %d parts done", done, n)
	}
	s := fmt.Sprintf("downloading: %d of %d parts done", fetched, n)
	if bytes >= 1e9 {
		s += fmt.Sprintf(", about %.1f GB so far", bytes/1e9)
	} else if bytes >= 1e6 {
		s += fmt.Sprintf(", about %.0f MB so far", bytes/1e6)
	}
	return s
}
