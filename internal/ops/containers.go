package ops

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/stacks"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// Docker-state checks (docs/container-practices.md M1, M2, C4). A probe says whether an app answers; Docker says
// whether it is well: a crashing app with restart: unless-stopped answers between crashes, and a container the
// kernel killed for memory just comes back. These read the same docker inspect the stack listing already makes,
// and never start, stop or change a container (except StartNeverStarted, once after a restart).

// DockerHealth is Docker's view of one app: all its containers, and one plain sentence for the worst of them.
type DockerHealth struct {
	OK         bool              `json:"ok"`
	Detail     string            `json:"detail"`
	Fix        string            `json:"fix,omitempty"`
	Containers []ContainerHealth `json:"containers"`
}

// ContainerHealth is one container of an app, judged.
type ContainerHealth struct {
	Service string             `json:"service"`
	State   string             `json:"state"`
	OK      bool               `json:"ok"`
	Detail  string             `json:"detail"`
	Fix     string             `json:"fix,omitempty"`
	Docker  stacks.DockerState `json:"docker"`
}

// RecentStart is how soon after a restart an app still counts as possibly crashing over and over. Docker's own
// back-off between restarts grows to a minute and starts over once a container stays up 10 seconds, so an app
// that keeps failing is never up for long.
const RecentStart = 10 * time.Minute

// now is replaceable in tests.
var now = time.Now

// dockerHealth judges the containers of every app HEMB installs on this machine. Apps that HEMB doesn't install
// here (on another machine, or someone else's stack) get nothing: their Docker isn't HEMB's to read.
func dockerHealth(cfg config.Config, nodes []NodeStatus, projects []stacks.Project) map[string]*DockerHealth {
	byProject := map[string]stacks.Project{}
	for _, p := range projects {
		if p.HEMB {
			byProject[p.Name] = p
		}
	}
	out := map[string]*DockerHealth{}
	for _, n := range nodes {
		if !n.Install || !n.Local { // on another machine: remoteDockerHealth asks its agent
			continue
		}
		p, ok := byProject["hemb-"+n.ID]
		if !ok || len(p.Services) == 0 {
			// Only a problem once HEMB has started it: before the first apply there is nothing to find.
			if in, ok := ReadInstalled(cfg, n.ID); ok && in.Removed == nil {
				out[n.ID] = &DockerHealth{Detail: "its containers aren't on this machine any more (taken down outside HEMB?)",
					Fix: "sudo hemb apply starts it again"}
			}
			continue
		}
		out[n.ID] = judgeApp(p)
	}
	return out
}

// agentStacks reaches a paired machine's agent for its Compose projects (tests replace it).
var agentStacks = func(cfg config.Config, host string) (interface {
	Stacks(ctx context.Context) ([]stacks.Project, error)
}, error) {
	return agent.For(cfg, host)
}

