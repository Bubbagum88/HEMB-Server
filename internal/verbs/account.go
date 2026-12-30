package verbs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/probe"
)

// Logins: checking that the login HEMB keeps for a program still signs in, and changing it through the program's
// own API (catalog.Account; docs/logins.md). Neither ever writes a password into an outcome.

// VerifyAccount signs in to c with the login HEMB keeps (vars are the app's, as Plan.Vars makes them). Done: it
// works. Failed: the program refused it (the login was changed somewhere else, or the program was set up again).
// Manual: HEMB can't tell (no password kept, or the program didn't answer).
func (r *Runner) VerifyAccount(ctx context.Context, c catalog.Component, vars map[string]string) Outcome {
	a := c.Account
	if a == nil {
		return Outcome{Status: Manual, Detail: "HEMB doesn't keep a login for " + c.Name}
	}
	pw, ok := vars[engine.SecretKey("secret:consumer."+a.Password)]
	if !ok || pw == "" {
		if a.Optional {
			return Outcome{Status: Manual, Detail: c.Name + " has no login set by HEMB (it may be open to the home network)"}
		}
		return Outcome{Status: Manual, Detail: "HEMB doesn't know " + c.Name + "'s password"}
	}
	user := AccountUser(c, vars)
	as := "signs in"
	if user != "" {
		as += " as " + user
	}
	v := a.Verify
	if v == nil { // the program's login session (Jellyfin, Audiobookshelf, Music Assistant)
		ss := c.Login.Session
		token := ss.Token[strings.LastIndexByte(ss.Token, '.')+1:] // the answer names the token's field
		v = &catalog.AccountVerify{Path: ss.Path, Body: ss.Body, Header: ss.Header, Contains: `"` + token + `"`}
	}
	if v.Off != nil && r.signInOff(ctx, c, *v.Off, vars) {
		return Outcome{Status: Failed, Detail: c.Name + " doesn't ask for a login: its sign-in is off, as on a new " + c.Name + " or one that lost its data. hemb apply turns it on again if HEMB installed it; otherwise set it again on the Logins tab"}
	}
	if v.Probe != "" {
		t := r.Target(catalog.Step{Probe: v.Probe}, vars)
		t.User, t.Password = user, pw
		res := probe.Run(ctx, t)
		if res.OK {
			return Outcome{Status: Done, Detail: as}
		}
		if strings.Contains(strings.ToLower(res.Detail), "refused") || strings.Contains(strings.ToLower(res.Detail), "not authori") || strings.Contains(strings.ToLower(res.Detail), "bad user") {
			return Outcome{Status: Failed, Detail: c.Name + " refused the login HEMB keeps (" + res.Detail + ")"}
		}
		return Outcome{Status: Manual, Detail: "couldn't check: " + res.Detail}
	}
	method := v.Method
	if method == "" {
		method = "POST"
		if v.Basic && v.Body == "" {
			method = "GET"
		}
	}
	var body io.Reader
	ctype := ""
	if v.Body != "" {
		b, ct := sessionBody(v.Body, func(s string) string { return r.fillSecrets(engine.Expand(s, vars), vars) })
		body, ctype = strings.NewReader(b), ct
	}
	req, err := http.NewRequestWithContext(ctx, method, appRoot(vars)+engine.Expand(v.Path, vars), body)
	if err != nil {
		return Outcome{Status: Manual, Detail: "couldn't check: " + err.Error()}
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if v.Header != "" && c.Login != nil && c.Login.Header != "" {
		req.Header.Set(c.Login.Header, v.Header)
	}
	if v.Basic {
		req.SetBasicAuth(user, pw)
	}
	client := *r.httpClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return Outcome{Status: Manual, Detail: "couldn't check: " + c.Name + " didn't answer (" + lastLine(err.Error()) + ")"}
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	refused := func(why string) Outcome {
		return Outcome{Status: Failed, Detail: fmt.Sprintf("%s refused the login HEMB keeps (%s)", c.Name, why)}
	}
	switch {
	case a.Locked != 0 && resp.StatusCode == a.Locked:
		return Outcome{Status: Failed, Detail: fmt.Sprintf("%s's account is locked or turned off (it answered %d), often after too many wrong passwords", c.Name, resp.StatusCode)}
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return refused(fmt.Sprintf("it answered %d", resp.StatusCode))
	case v.Deny != "" && strings.Contains(resp.Header.Get("Location"), v.Deny):
		return refused("it sent the sign-in page back")
	case v.Expect != 0 && resp.StatusCode != v.Expect, v.Expect == 0 && resp.StatusCode/100 != 2 && resp.StatusCode/100 != 3:
		return Outcome{Status: Manual, Detail: fmt.Sprintf("couldn't check: %s answered %d", c.Name, resp.StatusCode)}
	case v.Refuse != "" && bytes.Contains(answer, []byte(v.Refuse)):
		return refused("it answered " + v.Refuse)
	case v.Contains != "" && !bytes.Contains(answer, []byte(v.Contains)):
		return refused("its answer didn't say yes")
	}
	return Outcome{Status: Done, Detail: as}
}

// AccountUser is the user name of c's login: its user option's value, or the fixed name.
func AccountUser(c catalog.Component, vars map[string]string) string {
	if c.Account == nil {
		return ""
	}
	if c.Account.User != "" {
		return vars[c.Account.User]
	}
	return c.Account.FixedUser
}

func appRoot(vars map[string]string) string {
	scheme := vars["scheme"]
	if scheme == "" {
		scheme = "http"
	}
	root := scheme + "://" + vars["host"]
	if vars["port"] != "" {
		root += ":" + vars["port"]
	}
	return root + vars["base_path"]
}

// signInOff asks the program's API whether its sign-in is off. Not knowing (no key, no answer) isn't off.
func (r *Runner) signInOff(ctx context.Context, c catalog.Component, off catalog.AccountOff, vars map[string]string) bool {
	t, ok := r.apiTarget(ctx, c, catalog.Step{}, vars, false)
	if !ok {
		return false
	}
	api := &apiClient{t: t, http: r.httpClient(), items: catalog.OneObject}
	conf, err := api.list(ctx, off.Path)
	return err == nil && jsonScalar(conf[0][off.Field]) == off.Equals
}

// ChangeAccount changes c's login through its API (an account with method api), with HEMB's key for it: the user
// name to user and the password to password. It doesn't save anything: the caller keeps the new login once
// this has worked.
func (r *Runner) ChangeAccount(ctx context.Context, c catalog.Component, vars map[string]string, user, password string) Outcome {
	a := c.Account
	if a == nil || a.Method != "api" {
		return Outcome{Status: Failed, Detail: c.Name + "'s login isn't changed through its API"}
	}
	t, ok := r.apiTarget(ctx, c, catalog.Step{}, vars, false)
	if !ok {
		return Outcome{Status: Manual, Detail: fmt.Sprintf("HEMB has no API key for %s (hemb login %s), so it can't change the login", c.Name, c.ID),
			Text: a.Where}
	}
	for k, v := range t.kept {
		vars["session."+k] = v
	}
	api := &apiClient{t: t, http: r.httpClient()}
	old := AccountUser(c, vars)
	v := make(map[string]string, len(vars)+2)
	for k, x := range vars {
		v[k] = x
	}
	v["account.user"] = user
	v[engine.SecretKey("secret:account.password")] = password
	for i, call := range a.Change {
		// the password call always runs: the app may hold another password than HEMB's (changed by hand)
		if call.When == "rename" && user == old {
			continue
		}
		step := fmt.Sprintf("step %d of %d", i+1, len(a.Change))
		if call.Find != nil {
			api.items = call.Find.Items
			list, err := api.list(ctx, engine.Expand(call.Find.List, v))
			api.items = ""
			if err != nil {
				return Outcome{Status: Failed, Detail: err.Error()}
			}
			match := expandMap(call.Find.Match, v)
			found := find(list, match)
			if found == nil {
				return Outcome{Status: Failed, Detail: fmt.Sprintf("%s has no user %s: if it was renamed in %s, tell HEMB its login first", c.Name, describe(match), c.Name), Text: a.Where}
			}
			v = withFound(v, found)
		}
		if call.Path == "" {
			continue // a find only: the calls after it use what it found
		}
		var payload any
		if call.Get != "" {
			b, err := api.do(ctx, "GET", engine.Expand(call.Get, v), nil)
			if err != nil {
				return Outcome{Status: Failed, Detail: err.Error()}
			}
			var obj map[string]any
			if err := json.Unmarshal(b, &obj); err != nil {
				return Outcome{Status: Failed, Detail: fmt.Sprintf("%s: %s isn't an object", c.Name, call.Get)}
			}
			set := map[string]string{}
			for k, x := range call.Set {
				set[k] = r.fillSecrets(engine.Expand(x, v), v)
			}
			v = withFound(v, obj) // the path can name the object's own id: /config/host/{found.id}
			if call.Part != "" {
				part, ok := obj[call.Part].(map[string]any)
				if !ok {
					return Outcome{Status: Failed, Detail: fmt.Sprintf("%s: %s has no %s", c.Name, call.Get, call.Part)}
				}
				obj = part
			}
			apply(obj, set)
			payload = obj
		} else if call.Body != "" {
			if err := json.Unmarshal([]byte(r.fillSecrets(engine.Expand(call.Body, v), v)), &payload); err != nil {
				return Outcome{Status: Failed, Detail: c.Name + ": change body: " + err.Error()}
			}
		}
		method := call.Method
		if method == "" {
			method = "POST"
		}
		if _, err := api.do(ctx, method, engine.Expand(call.Path, v), payload); err != nil {
			// the program's own words say what it didn't take (a password too short); the request is never echoed
			return Outcome{Status: Failed, Detail: fmt.Sprintf("%s (%s): %v", c.Name, step, err), Text: a.Where}
		}
	}
	return Outcome{Status: Done, Detail: fmt.Sprintf("changed in %s", c.Name)}
}
