// Package verbs runs steps: the ten actions every install and link is built from. A step that can't
// be done automatically becomes a "needs you" step (plain instructions plus the settings page to open),
// never a silent failure.
package verbs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/ha"
	"github.com/Bubbagum88/hemb-server/internal/live"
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
	URL    string `json:"url,omitempty"`   // settings page for a needs-you step
	Text   string `json:"text,omitempty"`  // what the person does
	Log    string `json:"log,omitempty"`   // a failed step: the last lines of the app's own log (never written to disk)
	Waits  bool   `json:"waits,omitempty"` // the component's later steps wait until this is sorted
}

type Runner struct {
	HA       *ha.Client
	StackDir string
	DryRun   bool
	Exec     func(ctx context.Context, name string, args ...string) ([]byte, error) // replaceable in tests
	HTTP     *http.Client                                                           // for api-ensure (nil: 20 s timeout)
	// SaveSecret keeps a value a program made (an API key) beside the config; set by whoever runs apply.
	SaveSecret func(component, name, value string) error
	// Chown gives a folder HEMB made to its owner (nil: os.Chown); replaceable in tests, which don't run as root.
	Chown func(path string, uid, gid int) error

	// NoWait makes wait-for and test steps say nothing answers, without asking (tests: the addresses in them could be
	// real machines, or take seconds to time out).
	NoWait bool

	logDrv  string // the Docker daemon's default log driver, read once
	logRead bool

	// sessions keeps each sign-in's token for a few minutes, so a program whose links all sign in with a
	// password (Music Assistant) gets one sign-in per apply or check, not one per step. Short, because the web
	// page keeps one Runner for days and a program may end a session.
	sessMu   sync.Mutex
	sessions map[string]session
}

type session struct {
	token string
	kept  map[string]string // fields of the sign-in answer named by login.session.keep
	at    time.Time
}

const sessionReuse = 10 * time.Minute

// logDriver is the Docker daemon's default log driver ("json-file" unless the person changed it), or "" when
// Docker didn't answer (or in a dry run, which doesn't ask).
func (r *Runner) logDriver(ctx context.Context) string {
	if r.DryRun {
		return ""
	}
	if !r.logRead {
		r.logRead = true
		if out, err := r.Exec(ctx, "docker", "info", "--format", "{{.LoggingDriver}}"); err == nil {
			r.logDrv = strings.TrimSpace(string(out))
		}
	}
	return r.logDrv
}

// logOverlay is a compose file that gives every service in the app's compose files Docker's json-file log
// with a size cap, so no container's log can fill the disk.
func logOverlay(composeFiles []string, maxSize, maxFile string) string {
	seen := map[string]bool{}
	var names []string
	for _, f := range composeFiles {
		for _, n := range ServiceNames(f) {
			if !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
	}
	var b strings.Builder
	b.WriteString("# Written by HEMB: log rotation for every service (practices.log_rotation in hemb.json).\nservices:\n")
	for _, n := range names {
		fmt.Fprintf(&b, "  %s:\n    logging:\n      driver: json-file\n      options:\n        max-size: %q\n        max-file: %q\n", n, maxSize, maxFile)
	}
	return b.String()
}

// ServiceNames lists the services under a compose file's top-level services: key, in order. The catalog's
// compose files use two-space indents (catalog tests and docker compose config keep them valid).
func ServiceNames(compose string) []string {
	var out []string
	in := false
	for _, line := range strings.Split(compose, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			in = strings.HasPrefix(line, "services:")
			continue
		}
		if in && strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") {
			name, rest, ok := strings.Cut(t, ":")
			if rest = strings.TrimSpace(rest); ok && (rest == "" || strings.HasPrefix(rest, "#")) {
				out = append(out, strings.Trim(name, `"'`))
			}
		}
	}
	return out
}