// remoteDockerHealth asks the agent of each machine HEMB installed apps on for Docker's record of their containers,
// and judges them as on this machine. A machine that doesn't answer, an agent older than this question, or Docker
// down there gives nothing: the app's own check and the power-cut checks already say the machine is off.
func remoteDockerHealth(ctx context.Context, cfg config.Config, nodes []NodeStatus) map[string]*DockerHealth {
	hosts := map[string][]string{} // host -> app ids installed there
	for _, n := range nodes {
		if n.Install && !n.Local && n.Host != "" {
			hosts[strings.ToLower(n.Host)] = append(hosts[strings.ToLower(n.Host)], n.ID)
		}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := map[string]*DockerHealth{}
	for host, ids := range hosts {
		wg.Add(1)
		go func(host string, ids []string) {
			defer wg.Done()
			c, err := agentStacks(cfg, host)
			if err != nil {
				return
			}
			cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			projects, err := c.Stacks(cctx)
			if err != nil {
				return
			}
			m, _ := cfg.MachineFor(host)
			byProject := map[string]stacks.Project{}
			for _, p := range projects {
				byProject[p.Name] = p
			}
			mu.Lock()
			defer mu.Unlock()
			for _, id := range ids {
				p, ok := byProject["hemb-"+id]
				if !ok || len(p.Services) == 0 {
					continue // not installed there yet, or taken down: the app's own check says it doesn't answer
				}
				h := judgeApp(p)
				where := "on " + m.Label(host)
				if h.Fix != "" {
					h.Fix = where + ": " + h.Fix
				}
				for i := range h.Containers {
					if h.Containers[i].Fix != "" {
						h.Containers[i].Fix = where + ": " + h.Containers[i].Fix
					}
				}
				out[id] = h
			}
		}(host, ids)
	}
	wg.Wait()
	return out
}

func judgeApp(p stacks.Project) *DockerHealth {
	h := &DockerHealth{OK: true}
	var bad, notes []string
	for _, s := range p.Services {
		c := judgeContainer(p.Name, s)
		h.Containers = append(h.Containers, c)
		label := s.Name
		if len(p.Services) == 1 {
			label = ""
		}
		if !c.OK {
			if h.OK {
				h.Fix = c.Fix // the first broken container's fix is the one to do first
			}
			h.OK = false
			bad = append(bad, withLabel(label, c.Detail))
		} else if c.Detail != "" && c.Detail != "running" && c.Detail != "finished its one-off job" {
			notes = append(notes, withLabel(label, c.Detail))
		}
	}
	switch {
	case !h.OK:
		h.Detail = strings.Join(bad, "; ")
	case len(notes) > 0:
		h.Detail = strings.Join(notes, "; ")
	default:
		h.Detail = "running"
		if n := running(h.Containers); n > 1 {
			h.Detail = fmt.Sprintf("all %d containers running", n)
		}
	}
	return h
}

func withLabel(label, detail string) string {
	if label == "" {
		return detail
	}
	return label + ": " + detail
}

func running(cs []ContainerHealth) int {
	n := 0
	for _, c := range cs {
		if c.State == "running" {
			n++
		}
	}
	return n
}

// judgeContainer reads one container's Docker state the way a person would want it told.
func judgeContainer(project string, s stacks.Service) ContainerHealth {
	d := s.Docker
	c := ContainerHealth{Service: s.Name, State: s.State, Docker: d}
	name := d.Container
	if name == "" {
		name = project + "-" + s.Name + "-1"
	}
	logs := "see why: sudo docker logs --tail 50 " + name
	oneOff := d.RestartPolicy == "" || d.RestartPolicy == "no"
	t := now()
	switch {
	case d.OOMKilled:
		c.Detail = "stopped because the machine ran out of memory"
		c.Fix = "free memory: add RAM or swap, take an app off, or move one to another machine (hemb plan shows what fits)"
		if d.MemoryLimitMB > 0 {
			c.Detail = fmt.Sprintf("stopped because it used all of its own memory limit (%d MB)", d.MemoryLimitMB)
			c.Fix = "give it a higher memory limit, or none: it needs more than that"
		}
		if d.Restarting || s.State == "running" {
			c.Detail = strings.Replace(c.Detail, "stopped", "killed", 1) + ", and Docker is restarting it"
		}
	case d.Restarting || s.State == "restarting":
		c.Detail = "keeps crashing: Docker is restarting it" + restarted(d.Restarts) + lastExit(d)
		c.Fix = logs
	case s.State == "running" && d.Health == "unhealthy":
		c.Detail = "running, but its own health check fails"
		if d.HealthLog != "" {
			c.Detail += ": " + firstLine(d.HealthLog, 120)
		}
		c.Fix = logs
	case s.State == "running" && d.Restarts >= 2 && !d.StartedAt.IsZero() && t.Sub(d.StartedAt) < RecentStart:
		c.Detail = fmt.Sprintf("may be crashing over and over: restarted %d times, the last %s ago", d.Restarts, ago(t.Sub(d.StartedAt)))
		c.Fix = logs
	case s.State == "running":
		c.OK = true
		c.Detail = "running"
		if d.Health == "starting" {
			c.Detail = "starting: its health check hasn't passed yet"
		}
		if d.Restarts > 0 {
			c.Detail = fmt.Sprintf("running steadily for %s; Docker restarted it %d %s before that", ago(t.Sub(d.StartedAt)), d.Restarts, plural(d.Restarts, "time", "times"))
		}
	case s.State == "paused":
		c.Detail, c.Fix = "paused", "sudo docker unpause "+name
	case oneOff && s.State == "exited" && d.ExitCode == 0:
		// A setup helper (a login writer) that ran once: Compose keeps it for depends_on order (C4).
		c.OK, c.Detail = true, "finished its one-off job"
	case oneOff && s.State == "exited":
		c.Detail = "a one-off setup step failed" + lastExit(d)
		c.Fix = logs + ", then sudo hemb apply"
	case s.State == "created":
		c.Detail = "was made but never started"
		if d.Error != "" {
			c.Detail += ": " + firstLine(d.Error, 160)
		}
		c.Fix = "sudo hemb apply tries again; " + logs
	default: // exited or dead, with a restart policy that means it should be running
		c.Detail = "stopped, but it should be running" + lastExit(d)
		if d.Error != "" {
			c.Detail += ": " + firstLine(d.Error, 160)
		}
		c.Fix = "sudo hemb apply starts it again"
		if d.ExitCode != 0 && d.ExitCode != 143 {
			c.Fix += "; " + logs
		}
	}
	return c
}

func restarted(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d %s so far)", n, plural(n, "restart", "restarts"))
}

