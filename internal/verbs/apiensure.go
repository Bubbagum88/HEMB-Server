package verbs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/engine"
)

// The api-ensure verb makes sure one named object exists in a program, through the program's own API: a
// download client in Sonarr, an app in Prowlarr, a library in Jellyfin. It reads the program's list, finds the
// object by its match fields, and only then creates it (missing), updates it (different) or leaves it alone
// (already right). The same step run in check mode is the link's verify (one read, no change), and with absent
// it is the undo. It never stands between the two programs: it writes the setting a person would type into the
// program's settings page, and the programs then talk to each other directly.

type apiMode int

const (
	apiEnsure apiMode = iota // make it so
	apiCheck                 // only look
)

var secretRef = regexp.MustCompile(`\{secret:[a-z_]+\.[a-z0-9_]+\}`)

// apiTarget is the program an api-ensure step talks to.
type apiTarget struct {
	name, base, header, value string
	rpc                       string            // the program's one command call (Music Assistant: /api), or ""
	kept                      map[string]string // fields of the sign-in answer the step uses as {session.<name>}
	// fallback signs in with the program's user and password instead, when the kept key is refused (a key
	// deleted in the program, or a program set up again): the step goes on, and a step that saves a key makes
	// a new one. nil: no sign-in to fall back on.
	fallback func() (apiTarget, bool)
}

// dry is true in a plan (no sign-in); a check signs in even when the Runner plans, since it only reads.
func (r *Runner) apiTarget(ctx context.Context, c catalog.Component, s catalog.Step, vars map[string]string, dry bool) (apiTarget, bool) {
	x := func(v string) string { return engine.Expand(v, vars) }
	prefix := ""
	t := apiTarget{name: c.Name}
	host, port, scheme, basePath := vars["host"], vars["port"], vars["scheme"], vars["base_path"]
	if s.On == "provider" {
		prefix = "provider."
		t.name = vars["provider.name"]
		host, port, scheme, basePath = vars["provider.host"], vars["provider.port"], vars["provider.scheme"], vars["provider.base_path"]
	}
	if scheme == "" {
		scheme = "http"
	}
	t.base = scheme + "://" + host
	if port != "" {
		t.base += ":" + port
	}
	t.base += basePath + x(vars[prefix+"login.base"])
	t.header = vars[prefix+"login.header"]
	t.rpc = vars[prefix+"login.rpc"]
	signIn := func(t apiTarget) (apiTarget, bool) {
		key, kept, ok := r.session(ctx, t, prefix, vars)
		if !ok {
			return t, false
		}
		t.kept, t.fallback = kept, nil
		if h := vars[prefix+"login.session.token_header"]; h != "" {
			t.header, t.value = h, key
			return t, true
		}
		return withKey(t, key, vars[prefix+"login.format"]), true
	}
	key, ok := vars[engine.SecretKey(prefix+"login.key")]
	if !ok {
		if dry {
			return t, false
		}
		return signIn(t)
	}
	t = withKey(t, key, vars[prefix+"login.format"])
	if !dry && vars[prefix+"login.session.path"] != "" {
		plain := t
		t.fallback = func() (apiTarget, bool) { return signIn(plain) }
	}
	return t, true
}

func withKey(t apiTarget, key, format string) apiTarget {
	t.value = key
	if format != "" {
		t.value = strings.ReplaceAll(format, "{key}", key)
	}
	return t
}

