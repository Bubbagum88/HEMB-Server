// Package migrate moves a home from one program to another of the same kind (Plex to Jellyfin): it reads the
// libraries and users out of the old program through its own API, adds them to the new one the same way, and
// runs an existing tool once to carry watch history across. Everything it knows about the two programs is in
// their manifests' transfer blocks (docs/migrate.md), so any pair that has them works without new Go code.
//
// It never touches the media files: the new program gets the same folders, mounted read-only like the old one
// had them, and the old program keeps running until the person removes it.
package migrate

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// Kinds are the parts of a move, in the order they run: watch history is matched to libraries and users, so it
// comes last.
var Kinds = []string{"libraries", "users", "watched"}

// Options are the person's choices for one move.
type Options struct {
	Only  map[string]bool   // the kinds to move; empty: all
	Paths []PathMap         // folder names that differ between the two programs (old server on another machine)
	Users map[string]string // a source user that is an existing target user under another name (owner -> admin)
}

func (o Options) wants(kind string) bool { return len(o.Only) == 0 || o.Only[kind] }

// PathMap rewrites a folder the source program sees (From) to the same folder as the target sees it (To).
type PathMap struct{ From, To string }

// ParsePathMap reads "/old=/new".
func ParsePathMap(s string) (PathMap, error) {
	from, to, ok := strings.Cut(s, "=")
	if !ok || from == "" || to == "" {
		return PathMap{}, fmt.Errorf("--map wants old=new, like /mnt/media=/data/media (got %q)", s)
	}
	return PathMap{From: from, To: to}, nil
}

// Library is one source library and what the move does with it.
type Library struct {
	Name  string   `json:"name"`
	Type  string   `json:"type"`           // shared type (catalog.SharedTypes), "" when the source's type has no match
	Paths []string `json:"paths"`          // as the target will see them (after --map)
	Into  string   `json:"into,omitempty"` // a target library that already has these folders: nothing to add
	Skip  string   `json:"skip,omitempty"` // why it isn't moved
}

// User is one source user and what the move does with it.
type User struct {
	Name string `json:"name"`
	Into string `json:"into,omitempty"` // the target already has this user (same name, or --user)
	Skip string `json:"skip,omitempty"`
}

// Move is the plan for one move: everything it would add, and what it leaves.
type Move struct {
	From, To  *engine.Node  `json:"-"`
	Libraries []Library     `json:"libraries,omitempty"`
	Users     []User        `json:"users,omitempty"`
	Tool      *catalog.Tool `json:"-"`               // carries watch history; nil when the two have no tool in common
	Notes     []string      `json:"notes,omitempty"` // what doesn't carry over, and why a part can't run
}

// Result is one step of a move as it ran.
type Result struct {
	Kind    string        `json:"kind"`
	Label   string        `json:"label"`
	Outcome verbs.Outcome `json:"outcome"`
}

// Docker runs docker with extra environment (the tool's keys, which never go on the command line, where any
// user on the machine could read them); replaceable in tests.
var Docker = func(ctx context.Context, args, env []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = append(os.Environ(), env...)
	return cmd.CombinedOutput()
}