func New(haClient *ha.Client, stackDir string, dry bool) *Runner {
	return &Runner{HA: haClient, StackDir: stackDir, DryRun: dry, Exec: live.Command}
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
		files := []string{filepath.Join(dir, "compose.yaml")}
		contents := []string{x(string(src))}
		// Options that layer an extra compose file on (hardware transcoding, a VPN, an optional service).
		for _, o := range c.Options {
			f, ok := o.Overlay[vars[o.Name]]
			if !ok {
				continue
			}
			b, err := c.File(f)
			if err != nil {
				return Outcome{Status: Failed, Detail: err.Error()}
			}
			files = append(files, filepath.Join(dir, filepath.Base(f)))
			contents = append(contents, x(string(b)))
		}
		// Log rotation for every service (docs/practices.md): a generated overlay, only when the Docker daemon
		// logs to json-file (its default). A daemon set to journald or local keeps the person's own choice.
		hembOverlay := filepath.Join(dir, "compose.hemb.yaml")
		logsNote := ""
		if size := vars["practices.log_max_size"]; size != "" {
			switch drv := r.logDriver(ctx); {
			case r.DryRun || drv == "json-file":
				files = append(files, hembOverlay)
				contents = append(contents, logOverlay(contents, size, vars["practices.log_max_file"]))
			case drv != "":
				logsNote = "; logs left to Docker's " + drv + " driver"
			}
		}
		env := envFile(c, vars)
		args := []string{"compose", "-p", "hemb-" + c.ID}
		for _, f := range files {
			args = append(args, "-f", f)
		}
		args = append(args, "up", "-d", "--remove-orphans")
		if r.DryRun {
			names := make([]string, len(files))
			for i, f := range files {
				names[i] = filepath.Base(f)
			}
			what := fmt.Sprintf("write %s in %s and start it (docker %s)", strings.Join(names, " + "), dir, strings.Join(args, " "))
			if env != "" {
				what += "; secrets go in " + filepath.Join(dir, ".env") + " (mode 0600)"
			}
			return plan(what)
		}
		for i, f := range files {
			if err := writeIfChanged(f, contents[i], 0o644); err != nil {
				return Outcome{Status: Failed, Detail: err.Error()}
			}
		}
		if len(files) == 0 || files[len(files)-1] != hembOverlay {
			_ = os.Remove(hembOverlay) // log rotation was turned off, or the daemon logs elsewhere
		}
		envPath := filepath.Join(dir, ".env")
		// A secret changed (a new login from the Logins tab, hemb options): every service starts again, not only
		// those that read it, so a one-off login container sets the new password and the program, which may keep
		// its settings in memory and write them back, starts with it. A marker file outlasts a power cut between
		// writing .env and starting, so the next apply still starts everything again.
		recreate := filepath.Join(dir, ".env.changed")
		if old, err := os.ReadFile(envPath); err == nil && string(old) != env {
			if err := atomicfile.Write(recreate, nil, 0o600); err != nil {
				return Outcome{Status: Failed, Detail: err.Error()}
			}
		}
		if _, err := os.Stat(recreate); err == nil {
			// Stop it first: a program that writes its settings back when it stops (qBittorrent, Deluge) must do that
			// before the login container writes the new login, not after.
			stop := append(append([]string(nil), args[:len(args)-3]...), "stop")
			_, _ = r.Exec(ctx, "docker", stop...)
			args = append(args, "--force-recreate")
		}
		if env != "" {
			if err := writeIfChanged(envPath, env, 0o600); err != nil {
				return Outcome{Status: Failed, Detail: err.Error()}
			}
			_ = os.Chmod(envPath, 0o600)
		} else {
			_ = os.Remove(envPath)
		}
		if out, tries, err := r.composeUp(ctx, args); err != nil {
			d := "docker compose: " + lastLine(string(out))
			if tries > 1 {
				d += fmt.Sprintf(" (tried %d times)", tries)
			}
			return Outcome{Status: Failed, Detail: d}
		}
		_ = os.Remove(recreate)
		return Outcome{Status: Done, Detail: "running (" + strings.Join(files, " + ") + ")" + logsNote}

	case "template":
		src, err := c.File(s.File)
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		dest := x(s.Dest)
		if !filepath.IsAbs(dest) {
			return Outcome{Status: Failed, Detail: "template dest must be absolute: " + dest}
		}
		if s.Once {
			if _, err := os.Stat(dest); err == nil {
				return Outcome{Status: Done, Detail: "kept " + dest + " (it exists, and the program keeps its own settings there)"}
			}
		}
		if r.DryRun {
			if s.Once {
				return plan("write " + dest + " if it doesn't exist yet")
			}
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
		if err != nil && s.Text != "" {
			// a check with instructions: the person sorts it out, and the later steps wait for them
			return Outcome{Status: Manual, Detail: args[0] + ": " + lastLine(string(out)), URL: x(s.URL), Text: x(s.Text), Waits: true}
		}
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
		if s.Unless != nil {
			if done, detail := r.alreadyDone(ctx, *s.Unless, vars); done {
				return Outcome{Status: Done, Detail: detail}
			}
		}
		if missing := missingIn(x(s.Body), vars); len(missing) > 0 {
			return Outcome{Status: Manual, Detail: "HEMB doesn't know " + strings.Join(missing, ", ") + " yet", URL: x(s.URL), Text: x(s.Text)}
		}
		req, err := http.NewRequestWithContext(ctx, method, u, strings.NewReader(r.fillSecrets(x(s.Body), vars)))
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		if s.Body != "" {
			ct := s.ContentType
			if ct == "" {
				ct = "application/json"
			}
			req.Header.Set("Content-Type", ct)
		}
		if s.User != "" {
			req.SetBasicAuth(x(s.User), r.fillSecrets(x(s.Password), vars))
		}
		resp, answer, err := r.askWhenUp(ctx, req, s.Expect)
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		if s.AlreadySays != "" && resp.StatusCode/100 != 2 && strings.Contains(string(answer), s.AlreadySays) {
			return Outcome{Status: Done, Detail: fmt.Sprintf("already done (%s %s answered %d %q)", method, u, resp.StatusCode, s.AlreadySays)}
		}
		if s.Already != 0 && resp.StatusCode == s.Already {
			// the program says it has this already (a first admin made before): nothing to do
			return Outcome{Status: Done, Detail: fmt.Sprintf("already done (%s %s answered %d)", method, u, resp.StatusCode)}
		}
		if (s.Expect != 0 && resp.StatusCode != s.Expect) || (s.Expect == 0 && resp.StatusCode/100 != 2) {
			return Outcome{Status: Failed, Detail: fmt.Sprintf("%s %s answered %d", method, u, resp.StatusCode)}
		}
		return Outcome{Status: Done, Detail: fmt.Sprintf("%s %s: %d", method, u, resp.StatusCode)}

	case "ha-integration":
		haPage := x("{ha_url}/config/integrations/dashboard/add?domain=" + s.Domain)
		manual := func(why string) Outcome {
			text := x(s.Text)
			if text == "" {
				text = fmt.Sprintf("In Home Assistant, add the %s integration.", s.Domain)
				if len(s.Data) > 0 {
					var kv []string
					for k, v := range s.Data {
						if k == ha.MenuChoice {
							kv = append(kv, "choose "+v)
							continue
						}
						if k == ha.ExternalCode {
							continue // the program's own sign-in page: Home Assistant opens it during the setup
						}
						// a secret is never written into instructions: say where HEMB keeps it instead
						kv = append(kv, k+": "+secretRef.ReplaceAllStringFunc(x(v), secretHint(vars)))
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
			if k == ha.ExternalCode {
				// HEMB signs in to the program, when it has its login, and answers the sign-in page with that
				if code, ok := r.providerToken(ctx, c, vars); ok {
					data[k] = code
				}
				continue
			}
			if missing := missingIn(x(v), vars); len(missing) > 0 {
				// A key HEMB was never given (an agent's API key the person typed into Home Assistant before
				// HEMB) isn't needed when Home Assistant already has the integration set up.
				if entries, err := r.HA.Entries(ctx, s.Domain); err == nil && len(entries) > 0 {
					return Outcome{Status: Done, Detail: fmt.Sprintf("already in Home Assistant (%s); HEMB doesn't need its key", entries[0].Title)}
				}
				return manual("HEMB doesn't know " + strings.Join(missing, ", ") + " yet")
			}
			ev := r.fillSecrets(x(v), vars)
			if n, err := strconv.Atoi(ev); err == nil && k == "port" {
				data[k] = n
			} else if v == "true" || v == "false" { // a switch written in the manifest: Home Assistant takes the text "false" as on
				data[k] = v == "true"
			} else {
				data[k] = ev
			}
		}
		if s.Domain == "wyoming" {
			// Home Assistant's Wyoming setup doesn't refuse a service it already has, so every apply would add
			// another entry. Check first: HA names the entry after the service, so ask the service its name.
			if done, detail := r.wyomingAlreadyAdded(ctx, data); done {
				return Outcome{Status: Done, Detail: detail}
			}
		}
		// An entry that no longer works (the program moved: a new machine, another port, a Home Assistant
		// restored from a backup made elsewhere) is pointed at the program's address instead of left broken.
		entries, err := r.HA.Entries(ctx, s.Domain)
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		// A program that was only away for a moment (a restart, taken out and put back) needs no new entry: Home
		// Assistant is waiting for its next retry, so have it look now.
		if broken := brokenOnly(entries); len(broken) > 0 {
			for _, e := range broken {
				_ = r.HA.Reload(ctx, e.EntryID) // still broken: handled below
			}
			if entries, err = r.HA.Entries(ctx, s.Domain); err != nil {
				return Outcome{Status: Failed, Detail: err.Error()}
			}
		}
		// Some integrations take the same program twice, so every apply would add another entry: look for one first.
		if host, port := addressIn(data); host != "" && len(entries) > 0 {
			if e, err := r.HA.EntryAt(ctx, s.Domain, host, port); err == nil && e != nil {
				return Outcome{Status: Done, Detail: fmt.Sprintf("%q is already in Home Assistant", e.Title)}
			}
		}
		broken := brokenOnly(entries)
		for _, e := range broken {
			if !e.SupportsReconfigure {
				continue
			}
			msg, err := r.HA.Reconfigure(ctx, e.EntryID, s.Domain, data)
			if err == nil {
				return Outcome{Status: Done, Detail: fmt.Sprintf("%s: %s (it was failing: %s)", e.Title, msg, reasonOf(e))}
			}
			if _, other := err.(ha.ErrOtherServer); !other {
				if _, ok := err.(ha.ErrNeedsPerson); ok {
					return manual(fmt.Sprintf("Home Assistant's %s entry %q doesn't work (%s), and pointing it at the new address needs you: %v", s.Domain, e.Title, reasonOf(e), err))
				}
				return Outcome{Status: Failed, Detail: err.Error()}
			}
		}
		msg, err := r.HA.AddIntegration(ctx, s.Domain, data)
		if err != nil {
			if _, ok := err.(ha.ErrNeedsPerson); ok {
				return manual(err.Error())
			}
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		if strings.HasPrefix(msg, "added") {
			// The only entry Home Assistant had was broken, it couldn't follow the program (another server, or
			// no reconfigure), and the new one works: the old one is only an error on HA's integrations page.
			gone := broken
			if len(broken) < len(entries) {
				gone = r.refusedNow(ctx, s.Domain, entries)
			}
			for _, e := range gone {
				if err := r.HA.RemoveEntry(ctx, e.EntryID); err != nil {
					msg += fmt.Sprintf("; the old entry %q (%s) is still there: %v", e.Title, reasonOf(e), err)
					continue
				}
				msg += fmt.Sprintf("; removed the old entry %q, which pointed at a server that's gone (%s)", e.Title, reasonOf(e))
			}
		}
		return Outcome{Status: Done, Detail: msg}

	case "ha-expose":
		return r.haExpose(ctx, s, vars["ha_url"])

	case "ha-address":
		return r.haAddress(ctx, x(s.URL), vars["ha_url"])

	case "wait-for", "test":
		t := r.Target(s, vars)
		if r.DryRun {
			return plan(fmt.Sprintf("check %s at %s:%s", t.Kind, t.Host, t.Port))
		}
		if r.NoWait {
			return Outcome{Status: Failed, Detail: "nothing answers"}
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
			live.Say(ctx, "no answer yet: "+res.Detail)
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
		}

	case "api-ensure":
		return r.apiRun(ctx, c, s, vars, apiEnsure)

	case "manual":
		return Outcome{Status: Manual, Detail: "needs you", URL: x(s.URL), Text: x(s.Text)}
	}
	return Outcome{Status: Failed, Detail: "unknown verb " + s.Verb}
}

// startingFor is how long a program that answers "not now" (503) gets to finish starting, and startingEvery how often
// it's asked (tests make them short).
var startingFor, startingEvery = 2 * time.Minute, 2 * time.Second

// askWhenUp sends a request, again while the program answers 503: it didn't take the request because it's still
// starting (Jellyfin's page answers well before the rest of it does, on its first run above all).
func (r *Runner) askWhenUp(ctx context.Context, req *http.Request, expect int) (*http.Response, []byte, error) {
	client := &http.Client{Timeout: 20 * time.Second}
	deadline := time.Now().Add(startingFor)
	for {
		resp, err := client.Do(req)
		if err != nil {
			return nil, nil, err
		}
		answer, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable || expect == resp.StatusCode || r.NoWait || time.Now().After(deadline) {
			return resp, answer, nil
		}
		live.Say(ctx, "it answers, but it's still starting")
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(startingEvery):
		}
		if req.GetBody != nil { // the first try used it up
			if req.Body, err = req.GetBody(); err != nil {
				return nil, nil, err
			}
		}
	}
}

// Verify checks one verify step without changing anything: a probe (test, wait-for: one try), or an api-ensure
// step in check mode (one read of the program's list, plus the program's own test call if the step names one).
// Done means the link is in place; Manual means it can't be checked yet (no API key).
func (r *Runner) Verify(ctx context.Context, c catalog.Component, s catalog.Step, vars map[string]string) Outcome {
	if s.Verb == "api-ensure" {
		return r.apiRun(ctx, c, s, vars, apiCheck) // a check only reads, so it runs even when r plans
	}
	res := probe.Run(ctx, r.Target(s, vars))
	if res.OK {
		return Outcome{Status: Done, Detail: res.Detail}
	}
	return Outcome{Status: Failed, Detail: res.Detail}
}

// secretHint names where a secret is kept, for instructions: "the password in secrets/qbittorrent.webui_password".
func secretHint(vars map[string]string) func(string) string {
	return func(ref string) string {
		who, opt, _ := strings.Cut(ref[len("{secret:"):len(ref)-1], ".")
		id := vars["id"]
		if who == "provider" {
			id = vars["provider.id"]
		}
		if opt == "login" {
			return id + "'s API key"
		}
		return "the value HEMB keeps in secrets/" + id + "." + opt + " beside hemb.json"
	}
}

// alreadyDone asks the program whether a step is done already: a GET whose JSON field has the given value.
func (r *Runner) alreadyDone(ctx context.Context, u catalog.Unless, vars map[string]string) (bool, string) {
	url := engine.Expand(u.URL, vars)
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return false, ""
	}
	resp, err := r.httpClient().Do(req)
	if err != nil {
		return false, ""
	}
	defer resp.Body.Close()
	var answer map[string]any
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer) != nil {
		return false, ""
	}
	if jsonScalar(answer[u.Field]) == engine.Expand(u.Equals, vars) {
		return true, fmt.Sprintf("already done (%s is %s)", u.Field, u.Equals)
	}
	return false, ""
}

// Target turns a probe step into a probe target.
func (r *Runner) Target(s catalog.Step, vars map[string]string) probe.Target {
	x := func(v string) string { return engine.Expand(v, vars) }
	host, port := x(s.Host), x(s.Port)
	if host == "" && s.Probe == "ha-entry" && vars["provider.host"] != "" {
		host, port = vars["provider.host"], vars["provider.port"] // the entry is for the provider, not for Home Assistant's own address
	}
	if host == "" {
		host = vars["host"]
	}
	if port == "" {
		port = vars["port"]
	}
	path, scheme := x(s.Path), ""
	if s.Host == "" { // the node itself: reach it the way its url says (https, a base path behind a proxy)
		scheme = vars["scheme"]
		if s.Probe == "http" {
			path = vars["base_path"] + "/" + strings.TrimPrefix(path, "/")
		}
	}
	// An MQTT broker HEMB set a login for (mosquitto-docker) is checked with that login: the broker's own, or the
	// provider's when this checks a link to it.
	side, user := "consumer", vars["mqtt_user"]
	if s.Host != "" {
		side, user = "provider", vars["provider.opt.mqtt_user"]
	}
	return probe.Target{Kind: s.Probe, Host: host, Port: port, Path: path, Domain: s.Domain, HA: r.HA,
		User: user, Password: vars[engine.SecretKey("secret:"+side+".mqtt_password")], Scheme: scheme, Contains: s.Contains}
}

func writeIfChanged(path, content string, mode os.FileMode) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, []byte(content)) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return atomicfile.Write(path, []byte(content), mode)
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