// session signs in with the program's user and password (login.session) and returns the token, when HEMB has
// no key for it yet. The token is used for this run only; a step's save keeps a lasting key.
func (r *Runner) session(ctx context.Context, t apiTarget, prefix string, vars map[string]string) (string, map[string]string, bool) {
	path := vars[prefix+"login.session.path"]
	if path == "" {
		return "", nil, false
	}
	tmpl := vars[prefix+"login.session.body"]
	if len(missingIn(engine.Expand(tmpl, vars), vars)) > 0 {
		return "", nil, false // HEMB doesn't know the password: nothing to sign in with
	}
	body, ctype := sessionBody(tmpl, func(v string) string { return r.fillSecrets(engine.Expand(v, vars), vars) })
	root := strings.TrimSuffix(t.base, engine.Expand(vars[prefix+"login.base"], vars))
	sum := sha256.Sum256([]byte(root + path + "\x00" + body))
	cacheKey := hex.EncodeToString(sum[:])
	r.sessMu.Lock()
	defer r.sessMu.Unlock()
	if got, ok := r.sessions[cacheKey]; ok && time.Since(got.at) < sessionReuse {
		return got.token, got.kept, true
	}
	req, err := http.NewRequestWithContext(ctx, "POST", root+path, strings.NewReader(body))
	if err != nil {
		return "", nil, false
	}
	req.Header.Set("Content-Type", ctype)
	if h := vars[prefix+"login.session.header"]; h != "" && t.header != "" {
		req.Header.Set(t.header, h)
	}
	resp, err := r.httpClient().Do(req)
	if err != nil {
		return "", nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", nil, false
	}
	var answer map[string]any
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer) != nil {
		return "", nil, false
	}
	token, _ := dig(answer, vars[prefix+"login.session.token"]).(string)
	if token == "" {
		return "", nil, false
	}
	var kept map[string]string
	keepPrefix := prefix + "login.session.keep."
	for k, field := range vars {
		if strings.HasPrefix(k, keepPrefix) {
			if v := dig(answer, field); v != nil {
				if kept == nil {
					kept = map[string]string{}
				}
				kept[k[len(keepPrefix):]] = jsonScalar(v)
			}
		}
	}
	if r.sessions == nil {
		r.sessions = map[string]session{}
	}
	r.sessions[cacheKey] = session{token, kept, time.Now()}
	return token, kept, true
}

// dig reads a field of a JSON answer by a dotted path ("user.accessToken"), or nil.
func dig(v any, path string) any {
	for _, part := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[part]
	}
	return v
}

// sessionBody fills a sign-in body: JSON, or form fields (username={admin_email}&password=...) for programs whose
// sign-in is a web form (Mealie). Form values are filled one by one and encoded, so a password can hold any
// character.
func sessionBody(tmpl string, fill func(string) string) (body, contentType string) {
	if strings.HasPrefix(strings.TrimSpace(tmpl), "{") {
		return fill(tmpl), "application/json"
	}
	form := url.Values{}
	for _, pair := range strings.Split(tmpl, "&") {
		k, v, _ := strings.Cut(pair, "=")
		form.Set(k, fill(v))
	}
	return form.Encode(), "application/x-www-form-urlencoded"
}

// missingIn lists the {secret:...} names in text that vars has no value for.
func missingIn(text string, vars map[string]string) []string {
	var out []string
	for _, ref := range secretRef.FindAllString(text, -1) {
		if _, ok := vars[engine.SecretKey(ref[1:len(ref)-1])]; !ok {
			out = append(out, ref[len("{secret:"):len(ref)-1])
		}
	}
	return out
}