// lastExit says how the last run ended, in words for the codes that mean something on their own.
func lastExit(d stacks.DockerState) string {
	switch code := d.ExitCode; code {
	case 0:
		return ""
	case 137:
		if d.MemoryLimitMB > 0 { // Docker doesn't always note that it was memory (OOMKilled), so name the limit here too
			return fmt.Sprintf("; it was killed (it used all of its own memory limit (%d MB), or was forced to stop)", d.MemoryLimitMB)
		}
		return "; it was killed (out of memory, or forced to stop)"
	case 139:
		return "; it crashed (exit code 139, a bad memory access)"
	case 143:
		return "; it was asked to stop"
	case 126, 127:
		return fmt.Sprintf("; its program couldn't be run (exit code %d: a wrong image or command)", code)
	}
	return fmt.Sprintf("; it stopped with an error (exit code %d)", d.ExitCode)
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		n := int(d.Seconds())
		return fmt.Sprintf("%d %s", n, plural(n, "second", "seconds"))
	case d < time.Hour:
		m := int(d.Minutes())
		return fmt.Sprintf("%d %s", m, plural(m, "minute", "minutes"))
	case d < 48*time.Hour:
		h := int(d.Hours())
		return fmt.Sprintf("%d %s", h, plural(h, "hour", "hours"))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func firstLine(s string, max int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > max {
		s = s[:max] + "…"
	}
	return s
}

// StartNeverStarted starts the containers of HEMB's apps on this machine that Docker made but never started: the
// power went during their first start (Compose makes every container, then starts them). Docker's restart policy
// doesn't cover a container that never ran, so after a power cut nothing else would start it. A container Docker
// couldn't start (its Error is set) is left for the person: starting it again would fail the same way.
func StartNeverStarted(ctx context.Context, rep Report, r *verbs.Runner) []string {
	var started []string
	for _, n := range rep.Nodes {
		if !n.Local || !n.Install || n.Docker == nil {
			continue
		}
		for _, c := range n.Docker.Containers {
			if c.State != "created" || c.Docker.Error != "" || c.Docker.Container == "" {
				continue
			}
			if _, err := r.Exec(ctx, "docker", "start", c.Docker.Container); err == nil {
				started = append(started, n.Name+" ("+c.Service+")")
			}
		}
	}
	return started
}
