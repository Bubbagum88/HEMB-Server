package web

import (
	"context"
	"errors"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// Docker for the wizard: the Review step says when Docker can't run the apps, and when it is installed but
// stopped, a button starts it (the page runs as root, as the service does), instead of a command to type.

type dockerState struct {
	OK        bool   `json:"ok"`
	Detail    string `json:"detail"`
	Fix       string `json:"fix,omitempty"`
	Startable bool   `json:"startable"` // installed with Compose, not answering, and systemd can start it
}

// startDocker starts Docker now and at every boot (tests replace it).
var startDocker = func(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, "systemctl", "enable", "--now", "docker").CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			lines := strings.Split(msg, "\n")
			return errors.New(strings.TrimSpace(lines[len(lines)-1]))
		}
	}
	return err
}

// hasSystemd: the start button only appears where systemctl can start Docker (tests replace it).
var hasSystemd = func() bool { _, err := exec.LookPath("systemctl"); return err == nil }

// dockerSettle is how long the start button waits for Docker to answer after systemd started it.
var dockerSettle = 30 * time.Second

func readDockerState(ctx context.Context) dockerState {
	d := readDocker(ctx)
	c := ops.DockerCheck(d)
	return dockerState{OK: c.OK, Detail: c.Detail, Fix: c.Fix, Startable: startable(d)}
}

func startable(d sysinfo.Docker) bool {
	can, _ := canInstall()
	return can && d.Installed && d.Compose != "" && !d.Reachable && hasSystemd()
}

// handleDocker: GET says how Docker is; POST starts it, then waits until it answers.
func (s *Server) handleDocker(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	st := readDockerState(ctx)
	cancel()
	if r.Method != http.MethodPost || st.OK {
		writeJSON(w, st)
		return
	}
	if !st.Startable {
		http.Error(w, "HEMB can't start Docker here: "+st.Detail+". Fix: "+st.Fix, http.StatusConflict)
		return
	}
	release, ok := s.editLock(w)
	if !ok {
		return
	}
	defer release()
	sctx, scancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer scancel()
	if err := startDocker(sctx); err != nil {
		http.Error(w, "couldn't start Docker: "+err.Error()+". Try: sudo systemctl enable --now docker", http.StatusInternalServerError)
		return
	}
	events.Record(s.who(r), events.Event{Kind: events.Setting, Level: "done", Text: "Docker started from the setup page (and set to start at every boot)"})
	for end := time.Now().Add(dockerSettle); ; {
		cctx, ccancel := context.WithTimeout(r.Context(), 8*time.Second)
		st = readDockerState(cctx)
		ccancel()
		if st.OK || time.Now().After(end) || r.Context().Err() != nil {
			break
		}
		time.Sleep(time.Second)
	}
	writeJSON(w, st)
}