// apiRun carries out one api-ensure step.
func (r *Runner) apiRun(ctx context.Context, c catalog.Component, s catalog.Step, vars map[string]string, mode apiMode) Outcome {
	x := func(v string) string { return engine.Expand(v, vars) }
	match := expandMap(s.Match, vars)
	what := describe(match)
	if s.Items == catalog.OneObject {
		what = "the settings in " + x(s.Collection)
	}
	dry := r.DryRun && mode != apiCheck
	t, haveKey := r.apiTarget(ctx, c, s, vars, dry)
	for k, v := range t.kept {
		// in vars itself, like a saved key, so every expansion below sees {session.<name>}
		vars["session."+k] = v
	}
	if dry {
		switch {
		case s.Absent:
			return Outcome{Status: Planned, Detail: fmt.Sprintf("make sure %s has no %s in %s", t.name, what, s.Collection)}
		default:
			return Outcome{Status: Planned, Detail: fmt.Sprintf("make sure %s has %s in %s", t.name, what, s.Collection)}
		}
	}
	if !haveKey {
		detail := fmt.Sprintf("HEMB has no API key for %s yet (hemb login, or let HEMB install it so it makes one)", t.name)
		if mode == apiCheck {
			return Outcome{Status: Manual, Detail: "can't check: " + detail}
		}
		text := x(s.Text)
		if text == "" {
			text = fmt.Sprintf("In %s, add %s.", t.name, what)
		}
		return Outcome{Status: Manual, Detail: detail, URL: x(s.URL), Text: text}
	}
	api := &apiClient{t: t, http: r.httpClient(), items: s.Items}
	list, err := api.list(ctx, x(s.Collection))
	if err != nil {
		return Outcome{Status: Failed, Detail: err.Error()}
	}
	for k, v := range api.t.kept {
		vars["session."+k] = v // the kept key was refused and HEMB signed in instead: that answer's fields
	}
	found := find(list, match)

	if s.Absent {
		if found == nil {
			return Outcome{Status: Done, Detail: fmt.Sprintf("%s has no %s (nothing to remove)", t.name, what)}
		}
		if mode == apiCheck {
			return Outcome{Status: Failed, Detail: fmt.Sprintf("%s still has %s", t.name, what)}
		}
		path := engine.Expand(s.Delete, withFound(vars, found))
		if path == "" {
			id, ok := found["id"]
			if !ok {
				return Outcome{Status: Failed, Detail: fmt.Sprintf("can't remove %s from %s: it has no id and the step gives no delete path", what, t.name)}
			}
			path = x(s.Collection) + "/" + jsonScalar(id)
		}
		if _, err := api.do(ctx, "DELETE", path, nil); err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		return Outcome{Status: Done, Detail: fmt.Sprintf("removed %s from %s", what, t.name)}
	}

	data, secret := r.expandData(s.Data, vars)
	if missing := r.missingSecrets(c, s, vars); len(missing) > 0 {
		detail := fmt.Sprintf("HEMB doesn't know %s yet", strings.Join(missing, ", "))
		if mode == apiCheck && found != nil {
			// the object is there; what HEMB can't fill in, it can't compare either
			data = map[string]string{}
		} else if mode == apiCheck {
			return Outcome{Status: Failed, Detail: fmt.Sprintf("%s has no %s", t.name, what)}
		} else {
			text := x(s.Text)
			if text == "" {
				text = fmt.Sprintf("In %s, add %s.", t.name, what)
			}
			return Outcome{Status: Manual, Detail: detail, URL: x(s.URL), Text: text}
		}
	}
	if found != nil && s.Flow != "" {
		// made through the program's setup flow: its settings are the program's own from then on, changed in
		// the program (a flow can't be run again on the same object)
		return Outcome{Status: Done, Detail: fmt.Sprintf("%s already has %s", t.name, what)}
	}
	sentAs := sentKey(c, s, vars, what)
	if found != nil {
		asIs := data
		if s.Items == catalog.OneObject {
			asIs = sameName(found, data)
		}
		diff := append(differences(found, asIs, secret), changedSecrets(sentAs, data, secret)...)
		if len(diff) == 0 {
			if out, bad := api.test(ctx, x(s.Test), found, t.name, what); bad {
				return out
			}
			if mode == apiEnsure {
				if out, bad := r.save(c, s, found, vars, t.name, what); bad {
					return out
				}
				noteSent(sentAs, data, secret)
			}
			return Outcome{Status: Done, Detail: fmt.Sprintf("%s already has %s", t.name, what)}
		}
		if mode == apiCheck {
			return Outcome{Status: Failed, Detail: fmt.Sprintf("%s has %s, but %s", t.name, what, strings.Join(diff, ", "))}
		}
		id, ok := found["id"]
		if !ok {
			return Outcome{Status: Manual, Detail: fmt.Sprintf("%s has %s, but %s, and its API can't change it", t.name, what, strings.Join(diff, ", ")),
				URL: x(s.URL), Text: x(s.Text)}
		}
		apply(found, data)
		if out, bad := api.test(ctx, x(s.Test), found, t.name, what); bad {
			return out
		}
		if _, err := api.do(ctx, "PUT", x(s.Collection)+"/"+jsonScalar(id), found); err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		noteSent(sentAs, data, secret)
		return Outcome{Status: Done, Detail: fmt.Sprintf("updated %s in %s (%s)", what, t.name, strings.Join(diff, ", "))}
	}
	if mode == apiCheck {
		return Outcome{Status: Failed, Detail: fmt.Sprintf("%s has no %s", t.name, what)}
	}

	if s.Flow != "" {
		return api.flow(ctx, x(s.Create), x(s.Flow), data, what, Outcome{URL: x(s.URL), Text: x(s.Text)})
	}

	// Missing: build it from the program's blank object (schema) or the step's body, then the match and data fields.
	obj := map[string]any{}
	if s.Schema != "" {
		blanks, err := api.list(ctx, x(s.Schema))
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		blank := find(blanks, expandMap(s.Pick, vars))
		if blank == nil {
			return Outcome{Status: Failed, Detail: fmt.Sprintf("%s offers no %s in %s (an older version?)", t.name, describe(expandMap(s.Pick, vars)), s.Schema)}
		}
		obj = blank
		delete(obj, "id")
	} else if s.Body != "" {
		if err := json.Unmarshal([]byte(r.fillSecrets(x(s.Body), vars)), &obj); err != nil {
			return Outcome{Status: Failed, Detail: "api-ensure body: " + err.Error()}
		}
	}
	for k, v := range match {
		obj[k] = v
	}
	apply(obj, data)
	if out, bad := api.test(ctx, x(s.Test), obj, t.name, what); bad {
		return out
	}
	path := x(s.Create)
	if path == "" {
		path = x(s.Collection)
	}
	answer, err := api.do(ctx, "POST", path, obj)
	if err != nil {
		return Outcome{Status: Failed, Detail: err.Error()}
	}
	noteSent(sentAs, data, secret)
	if len(s.Save) > 0 {
		// Some programs hand a new key over only in the create answer (Mealie's API tokens); others answer with
		// nothing and list it afterwards (Jellyfin's API keys).
		var made map[string]any
		if json.Unmarshal(answer, &made) == nil && hasAll(made, s.Save) {
			if out, bad := r.save(c, s, made, vars, t.name, what); bad {
				return out
			}
			return Outcome{Status: Done, Detail: fmt.Sprintf("added %s to %s", what, t.name)}
		}
		list, err := api.list(ctx, x(s.Collection))
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		made = find(list, match)
		if made == nil {
			return Outcome{Status: Failed, Detail: fmt.Sprintf("added %s to %s, but can't find it in %s afterwards", what, t.name, s.Collection)}
		}
		if out, bad := r.save(c, s, made, vars, t.name, what); bad {
			return out
		}
	}
	return Outcome{Status: Done, Detail: fmt.Sprintf("added %s to %s", what, t.name)}
}