// envFile holds the component's secrets for Docker Compose to read (${ENV} in the compose file).
func envFile(c catalog.Component, vars map[string]string) string {
	var b strings.Builder
	for _, o := range c.Options {
		if o.Type != "secret" {
			continue
		}
		if v, ok := vars[engine.SecretKey(o.Env)]; ok {
			fmt.Fprintf(&b, "%s=%s\n", o.Env, v)
		}
	}
	return b.String()
}

// wyomingAlreadyAdded: Home Assistant already has a Wyoming entry with the name this service gives itself.
// Two services with the same program name on different machines would look alike; HEMB sets up one of each.
func (r *Runner) wyomingAlreadyAdded(ctx context.Context, data map[string]any) (bool, string) {
	host, _ := data["host"].(string)
	port := fmt.Sprint(data["port"])
	name, err := probe.WyomingName(ctx, host, port)
	if err != nil || name == "" {
		return false, "" // the flow itself reports a service that doesn't answer
	}
	entries, err := r.HA.Entries(ctx, "wyoming")
	if err != nil {
		return false, ""
	}
	for _, e := range entries {
		if e.Title == name {
			return true, fmt.Sprintf("%q is already in Home Assistant", name)
		}
	}
	return false, ""
}

// addressIn is the program's host and port in an integration's setup data: its url, or its host and port fields.
func addressIn(data map[string]any) (host, port string) {
	addr, _ := data["url"].(string)
	if addr == "" {
		addr, _ = data["host"].(string)
	}
	if u, err := url.Parse(addr); err == nil && u.Host != "" {
		if u.Port() != "" {
			return u.Hostname(), u.Port()
		}
		return u.Hostname(), map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	if p, ok := data["port"]; ok && addr != "" {
		return addr, fmt.Sprint(p)
	}
	return "", ""
}

// haExpose shares an integration's entities (its media players, to-do lists...) with Home Assistant's own voice
// assistant, so Assist can act on them: "play Rumours in the kitchen" needs Music Assistant's players exposed.
// Check-first: only entities not exposed yet are changed.
// haAddress makes Home Assistant's own local address (its internal URL) the one devices reach it at. Voice
// satellites fetch every spoken reply from that address, so after Home Assistant moves (a new machine, a new
// IP) an old one leaves them lighting up but silent.
func (r *Runner) haAddress(ctx context.Context, want, haURL string) Outcome {
	manual := Outcome{Status: Manual, URL: haURL + "/config/network",
		Text: fmt.Sprintf("In Home Assistant: Settings > System > Network > Home Assistant URL, set Local network to %s (turn off Automatic).", want)}
	if r.DryRun {
		return Outcome{Status: Planned, Detail: "make sure Home Assistant's own address is " + want}
	}
	if !r.HA.HasToken() {
		manual.Detail = "HEMB has no Home Assistant token, so this is done by hand"
		return manual
	}
	have, err := r.HA.InternalURL(ctx)
	if err != nil {
		return Outcome{Status: Failed, Detail: err.Error()}
	}
	if ha.SameURL(have, want) {
		return Outcome{Status: Done, Detail: "Home Assistant already gives its address as " + have}
	}
	if err := r.HA.SetInternalURL(ctx, want); err != nil {
		manual.Detail = err.Error()
		return manual
	}
	was := have
	if was == "" {
		was = "a guessed one"
	}
	return Outcome{Status: Done, Detail: fmt.Sprintf("Home Assistant's own address was %s, now %s (devices fetch spoken replies from it)", was, want)}
}

func (r *Runner) haExpose(ctx context.Context, s catalog.Step, haURL string) Outcome {
	kinds := strings.Join(s.Expose, ", ")
	manual := func(why string) Outcome {
		return Outcome{Status: Manual, Detail: why, URL: haURL + "/config/voice-assistants/expose",
			Text: fmt.Sprintf("In Home Assistant: Settings > Voice assistants > Expose > Expose entities, and add the %s entities from the %s integration.", kinds, s.Domain)}
	}
	if r.DryRun {
		return Outcome{Status: Planned, Detail: fmt.Sprintf("share %s's %s entities with Assist", s.Domain, kinds)}
	}
	if !r.HA.HasToken() {
		return manual("HEMB has no Home Assistant token, so this is done by hand")
	}
	ws, err := r.HA.Dial(ctx)
	if err != nil {
		return Outcome{Status: Failed, Detail: err.Error()}
	}
	defer ws.Close()
	var hidden []string
	if len(s.Hide) > 0 {
		ids, err := ws.MatchingEntities(ctx, s.Domain, s.Hide)
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		if hidden, err = ws.EnsureHidden(ctx, ha.Assist, ids); err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		if len(s.Expose) == 0 {
			if len(hidden) == 0 {
				return Outcome{Status: Done, Detail: fmt.Sprintf("already kept from Assist: %d %s entities", len(ids), s.Domain)}
			}
			return Outcome{Status: Done, Detail: "kept from Assist: " + strings.Join(hidden, ", ")}
		}
	}
	var ids []string
	for _, k := range s.Expose {
		got, err := ws.IntegrationEntities(ctx, s.Domain, k)
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		ids = append(ids, got...)
	}
	if s.Features > 0 {
		feats, err := ws.Features(ctx)
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		var keep, drop []string
		for _, id := range ids {
			if feats[id]&s.Features == s.Features {
				keep = append(keep, id)
			} else {
				drop = append(drop, id)
			}
		}
		ids = keep
		gone, err := ws.EnsureHidden(ctx, ha.Assist, drop)
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		hidden = append(hidden, gone...)
	}
	if len(ids) == 0 && s.Features > 0 {
		return Outcome{Status: Manual, Detail: fmt.Sprintf("%s has no %s entities that can be controlled yet", s.Domain, kinds),
			Text: fmt.Sprintf("Nothing to share yet: open the %s app on each TV or phone you want to control once, so Home Assistant makes its player, then run apply again.", s.Domain)}
	}
	if len(ids) == 0 {
		return Outcome{Status: Manual, Detail: fmt.Sprintf("%s has no %s entities in Home Assistant yet", s.Domain, kinds),
			Text: fmt.Sprintf("Nothing to share yet: %s hasn't made any %s entities. Add them in that program (for Music Assistant: its players), then run apply again.", s.Domain, kinds)}
	}
	changed, err := ws.EnsureExposed(ctx, ha.Assist, ids)
	if err != nil {
		return Outcome{Status: Failed, Detail: err.Error()}
	}
	detail := fmt.Sprintf("already shared with Assist: %d %s entities", len(ids), kinds)
	if len(changed) > 0 {
		detail = "shared with Assist: " + strings.Join(changed, ", ")
	}
	if len(hidden) > 0 {
		detail += "; kept from Assist: " + strings.Join(hidden, ", ")
	}
	return Outcome{Status: Done, Detail: detail}
}

// ComposeRetry is how long to wait before each new try of a docker compose up that failed on the way (the network
// blinked during an image pull, the registry was busy, DNS wasn't up yet after a power cut). Tests make it short.
var ComposeRetry = []time.Duration{15 * time.Second, 45 * time.Second}

// BusyRetry is the waits after those when the registry says it had too many requests: its limit is on everyone behind
// the same address, counted by the minute, so it needs longer than a blink.
var BusyRetry = []time.Duration{2 * time.Minute, 3 * time.Minute}

// passing: the words Docker uses when a pull or a start failed for a reason that may be gone a minute later.
var passing = []string{"TLS handshake timeout", "i/o timeout", "connection reset by peer", "connection refused",
	"toomanyrequests", "net/http: request canceled", "unexpected EOF", "Temporary failure in name resolution",
	"no such host", "502 Bad Gateway", "503 Service Unavailable", "504 Gateway", "context deadline exceeded"}

// composeUp runs docker compose up, trying again when it failed for a passing reason. Running it again is safe:
// Compose keeps what is already up and makes the rest.
func (r *Runner) composeUp(ctx context.Context, args []string) (out []byte, tries int, err error) {
	for tries = 1; ; tries++ {
		out, err = r.Exec(ctx, "docker", args...)
		waits := ComposeRetry
		if strings.Contains(string(out), "toomanyrequests") {
			waits = append(waits[:len(waits):len(waits)], BusyRetry...)
		}
		if err == nil || tries > len(waits) || !isPassing(string(out)) {
			return out, tries, err
		}
		wait := waits[tries-1]
		live.Say(ctx, "the download was cut off ("+lastLine(string(out))+"); trying again in "+live.Span(wait))
		select {
		case <-ctx.Done():
			return out, tries, err
		case <-time.After(wait):
		}
	}
}

func isPassing(out string) bool {
	for _, p := range passing {
		if strings.Contains(out, p) {
			return true
		}
	}
	return false
}

// brokenOnly are the entries Home Assistant has but can't set up (ha.Entry.Broken).
func brokenOnly(entries []ha.Entry) []ha.Entry {
	var out []ha.Entry
	for _, e := range entries {
		if e.Broken() {
			out = append(out, e)
		}
	}
	return out
}

// refusedNow has Home Assistant try its working entries again and returns those whose login the program now refuses.
// A program that lost its data is a new server to Home Assistant, but the entry for the old one stays "loaded" until
// its next look (minutes for Mealie), so a new entry lands beside it. One that only doesn't answer is left alone.
func (r *Runner) refusedNow(ctx context.Context, domain string, entries []ha.Entry) []ha.Entry {
	worked := map[string]bool{}
	for _, e := range entries {
		if e.State == "loaded" {
			worked[e.EntryID] = true
			_ = r.HA.Reload(ctx, e.EntryID)
		}
	}
	now, err := r.HA.Entries(ctx, domain)
	if err != nil {
		return nil
	}
	var out []ha.Entry
	for _, e := range now {
		if worked[e.EntryID] && e.State == "setup_error" {
			out = append(out, e)
		}
	}
	return out
}

func reasonOf(e ha.Entry) string {
	if e.Reason != "" {
		return e.Reason
	}
	return e.State
}

// providerToken signs in to a link's provider with the login HEMB keeps for it (a saved API key, or else its
// user and password through login.session) and returns the token, for a Home Assistant setup that would send
// the person to that program's sign-in page.
func (r *Runner) providerToken(ctx context.Context, c catalog.Component, vars map[string]string) (string, bool) {
	if key, ok := vars[engine.SecretKey("provider.login.key")]; ok && key != "" {
		return key, true
	}
	// The provider's sign-in body is written from its own side ({admin_user}, {secret:consumer.admin_password}):
	// seen from the consumer, those are its provider.opt.* values and provider secrets.
	own := make(map[string]string, len(vars))
	for k, v := range vars {
		own[k] = v
	}
	body := strings.ReplaceAll(vars["provider.login.session.body"], "{secret:consumer.", "{secret:provider.")
	own["provider.login.session.body"] = ownOption.ReplaceAllStringFunc(body, func(ref string) string {
		if v, ok := vars["provider.opt."+ref[1:len(ref)-1]]; ok {
			return v
		}
		return ref
	})
	t, _ := r.apiTarget(ctx, c, catalog.Step{On: "provider"}, own, true)
	token, _, ok := r.session(ctx, t, "provider.", own)
	return token, ok
}

// ownOption is a plain option placeholder ({admin_user}) in a program's own template.
var ownOption = regexp.MustCompile(`\{[a-z_][a-z0-9_]*\}`)