// Plan reads both programs and works out the move. It only reads: nothing changes in either program.
func Plan(ctx context.Context, p *engine.Plan, cat *catalog.Catalog, r *verbs.Runner, fromID, toID string, o Options) (*Move, error) {
	from, err := node(p, cat, fromID)
	if err != nil {
		return nil, err
	}
	to, err := node(p, cat, toID)
	if err != nil {
		return nil, err
	}
	if from == to {
		return nil, errors.New("pick two different programs: hemb migrate <from> <to>")
	}
	ft, tt := from.Component.Transfer, to.Component.Transfer
	if ft == nil {
		return nil, fmt.Errorf("HEMB can't read %s's libraries and users yet (no transfer block in its manifest)", from.Component.Name)
	}
	if tt == nil {
		return nil, fmt.Errorf("HEMB can't add libraries and users to %s yet (no transfer block in its manifest)", to.Component.Name)
	}
	m := &Move{From: from, To: to}
	for _, n := range []string{ft.Notes, tt.Notes} {
		if n != "" {
			m.Notes = append(m.Notes, n)
		}
	}
	fromVars, toVars := p.Vars(from, nil, nil), p.Vars(to, nil, nil)

	if o.wants("libraries") {
		switch {
		case ft.Libraries == nil || ft.Libraries.List == "":
			m.Notes = append(m.Notes, fmt.Sprintf("Libraries: HEMB can't read %s's libraries yet.", from.Component.Name))
		case tt.Libraries == nil || tt.Libraries.Add == nil:
			m.Notes = append(m.Notes, fmt.Sprintf("Libraries: HEMB can't add libraries to %s yet.", to.Component.Name))
		default:
			src, err := read(ctx, r, from.Component, fromVars, ft.Libraries)
			if err != nil {
				return nil, fmt.Errorf("reading %s's libraries: %w", from.Component.Name, err)
			}
			var have []item
			if tt.Libraries.List != "" {
				if have, err = read(ctx, r, to.Component, toVars, tt.Libraries); err != nil {
					return nil, fmt.Errorf("reading %s's libraries: %w", to.Component.Name, err)
				}
			}
			m.Libraries = planLibraries(src, have, tt.Libraries, o.Paths, from.Component.Name, to.Component.Name)
		}
	}

	if o.wants("users") {
		switch {
		case ft.Users == nil || ft.Users.List == "":
			m.Notes = append(m.Notes, fmt.Sprintf("Users: HEMB can't read %s's users yet.", from.Component.Name))
		case tt.Users == nil || tt.Users.Add == nil:
			m.Notes = append(m.Notes, fmt.Sprintf("Users: HEMB can't add users to %s yet.", to.Component.Name))
		default:
			src, err := read(ctx, r, from.Component, fromVars, ft.Users)
			if err != nil {
				return nil, fmt.Errorf("reading %s's users: %w", from.Component.Name, err)
			}
			var have []item
			if tt.Users.List != "" {
				if have, err = read(ctx, r, to.Component, toVars, tt.Users); err != nil {
					return nil, fmt.Errorf("reading %s's users: %w", to.Component.Name, err)
				}
			}
			m.Users = planUsers(src, have, o.Users, to.Component.Name)
		}
	}

	if o.wants("watched") {
		switch {
		case ft.Watched == nil || tt.Watched == nil || ft.Watched.Tool != tt.Watched.Tool:
			m.Notes = append(m.Notes, fmt.Sprintf("Watch history: no tool HEMB knows copies it from %s to %s.", from.Component.Name, to.Component.Name))
		case ft.Watched.As == tt.Watched.As:
			m.Notes = append(m.Notes, fmt.Sprintf("Watch history: %s can't copy between two servers of the same kind in one pass yet.", ft.Watched.Tool))
		default:
			t, _ := cat.Tool(ft.Watched.Tool)
			m.Tool = &t
		}
	}
	return m, nil
}

func node(p *engine.Plan, cat *catalog.Catalog, id string) (*engine.Node, error) {
	for _, n := range p.Nodes {
		if n.Component.ID == id {
			return n, nil
		}
	}
	if c, ok := cat.Get(id); ok {
		return nil, fmt.Errorf("%s isn't in this home yet: hemb add %s (or hemb add %s <address> where it already runs)", c.Name, id, id)
	}
	return nil, fmt.Errorf("%s isn't in the catalog", id)
}

// item is one thing read from a program, in shared names.
type item struct {
	name  string
	raw   string // the program's own type
	kind  string // the shared type, "" when types has no match
	paths []string
}

func read(ctx context.Context, r *verbs.Runner, c catalog.Component, vars map[string]string, k *catalog.TransferKind) ([]item, error) {
	list, err := r.List(ctx, c, vars, k.List, k.Items)
	if err != nil {
		return nil, err
	}
	var out []item
next:
	for _, o := range list {
		for f, v := range k.Skip {
			if got := values(o, f); len(got) == 1 && got[0] == v {
				continue next
			}
		}
		it := item{name: first(values(o, k.Fields["name"]))}
		if it.name == "" {
			continue
		}
		if f := k.Fields["type"]; f != "" {
			it.raw = first(values(o, f))
			it.kind = k.Types[it.raw]
		}
		if f := k.Fields["paths"]; f != "" {
			it.paths = values(o, f)
		}
		out = append(out, it)
	}
	return out, nil
}

// values follows a dotted field name into objects, and into every element of a list (Location.path: each of
// a Plex library's folders).
func values(v any, field string) []string {
	if field == "" {
		switch t := v.(type) {
		case nil:
			return nil
		case []any:
			var out []string
			for _, e := range t {
				out = append(out, values(e, "")...)
			}
			return out
		case string:
			return []string{t}
		case float64:
			return []string{strconv.FormatFloat(t, 'f', -1, 64)}
		case bool:
			return []string{strconv.FormatBool(t)}
		}
		return nil
	}
	head, rest, _ := strings.Cut(field, ".")
	switch t := v.(type) {
	case map[string]any:
		return values(t[head], rest)
	case []any:
		var out []string
		for _, e := range t {
			out = append(out, values(e, field)...)
		}
		return out
	}
	return nil
}