// hasAll says whether obj has a value for every field save keeps.
func hasAll(obj map[string]any, save map[string]string) bool {
	for _, field := range save {
		if jsonScalar(dig(obj, field)) == "" {
			return false
		}
	}
	return true
}

// save keeps fields of the object as the component's secrets (an API key the program made), and puts them in
// vars for the steps after it in the same run. Saving the same value again changes nothing.
func (r *Runner) save(c catalog.Component, s catalog.Step, obj map[string]any, vars map[string]string, name, what string) (Outcome, bool) {
	for secret, field := range s.Save {
		val := jsonScalar(dig(obj, field)) // a dotted field reaches into a nested answer (Audiobookshelf: apiKey.apiKey)
		if _, held := vars[engine.SecretKey("secret:consumer."+secret)]; val == "" && (held || (secret == "login" && vars[engine.SecretKey("login.key")] != "")) {
			continue // the program won't show it again (Mealie), and HEMB already holds it
		}
		if val == "" && s.Text != "" {
			// a program that shows a key only once (Mealie) and made it before HEMB could keep it: the person
			// makes a new one
			return Outcome{Status: Manual, Detail: fmt.Sprintf("%s won't show %s's %s again", name, what, field),
				URL: engine.Expand(s.URL, vars), Text: engine.Expand(s.Text, vars)}, true
		}
		if val == "" {
			return Outcome{Status: Failed, Detail: fmt.Sprintf("%s's %s has no %s to keep", name, what, field)}, true
		}
		if old, ok := vars[engine.SecretKey("secret:consumer."+secret)]; ok && old == val {
			continue
		}
		if r.SaveSecret == nil {
			return Outcome{Status: Failed, Detail: "HEMB can't save secrets in this run"}, true
		}
		if err := r.SaveSecret(c.ID, secret, val); err != nil {
			return Outcome{Status: Failed, Detail: fmt.Sprintf("couldn't save %s's %s: %v", c.Name, secret, err)}, true
		}
		vars[engine.SecretKey("secret:consumer."+secret)] = val
		if secret == "login" || (c.Login != nil && c.Login.Secret == secret) {
			vars[engine.SecretKey("login.key")] = val
			vars[engine.SecretKey("secret:consumer.login")] = val
		}
	}
	return Outcome{}, false
}

