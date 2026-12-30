package ops

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// portTaken: something on this machine already listens on the TCP port (tests replace it).
var portTaken = func(port int) bool {
	l, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return errors.Is(err, syscall.EADDRINUSE)
	}
	l.Close()
	return false
}

// portsFree makes sure nothing else uses an app's ports before its containers are first made. Docker only says so
// for the ports it publishes itself: an app on the host's network would start, fail quietly, and HEMB would then be
// talking to the other program. ok is false when a port is taken, and the outcome says by what.
func portsFree(ctx context.Context, r *verbs.Runner, n *engine.Node) (o verbs.Outcome, ok bool) {
	if r.DryRun || !usesDocker(n.Component) {
		return o, true
	}
	taken := 0
	for _, e := range n.Component.Provides {
		port := e.Port
		if p, moved := n.Instance.Ports[e.Kind]; moved {
			port = p
		}
		if port > 0 && portTaken(port) {
			taken = port
			break
		}
	}
	if taken == 0 {
		return o, true
	}
	if out, err := r.Exec(ctx, "docker", "compose", "-p", "hemb-"+n.Component.ID, "ps", "-q"); err != nil || strings.TrimSpace(string(out)) != "" {
		return o, true // it's the app itself, running already (or Docker can't say: the install step will)
	}
	name := n.Component.Name
	by := "another program on this machine"
	if out, err := r.Exec(ctx, "docker", "ps", "--format", "{{.Names}}\t{{.Ports}}"); err == nil {
		if c := publisher(string(out), taken); c != "" {
			by = "the container " + c
		}
	}
	return verbs.Outcome{Status: verbs.Failed, Detail: fmt.Sprintf("not installed: port %d is used by %s", taken, by),
		Text: fmt.Sprintf("If that's a %s you already have, HEMB can connect to it instead: in setup, pick \"Some things already run\". Otherwise stop it, then try again.", name)}, false
}

var published = regexp.MustCompile(`:(\d+)(?:-(\d+))?->\d+(?:-\d+)?/tcp`)

// publisher is the container that publishes a port, from docker ps ("name<tab>0.0.0.0:8096->8096/tcp, ...").
func publisher(ps string, port int) string {
	for _, line := range strings.Split(ps, "\n") {
		name, ports, _ := strings.Cut(line, "\t")
		for _, m := range published.FindAllStringSubmatch(ports, -1) {
			from, _ := strconv.Atoi(m[1])
			to := from
			if m[2] != "" {
				to, _ = strconv.Atoi(m[2])
			}
			if port >= from && port <= to {
				return name
			}
		}
	}
	return ""
}