func first(list []string) string {
	if len(list) == 0 {
		return ""
	}
	return list[0]
}

func planLibraries(src, have []item, add *catalog.TransferKind, maps []PathMap, fromName, toName string) []Library {
	var out []Library
	for _, s := range src {
		lib := Library{Name: s.name}
		for _, p := range s.paths {
			lib.Paths = append(lib.Paths, mapPath(p, maps))
		}
		lib.Type = s.kind
		switch {
		case s.kind == "":
			lib.Skip = fmt.Sprintf("HEMB doesn't know %s's library type %q", fromName, s.raw)
		case add.AddTypes[s.kind] == "":
			lib.Skip = fmt.Sprintf("%s has no library type for %s", toName, s.kind)
		case len(lib.Paths) == 0:
			lib.Skip = "it has no folders"
		}
		if lib.Skip == "" {
			for _, h := range have {
				if overlaps(lib.Paths, h.paths) {
					lib.Into = h.name
					break
				}
				if strings.EqualFold(h.name, lib.Name) {
					lib.Skip = fmt.Sprintf("%s already has a library named %s, with other folders (%s): add the folders to it there, or rename one", toName, h.name, strings.Join(h.paths, ", "))
					break
				}
			}
		}
		out = append(out, lib)
	}
	return out
}

func mapPath(p string, maps []PathMap) string {
	for _, m := range maps {
		from := strings.TrimRight(m.From, "/\\")
		if p == from || strings.HasPrefix(p, from+"/") || strings.HasPrefix(p, from+"\\") {
			rest := strings.ReplaceAll(p[len(from):], "\\", "/")
			return strings.TrimRight(m.To, "/") + rest
		}
	}
	return p
}

// overlaps says whether any folder of a is, holds or sits inside a folder of b.
func overlaps(a, b []string) bool {
	under := func(x, y string) bool { return x == y || strings.HasPrefix(x, y+"/") }
	for _, x := range a {
		x = path.Clean(x)
		for _, y := range b {
			y = path.Clean(y)
			if under(x, y) || under(y, x) {
				return true
			}
		}
	}
	return false
}

func planUsers(src, have []item, mapped map[string]string, toName string) []User {
	var out []User
	exists := func(name string) (string, bool) {
		for _, h := range have {
			if strings.EqualFold(h.name, name) {
				return h.name, true
			}
		}
		return "", false
	}
	for _, s := range src {
		u := User{Name: s.name}
		if want, ok := mapped[s.name]; ok {
			if got, ok := exists(want); ok {
				u.Into = got
			} else {
				u.Skip = fmt.Sprintf("%s has no user %s to match it to", toName, want)
			}
		} else if got, ok := exists(s.name); ok {
			u.Into = got
		}
		out = append(out, u)
	}
	return out
}