func (r *Runner) httpClient() *http.Client {
	if r.HTTP != nil {
		return r.HTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}

// expandData fills the step's data values. {secret:consumer.x} and {secret:provider.x} are the two programs'
// secret options; they're only ever sent to the program's API, never shown, and never compared (APIs hand
// passwords back masked), so secret lists the fields that hold one.
func (r *Runner) expandData(in map[string]string, vars map[string]string) (map[string]string, map[string]bool) {
	out, secret := map[string]string{}, map[string]bool{}
	for k, v := range in {
		if secretRef.MatchString(v) {
			secret[k] = true
		}
		out[k] = r.fillSecrets(engine.Expand(v, vars), vars)
	}
	return out, secret
}

// missingSecrets names the {secret:...} values in the step's data and body that have no value: a key nobody has
// given HEMB yet (a program it didn't install, before hemb login).
func (r *Runner) missingSecrets(c catalog.Component, s catalog.Step, vars map[string]string) []string {
	var out []string
	texts := []string{s.Body}
	for _, v := range s.Data {
		texts = append(texts, v)
	}
	seen := map[string]bool{}
	for _, t := range texts {
		for _, ref := range secretRef.FindAllString(engine.Expand(t, vars), -1) {
			name := ref[len("{secret:") : len(ref)-1]
			if _, ok := vars[engine.SecretKey("secret:"+name)]; !ok && !seen[name] {
				seen[name] = true
				who, opt, _ := strings.Cut(name, ".")
				label, id := c.Name, c.ID
				if who == "provider" {
					label, id = vars["provider.name"], vars["provider.id"]
				}
				if opt == "login" {
					out = append(out, label+"'s API key (hemb login "+id+")")
				} else {
					out = append(out, label+"'s "+opt)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func (r *Runner) fillSecrets(v string, vars map[string]string) string {
	return secretRef.ReplaceAllStringFunc(v, func(ref string) string {
		if val, ok := vars[engine.SecretKey(ref[1:len(ref)-1])]; ok {
			return val
		}
		return ""
	})
}

func expandMap(in map[string]string, vars map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = engine.Expand(v, vars)
	}
	return out
}

// describe names an object by its match fields: "name qBittorrent (HEMB)".
func describe(match map[string]string) string {
	keys := make([]string, 0, len(match))
	for k := range match {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + " " + match[k]
	}
	return strings.Join(parts, ", ")
}

// find returns the first object whose fields equal every match value.
func find(list []map[string]any, match map[string]string) map[string]any {
	for _, o := range list {
		ok := true
		for k, v := range match {
			got, has := o[k]
			ok = ok && has && jsonScalar(got) == v
		}
		if ok {
			return o
		}
	}
	return nil
}

// fieldList is the *arr shape: settings in "fields": [{"name": ..., "value": ...}]. A data key that names one of
// those fields sets its value; any other key is a top-level field of the object.
func fieldList(o map[string]any) []any {
	f, _ := o["fields"].([]any)
	return f
}

func getField(o map[string]any, k string) (any, bool) {
	for _, f := range fieldList(o) {
		if m, ok := f.(map[string]any); ok && m["name"] == k {
			return m["value"], true
		}
	}
	v, ok := o[k]
	return v, ok
}

// differences lists the data fields whose value in the program isn't the wanted one (secrets aside).
func differences(o map[string]any, data map[string]string, secret map[string]bool) []string {
	var out []string
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if secret[k] {
			continue
		}
		got, _ := getField(o, k)
		if jsonScalar(got) != data[k] {
			out = append(out, fmt.Sprintf("%s is %q, not %q", k, jsonScalar(got), data[k]))
		}
	}
	return out
}

// sameName is data with the user name written as the program keeps it, when only its case differs: the *arr apps
// store their sign-in's name in small letters and take it in any case, so that's no difference to correct.
func sameName(o map[string]any, data map[string]string) map[string]string {
	have, ok := o["username"].(string)
	if !ok || have == data["username"] || !strings.EqualFold(have, data["username"]) {
		return data
	}
	out := make(map[string]string, len(data))
	for k, v := range data {
		out[k] = v
	}
	out["username"] = have
	return out
}

// apply writes data into the object, keeping each field's JSON type (a port stays a number).
func apply(o map[string]any, data map[string]string) {
	for k, v := range data {
		set := false
		for _, f := range fieldList(o) {
			if m, ok := f.(map[string]any); ok && m["name"] == k {
				m["value"] = typed(m["value"], v)
				set = true
			}
		}
		if !set {
			o[k] = typed(o[k], v)
		}
	}
}

// typed converts v to the type of old: a number, a bool, or (by default) a string.
func typed(old any, v string) any {
	switch old.(type) {
	case float64:
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			return n
		}
	case bool:
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	case []any:
		var list []any
		if json.Unmarshal([]byte(v), &list) == nil {
			return list
		}
	}
	return v
}

// jsonScalar is a JSON value as text, the way a manifest writes it: 8080, true, a string as is.
func jsonScalar(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

type apiClient struct {
	t     apiTarget
	http  *http.Client
	items string // the answer's field holding the list ("" : the answer is the list)
}

func (a *apiClient) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	b, status, err := a.send(ctx, method, path, body)
	if status == http.StatusUnauthorized && a.t.fallback != nil {
		// the kept key was refused: sign in with the user and password HEMB keeps, once, and try again
		fb := a.t.fallback
		a.t.fallback = nil
		if t, ok := fb(); ok {
			a.t = t
			b, _, err = a.send(ctx, method, path, body)
		}
	}
	return b, err
}

func (a *apiClient) send(ctx context.Context, method, path string, body any) ([]byte, int, error) {
	if a.t.rpc != "" {
		method, path, body = "POST", a.t.rpc, rpcCommand(path, body)
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.t.base+path, rd)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if a.t.header != "" {
		req.Header.Set(a.t.header, a.t.value)
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %v", a.t.name, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		// never echo the request: it may hold a password; the program's answer says what it didn't like
		return b, resp.StatusCode, fmt.Errorf("%s: %s %s answered %d%s", a.t.name, method, path, resp.StatusCode, problem(b))
	}
	return b, resp.StatusCode, nil
}

// List reads one list from c's API (on: "" for c itself, "provider" for a link's provider), with the same
// sign-in api-ensure uses: hemb migrate reads a program's libraries and users through it. items names the
// answer's field holding the list ("" when the answer is the list).
func (r *Runner) List(ctx context.Context, c catalog.Component, vars map[string]string, path, items string) ([]map[string]any, error) {
	t, ok := r.apiTarget(ctx, c, catalog.Step{}, vars, false)
	if !ok {
		return nil, fmt.Errorf("HEMB has no API key for %s yet (hemb login %s)", t.name, c.ID)
	}
	api := &apiClient{t: t, http: r.httpClient(), items: items}
	return api.list(ctx, engine.Expand(path, vars))
}

func (a *apiClient) list(ctx context.Context, path string) ([]map[string]any, error) {
	b, err := a.do(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	var list []map[string]any
	if a.items == catalog.OneObject {
		var one map[string]any
		if err := json.Unmarshal(b, &one); err != nil || len(one) == 0 {
			return nil, fmt.Errorf("%s: %s isn't an object", a.t.name, path)
		}
		return []map[string]any{one}, nil
	}
	if a.items != "" {
		// a dotted name goes into nested objects (Plex: MediaContainer.Directory)
		for _, part := range strings.Split(a.items, ".") {
			var wrapped map[string]json.RawMessage
			if err := json.Unmarshal(b, &wrapped); err != nil {
				return nil, fmt.Errorf("%s: %s isn't an object: %v", a.t.name, path, err)
			}
			b = wrapped[part]
			if len(b) == 0 || string(b) == "null" {
				return nil, nil
			}
		}
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("%s: %s isn't a list: %v", a.t.name, path, err)
	}
	return list, nil
}

// test runs the program's own test call for the object, so "connected" means the program itself reached the
// other one with these settings. bad is true when it failed.
func (a *apiClient) test(ctx context.Context, path string, obj map[string]any, name, what string) (Outcome, bool) {
	if path == "" {
		return Outcome{}, false
	}
	_, err := a.do(ctx, "POST", path, obj)
	if err != nil {
		// Once more before calling it broken: a program that held a sign-in to one that has started again since is
		// refused the first time and signs in anew the second (Sonarr with Deluge: "Authentication Failure").
		select {
		case <-ctx.Done():
		case <-time.After(testAgain):
			_, err = a.do(ctx, "POST", path, obj)
		}
	}
	if err != nil {
		return Outcome{Status: Failed, Detail: fmt.Sprintf("%s's own test of %s failed: %v", name, what, err)}, true
	}
	return Outcome{}, false
}

// testAgain is how long after a failed test call the second one goes.
var testAgain = 2 * time.Second

// problem pulls the message out of an API's error answer (*arr: [{"errorMessage": ...}], others: message, title).
func problem(b []byte) string {
	var list []map[string]any
	if json.Unmarshal(b, &list) == nil && len(list) > 0 {
		if m, ok := list[0]["errorMessage"].(string); ok {
			return ": " + m
		}
	}
	var obj map[string]any
	if json.Unmarshal(b, &obj) == nil {
		for _, k := range []string{"message", "title", "error", "details"} {
			if m, ok := obj[k].(string); ok {
				return ": " + m
			}
		}
	}
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200]
	}
	if s == "" {
		return ""
	}
	return ": " + s
}

// rpcCommand turns a path into a command for a program that takes every command on one call (Music Assistant):
// /config/providers?provider_domain=jellyfin is the command config/providers with that argument. A body's fields
// are arguments too. Argument values that read as JSON (true, 8, [..]) are sent as such.
func rpcCommand(path string, body any) map[string]any {
	command, query, _ := strings.Cut(strings.TrimPrefix(path, "/"), "?")
	args := map[string]any{}
	q, _ := url.ParseQuery(query)
	for k := range q {
		v := q.Get(k)
		var j any
		if json.Unmarshal([]byte(v), &j) == nil {
			args[k] = j
		} else {
			args[k] = v
		}
	}
	if m, ok := body.(map[string]any); ok {
		for k, v := range m {
			args[k] = v
		}
	}
	return map[string]any{"message_id": "hemb", "command": command, "args": args}
}

// withFound adds the found object's plain fields to vars as {found.<field>}, for a delete call that names the
// object by a field of its own (Music Assistant: ?instance_id={found.instance_id}).
func withFound(vars map[string]string, found map[string]any) map[string]string {
	out := make(map[string]string, len(vars)+len(found))
	for k, v := range vars {
		out[k] = v
	}
	for k, v := range found {
		switch v.(type) {
		case string, float64, bool:
			out["found."+k] = jsonScalar(v)
		}
	}
	return out
}

// flowStep is one step of a program's setup flow (Music Assistant: a form to fill, then finish).
type flowStep struct {
	FlowID  string            `json:"flow_id"`
	StepID  string            `json:"step_id"`
	Type    string            `json:"type"`
	Entries []flowEntry       `json:"entries"`
	Errors  map[string]string `json:"errors"`
	Reason  string            `json:"reason"`
}

type flowEntry struct {
	Key  string `json:"key"`
	Type string `json:"type"`
}

// flow adds an object through the program's own setup flow, the way its settings page does: start starts the
// flow, and each form is answered from data (fields the step doesn't name keep the program's default). A form
// that comes back with errors, or a step a person must do (sign in elsewhere, wait), stops it.
func (a *apiClient) flow(ctx context.Context, start, submit string, data map[string]string, what string, manual Outcome) Outcome {
	b, err := a.do(ctx, "POST", start, nil)
	for i := 0; i < 6; i++ {
		if err != nil {
			return Outcome{Status: Failed, Detail: err.Error()}
		}
		var st flowStep
		if err := json.Unmarshal(b, &st); err != nil {
			return Outcome{Status: Failed, Detail: fmt.Sprintf("%s: its setup flow answered something HEMB can't read: %v", a.t.name, err)}
		}
		switch st.Type {
		case "finish":
			return Outcome{Status: Done, Detail: fmt.Sprintf("added %s to %s", what, a.t.name)}
		case "abort":
			return Outcome{Status: Failed, Detail: fmt.Sprintf("%s stopped adding %s: %s", a.t.name, what, st.Reason)}
		case "form":
			if i > 0 && len(st.Errors) > 0 {
				return Outcome{Status: Failed, Detail: fmt.Sprintf("%s didn't take %s: %s", a.t.name, what, describe(st.Errors))}
			}
			values := map[string]any{}
			for _, e := range st.Entries {
				if v, ok := data[e.Key]; ok {
					values[e.Key] = flowValue(e.Type, v)
				}
			}
			b, err = a.do(ctx, "POST", submit, map[string]any{"flow_id": st.FlowID, "values": values})
		default: // external (sign in on another site), progress: a person finishes it in the program
			manual.Status = Manual
			manual.Detail = fmt.Sprintf("%s's setup of %s needs a person at step %s", a.t.name, what, st.StepID)
			if manual.Text == "" {
				manual.Text = fmt.Sprintf("In %s, add %s.", a.t.name, what)
			}
			return manual
		}
	}
	return Outcome{Status: Failed, Detail: fmt.Sprintf("%s's setup of %s didn't finish after 6 steps", a.t.name, what)}
}

// flowValue is a form value in the field's type: a boolean or number field gets a JSON boolean or number.
func flowValue(kind, v string) any {
	switch kind {
	case "boolean":
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	case "integer", "float":
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			return n
		}
	}
	return v
}
