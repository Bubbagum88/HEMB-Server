// Package verbs runs steps: the eight actions every install and link is built from. A step that can't
// be done automatically becomes a "needs you" step (plain instructions plus the settings page to open),
// never a silent failure.
package verbs

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/probe"
)

type Status string

const (
	Done    Status = "done"
	Manual  Status = "needs-you"
	Failed  Status = "failed"
	Planned Status = "planned" // dry run
)

type Outcome struct {
	Status Status `json:"status"`
	Detail string `json:"detail"`
	URL    string `json:"url,omitempty"`  // settings page for a needs-you step
	Text   string `json:"text,omitempty"` // what the person does
}

type Runner struct {
	HA       *ha.Client
	StackDir string
	DryRun   bool
	Exec     func(ctx context.Context, name string, args ...string) ([]byte, error) // replaceable in tests
}

func New(haClient *ha.Client, stackDir string, dry bool) *Runner {
	return &Runner{HA: haClient, StackDir: stackDir, DryRun: dry, Exec: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, name, args...).CombinedOutput()
	}}
}

// Run does one step for component c with vars expanded.
func (r *Runner) Run(ctx context.Context, c catalog.Component, s catalog.Step, vars map[string]string) Outcome {
	x := func(v string) string { return engine.Expand(v, vars) }
	plan := func(what string) Outcome { return Outcome{Status: Planned, Detail: what} }
	switch s.Verb {
	case "install":
		src, err := c.File(s.File)
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		dir := filepath.Join(r.StackDir, c.ID)
		file := filepath.Join(dir, "compose.yaml")
		if r.DryRun {
			return plan(fmt.Sprintf("write %s and start it (docker compose -p hemb-%s up -d)", file, c.ID))
		}
		if err := writeIfChanged(file, x(string(src)), 0o644); err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		if out, err := r.Exec(ctx, "docker", "compose", "-p", "hemb-"+c.ID, "-f", file, "up", "-d", "--remove-orphans"); err != nil {
			return Outcome{Status: Failed, Detail: "docker compose: " + lastLine(string(out))}
		}
		return Outcome{Status: Done, Detail: "running (" + file + ")"}

	case "template":
		src, err := c.File(s.File)
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		dest := x(s.Dest)
		if !filepath.IsAbs(dest) {
			return Outcome{Status: Failed, Detail: "template dest must be absolute: " + dest}
		}
		if r.DryRun {
			return plan("write " + dest)
		}
		if err := writeIfChanged(dest, x(string(src)), 0o644); err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		return Outcome{Status: Done, Detail: "wrote " + dest}

	case "run":
		if len(s.Cmd) == 0 {
			return Outcome{Status: Failed, Detail: "run: no command"}
		}
		args := make([]string, len(s.Cmd))
		for i, a := range s.Cmd {
			args[i] = x(a)
		}
		if r.DryRun {
			return plan("run " + strings.Join(args, " "))
		}
		out, err := r.Exec(ctx, args[0], args[1:]...)
		if err != nil {
			return Outcome{Status: Failed, Detail: args[0] + ": " + lastLine(string(out))}
		}
		return Outcome{Status: Done, Detail: lastLine(string(out))}

	case "http":
		method := s.Method
		if method == "" {
			method = "GET"
		}
		u := x(s.URL)
		if r.DryRun {
			return plan(method + " " + u)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, strings.NewReader(x(s.Body)))
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		if s.Body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		resp.Body.Close()
		if (s.Expect != 0 && resp.StatusCode != s.Expect) || (s.Expect == 0 && resp.StatusCode/100 != 2) {
			return Outcome{Status: Failed, Detail: fmt.Sprintf("%s %s answered %d", method, u, resp.StatusCode)}
		}
		return Outcome{Status: Done, Detail: fmt.Sprintf("%s %s: %d", method, u, resp.StatusCode)}

	case "ha-integration":
		haPage := x("{ha_url}/config/integrations/dashboard/add?domain=" + s.Domain)
		manual := func(why string) Outcome {
			text := s.Text
			if text == "" {
				text = fmt.Sprintf("In Home Assistant, add the %s integration.", s.Domain)
				if len(s.Data) > 0 {
					var kv []string
					for k, v := range s.Data {
						kv = append(kv, k+": "+x(v))
					}
					text += " Use " + strings.Join(kv, ", ") + "."
				}
			}
			return Outcome{Status: Manual, Detail: why, URL: haPage, Text: text}
		}
		if r.DryRun {
			return plan("add the " + s.Domain + " integration in Home Assistant")
		}
		if !r.HA.HasToken() {
			return manual("HEMB has no Home Assistant token, so this is done by hand")
		}
		data := map[string]any{}
		for k, v := range s.Data {
			ev := x(v)
			if n, err := strconv.Atoi(ev); err == nil && k == "port" {
				data[k] = n
			} else {
				data[k] = ev
			}
		}
		msg, err := r.HA.AddIntegration(ctx, s.Domain, data)
		if err != nil {
			if _, ok := err.(ha.ErrNeedsPerson); ok {
				return manual(err.Error())
			}
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		return Outcome{Status: Done, Detail: msg}

	case "wait-for", "test":
		t := r.Target(s, vars)
		if r.DryRun {
			return plan(fmt.Sprintf("check %s at %s:%s", t.Kind, t.Host, t.Port))
		}
		deadline := time.Now()
		if s.Verb == "wait-for" {
			to := s.Timeout
			if to == 0 {
				to = 120
			}
			deadline = deadline.Add(time.Duration(to) * time.Second)
		}
		for {
			res := probe.Run(ctx, t)
			if res.OK {
				return Outcome{Status: Done, Detail: res.Detail}
			}
			if time.Now().After(deadline) || ctx.Err() != nil {
				return Outcome{Status: Failed, Detail: res.Detail}
			}
			time.Sleep(3 * time.Second)
		}

	case "manual":
		return Outcome{Status: Manual, Detail: "needs you", URL: x(s.URL), Text: x(s.Text)}
	}
	return Outcome{Status: Failed, Detail: "unknown verb " + s.Verb}
}

// Target turns a probe step into a probe target.
func (r *Runner) Target(s catalog.Step, vars map[string]string) probe.Target {
	x := func(v string) string { return engine.Expand(v, vars) }
	host, port := x(s.Host), x(s.Port)
	if host == "" {
		host = vars["host"]
	}
	if port == "" {
		port = vars["port"]
	}
	return probe.Target{Kind: s.Probe, Host: host, Port: port, Path: x(s.Path), Domain: s.Domain, HA: r.HA,
		User: vars["mqtt_user"], Password: vars["mqtt_password"]}
}

func writeIfChanged(path, content string, mode os.FileMode) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, []byte(content)) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".hemb-tmp"
	if err := os.WriteFile(tmp, []byte(content), mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}