// Run carries the move out (or, with the runner in dry-run mode, says what it would do). Every step checks
// before it changes anything, so running the same move again finishes what's left and changes nothing else.
func (m *Move) Run(ctx context.Context, p *engine.Plan, r *verbs.Runner, saveSecret func(component, name, value string) error, o Options, progress func(Result)) []Result {
	var out []Result
	emit := func(res Result) {
		out = append(out, res)
		if progress != nil {
			progress(res)
		}
	}
	to := m.To
	tt := to.Component.Transfer
	added := 0

	for _, lib := range m.Libraries {
		label := "library " + lib.Name
		switch {
		case lib.Skip != "":
			emit(Result{"libraries", label, verbs.Outcome{Status: verbs.Manual, Detail: "not moved: " + lib.Skip}})
			continue
		case lib.Into != "":
			emit(Result{"libraries", label, verbs.Outcome{Status: verbs.Done, Detail: fmt.Sprintf("%s already has these folders in its library %s", to.Component.Name, lib.Into)}})
			continue
		}
		vars := p.Vars(to, nil, nil)
		kind := tt.Libraries.AddTypes[lib.Type]
		q := make([]string, len(lib.Paths))
		for i, f := range lib.Paths {
			q[i] = tt.Libraries.PathsParam + "=" + url.QueryEscape(f)
		}
		vars["item.name"], vars["item.name_q"], vars["item.type"] = lib.Name, url.QueryEscape(lib.Name), kind
		vars["item.paths"], vars["item.paths_q"] = strings.Join(lib.Paths, ", "), strings.Join(q, "&")
		res := r.Run(ctx, to.Component, *tt.Libraries.Add, vars)
		if res.Status == verbs.Done {
			added++
		}
		emit(Result{"libraries", label, res})
	}

	for _, u := range m.Users {
		label := "user " + u.Name
		switch {
		case u.Skip != "":
			emit(Result{"users", label, verbs.Outcome{Status: verbs.Manual, Detail: "not moved: " + u.Skip}})
			continue
		case u.Into != "":
			emit(Result{"users", label, verbs.Outcome{Status: verbs.Done, Detail: fmt.Sprintf("%s already has the user %s", to.Component.Name, u.Into)}})
			continue
		}
		vars := p.Vars(to, nil, nil)
		vars["item.name"], vars["item.name_q"] = u.Name, url.QueryEscape(u.Name)
		note := ""
		if tt.Users.Password {
			secret := UserSecret(u.Name)
			pw, ok := p.Cfg.Secret(to.Component.ID, secret)
			if !ok && !r.DryRun {
				pw = randomPassword()
				if saveSecret == nil {
					emit(Result{"users", label, verbs.Outcome{Status: verbs.Failed, Detail: "HEMB can't save passwords in this run"}})
					continue
				}
				if err := saveSecret(to.Component.ID, secret, pw); err != nil {
					emit(Result{"users", label, verbs.Outcome{Status: verbs.Failed, Detail: fmt.Sprintf("couldn't save %s's password: %v", u.Name, err)}})
					continue
				}
			}
			vars[engine.SecretKey("secret:consumer.user")] = pw
			note = fmt.Sprintf("; password in %s", p.Cfg.SecretPath(to.Component.ID, secret))
		}
		res := r.Run(ctx, to.Component, *tt.Users.Add, vars)
		if res.Status == verbs.Done || res.Status == verbs.Planned {
			res.Detail += note
		}
		emit(Result{"users", label, res})
	}

	if m.Tool != nil {
		emit(Result{"watched", "watch history (" + m.Tool.Name + ")", m.watched(ctx, p, r, added)})
	}
	return out
}

// watched runs the tool once, in a container that's removed when it ends.
func (m *Move) watched(ctx context.Context, p *engine.Plan, r *verbs.Runner, added int) verbs.Outcome {
	t := *m.Tool
	if added > 0 && !r.DryRun {
		return verbs.Outcome{Status: verbs.Manual, Waits: true,
			Detail: fmt.Sprintf("%s is reading the %d new libraries, and watch history can only be matched to what it has found", m.To.Component.Name, added),
			Text:   fmt.Sprintf("When %s's scan is done, run the same hemb migrate again: it skips what's already moved and copies the watch history.", m.To.Component.Name)}
	}
	if !r.DryRun {
		for _, n := range []*engine.Node{m.From, m.To} {
			if b := n.Component.Transfer.Watched.Busy; b != nil {
				list, err := r.List(ctx, n.Component, p.Vars(n, nil, nil), b.List, b.Items)
				if err != nil {
					return verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}
				}
				for _, o := range list {
					if matches(o, b.Match) {
						return verbs.Outcome{Status: verbs.Manual, Waits: true, Detail: n.Component.Name + " is busy", Text: b.Text}
					}
				}
			}
		}
	}
	keys := map[string]string{}
	for role, n := range map[string]*engine.Node{"source": m.From, "target": m.To} {
		key, ok := p.LoginKey(n)
		if !ok {
			return verbs.Outcome{Status: verbs.Manual, Detail: fmt.Sprintf("HEMB has no API key for %s", n.Component.Name),
				Text: fmt.Sprintf("Save it with: hemb login %s (%s), then run the same hemb migrate again.", n.Component.ID, n.Component.Login.Where)}
		}
		keys[role] = key
	}
	conf, err := m.toolConfig(p)
	if err != nil {
		return verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}
	}
	dir := filepath.Join(p.Cfg.StackDir, "migrate", m.From.Component.ID+"-to-"+m.To.Component.ID)
	args := []string{"run", "--rm", "--network", "host", "-e", t.TokensEnv,
		"-e", "PUID=" + strconv.Itoa(p.Cfg.PUID), "-e", "PGID=" + strconv.Itoa(p.Cfg.PGID),
		"-v", dir + ":" + t.Mount + ":ro", t.Image}
	if r.DryRun {
		return verbs.Outcome{Status: verbs.Planned, Detail: fmt.Sprintf("write %s and run docker %s once (the API keys go in %s, not on the command line)",
			filepath.Join(dir, t.Config), strings.Join(args, " "), t.TokensEnv)}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}
	}
	if err := atomicfile.Write(filepath.Join(dir, t.Config), []byte(conf), 0o644); err != nil {
		return verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}
	}
	tokens, _ := json.Marshal(keys)
	b, err := Docker(ctx, args, []string{t.TokensEnv + "=" + string(tokens)})
	if err != nil {
		return verbs.Outcome{Status: verbs.Failed, Detail: fmt.Sprintf("%s stopped with an error: %v; its last lines: %s", t.Name, err, tail(redact(string(b), keys), 6))}
	}
	return verbs.Outcome{Status: verbs.Done, Detail: fmt.Sprintf("%s copied the watch history from %s to %s; its last lines: %s",
		t.Name, m.From.Component.Name, m.To.Component.Name, tail(redact(string(b), keys), 3))}
}

// toolConfig fills the tool's config template: the two servers, and mappings for the libraries and users whose
// names differ between them. It holds no key.
func (m *Move) toolConfig(p *engine.Plan) (string, error) {
	t := *m.Tool
	tmpl, err := t.File(t.Config)
	if err != nil {
		return "", err
	}
	var libs, users [][2]string
	for _, l := range m.Libraries {
		if l.Into != "" && l.Into != l.Name {
			libs = append(libs, [2]string{l.Name, l.Into})
		}
	}
	for _, u := range m.Users {
		if u.Into != "" && u.Into != u.Name {
			users = append(users, [2]string{u.Name, u.Into})
		}
	}
	vars := map[string]string{
		"source.as": m.From.Component.Transfer.Watched.As, "source.url": baseURL(p, m.From),
		"target.as": m.To.Component.Transfer.Watched.As, "target.url": baseURL(p, m.To),
		"library_mappings": mappings(t.LibraryMap, libs), "user_mappings": mappings(t.UserMap, users),
	}
	return engine.Expand(string(tmpl), vars), nil
}

func mappings(tmpl string, pairs [][2]string) string {
	if len(pairs) == 0 || tmpl == "" {
		return " []"
	}
	var b strings.Builder
	for _, pr := range pairs {
		s, _ := json.Marshal(pr[0]) // a JSON string is a valid YAML string, whatever the name holds
		t, _ := json.Marshal(pr[1])
		b.WriteString(engine.Expand(tmpl, map[string]string{"source": string(s), "target": string(t)}))
	}
	return b.String()
}

// baseURL is where a program answers, the way HEMB reaches it.
func baseURL(p *engine.Plan, n *engine.Node) string {
	v := p.Vars(n, nil, nil)
	u := v["scheme"] + "://" + v["host"]
	if v["port"] != "" {
		u += ":" + v["port"]
	}
	return u + v["base_path"]
}

func matches(o map[string]any, match map[string]string) bool {
	for k, want := range match {
		if got := values(o, k); len(got) != 1 || got[0] != want {
			return false
		}
	}
	return true
}

var unsafeName = regexp.MustCompile(`[^a-z0-9_-]+`)

// UserSecret is the secret a moved user's password is kept under: user-<name> in secrets/<id>.user-<name>.
func UserSecret(name string) string {
	s := strings.Trim(unsafeName.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if s == "" {
		s = fmt.Sprintf("%x", []byte(name))
	}
	return "user-" + s
}

func randomPassword() string {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the system's random source is gone: nothing safe to make a password from
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// redact takes the keys out of the tool's output, in case it ever logs one.
func redact(s string, keys map[string]string) string {
	for _, k := range keys {
		if k != "" {
			s = strings.ReplaceAll(s, k, "********")
		}
	}
	return s
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

// Summary sorts a move's results into counts, for the last line.
func Summary(results []Result) string {
	count := map[verbs.Status]int{}
	for _, r := range results {
		count[r.Outcome.Status]++
	}
	var parts []string
	keys := make([]string, 0, len(count))
	for s := range count {
		keys = append(keys, string(s))
	}
	sort.Strings(keys)
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%d %s", count[verbs.Status(k)], k))
	}
	return strings.Join(parts, ", ")
}
