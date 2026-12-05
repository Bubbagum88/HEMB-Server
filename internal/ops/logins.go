package ops

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// Logins are the people's logins in the apps of this home (catalog.Account): the Logins tab and hemb logins.
// HEMB keeps each one beside the config like any other secret; it can check that the one it keeps still signs
// in, show it, and change it in the app. It never touches a machine's own logins (Proxmox, SSH): only apps.

// Login is one app's login as the Logins tab lists it. The password itself is never in it (see Reveal).
type Login struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Where       string `json:"where"` // the machine it runs on
	User        string `json:"user,omitempty"`
	HasPassword bool   `json:"has_password"`
	Method      string `json:"method"`           // reinstall, api, manual (catalog.Account)
	Rename      bool   `json:"rename"`           // the user name can change
	FixedUser   bool   `json:"fixed_user"`       // the program's one account has a set name
	NoUser      bool   `json:"no_user"`          // a password with no user name (Deluge)
	MinPassword int    `json:"min_password"`     // the program's own shortest password, when it has one
	Rules       string `json:"rules,omitempty"`  // the program's limits in words
	Optional    bool   `json:"optional"`         // the app runs without a login until one is set
	Manual      string `json:"manual,omitempty"` // where to change it by hand
	// CanReset: HEMB can write the login into the app while it's stopped (catalog.Account.Reset), for a lost
	// password or an API HEMB can't reach. Recover: the app's own way back in, in words.
	CanReset bool   `json:"can_reset"`
	Recover  string `json:"recover,omitempty"`
	Settings string `json:"settings,omitempty"`
	// State: ok (signs in), refused (HEMB's copy is out of date), unknown (couldn't check), none (no login kept),
	// unchecked.
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// Logins lists the logins of the apps in this home that have one, checking each when verify is set (one
// sign-in per app; the Logins tab and hemb logins ask for it, the five-minute check doesn't).
func Logins(ctx context.Context, p *engine.Plan, r *verbs.Runner, verify bool) []Login {
	var out []Login
	for _, n := range p.Nodes {
		a := n.Component.Account
		if a == nil {
			continue
		}
		vars := p.Vars(n, nil, nil)
		_, has := p.Cfg.Secret(n.Component.ID, a.Password)
		l := Login{ID: n.Component.ID, Name: n.Component.Name, Where: nodeWhere(p, n), User: verbs.AccountUser(n.Component, vars),
			HasPassword: has, Method: a.Method, Rename: a.Rename, FixedUser: a.FixedUser != "", NoUser: a.User == "" && a.FixedUser == "",
			MinPassword: a.MinPassword, Rules: a.Rules, Optional: a.Optional, Manual: engine.Expand(a.Where, vars),
			CanReset: a.Reset != "", Recover: engine.Expand(a.Recover, vars),
			Settings: engine.Expand(n.Component.Settings.URL, vars), State: "unchecked"}
		switch {
		case !has:
			l.State, l.Detail = "none", "HEMB keeps no password for it"
			if a.Optional {
				l.Detail = "no login set: anyone on the home network can open it"
			}
		case verify:
			o := r.VerifyAccount(ctx, n.Component, vars)
			l.Detail = o.Detail
			switch o.Status {
			case verbs.Done:
				l.State = "ok"
			case verbs.Failed:
				l.State = "refused"
			default:
				l.State = "unknown"
			}
		}
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func nodeWhere(p *engine.Plan, n *engine.Node) string {
	if n.Instance.Local() {
		return "this machine"
	}
	if m, ok := p.Cfg.MachineFor(n.Instance.Host); ok {
		return m.Label(n.Instance.Host)
	}
	return n.Host
}

// Reveal is an app's login as HEMB keeps it: user name and password.
func Reveal(p *engine.Plan, id string) (user, password string, err error) {
	n := nodeByID(p, id)
	if n == nil || n.Component.Account == nil {
		return "", "", fmt.Errorf("%s has no login HEMB keeps", id)
	}
	pw, ok := p.Cfg.Secret(n.Component.ID, n.Component.Account.Password)
	if !ok {
		return "", "", fmt.Errorf("HEMB keeps no password for %s", n.Component.Name)
	}
	return verbs.AccountUser(n.Component, p.Vars(n, nil, nil)), pw, nil
}

// LoginChange is a change to one or more apps' logins.
type LoginChange struct {
	IDs      []string `json:"ids"`      // the apps
	User     string   `json:"user"`     // the new user name ("" : keep each app's own)
	Password string   `json:"password"` // the new password ("" with Generate: a strong one per app)
	Generate bool     `json:"generate"` // make a new strong password for each app
	// Tell: the login was already changed in the app (by hand); HEMB only saves it, then checks it.
	Tell bool `json:"tell"`
	// Reset: write the login into the app while it's stopped (apps with catalog.Account.Reset), instead of asking
	// its API: for a lost password, a locked account, or an API HEMB has no key for. Other apps change as usual.
	Reset bool `json:"reset"`
}

// LoginsChanged are the apps whose login a change saved: apply them, then check them (CheckChanged).
type LoginsChanged []string

// ChangeLogins checks each app's rules, changes the login in the app (api), and saves the new login where HEMB
// keeps it. Apps whose rules the change doesn't meet are skipped with the reason, and nothing about them
// changes. The caller then applies (so the apps that take the password at start get it, and links that carry it
// are updated) and checks the changed logins.
func ChangeLogins(ctx context.Context, p *engine.Plan, r *verbs.Runner, ch LoginChange, emit func(StepResult)) (LoginsChanged, []StepResult) {
	var results []StepResult
	say := func(id, label string, st verbs.Status, detail, text string) {
		sr := StepResult{Component: id, Label: label, Outcome: verbs.Outcome{Status: st, Detail: detail, Text: text}}
		results = append(results, sr)
		if emit != nil {
			emit(sr)
		}
		if !r.DryRun {
			events.Add(string(st), id+": "+label+": "+detail)
		}
	}
	if !ch.Generate && ch.Password == "" {
		say("hemb", "logins", verbs.Failed, "no password given", "")
		return nil, results
	}
	if ch.Tell && ch.Reset {
		say("hemb", "logins", verbs.Failed, "tell or reset, not both", "")
		return nil, results
	}
	cfg := p.Cfg
	var changed LoginsChanged
	for _, id := range ch.IDs {
		n := nodeByID(p, id)
		if n == nil || n.Component.Account == nil {
			say(id, "login", verbs.Failed, "not an app with a login HEMB keeps", "")
			continue
		}
		c, a := n.Component, n.Component.Account
		vars := p.Vars(n, nil, nil)
		oldUser := verbs.AccountUser(c, vars)
		user := strings.TrimSpace(ch.User)
		if user == "" || a.User == "" {
			user = oldUser // keep the app's own name; a fixed name, or none, stays as it is
		}
		pw := ch.Password
		if ch.Generate {
			pw = randomSecret()
		}
		if why := loginRules(c, oldUser, user, pw); why != "" {
			say(c.ID, "login", verbs.Manual, "skipped: "+why, "")
			continue
		}
		reset := ch.Reset && a.Reset != ""
		switch {
		case ch.Tell:
			// already changed in the app: save it, and the check afterwards says whether it signs in
		case reset:
			// the app's login container writes it at the next start, which the apply after this brings about
			if r.DryRun {
				say(c.ID, "login", verbs.Planned, "stop "+c.Name+" and write the new login into it", "")
			}
		case a.Method == "manual":
			say(c.ID, "login", verbs.Manual, "skipped: HEMB can't change "+c.Name+"'s login itself yet. Change it there, then tell HEMB the new one",
				engine.Expand(a.Where, vars))
			continue
		case a.Method == "api":
			if r.DryRun {
				say(c.ID, "login", verbs.Planned, "change the login in "+c.Name+" through its API", "")
				break
			}
			if o := r.ChangeAccount(ctx, c, vars, user, pw); o.Status != verbs.Done {
				o.Detail = "not changed: " + o.Detail
				if a.Reset != "" {
					o.Text = strings.TrimSpace(o.Text + " Or reset it: HEMB stops " + c.Name + " for a moment and writes the login into it (Reset on the Logins tab, sudo hemb logins set " + c.ID + " --reset).")
				} else if a.Recover != "" {
					o.Text = strings.TrimSpace(o.Text + " " + engine.Expand(a.Recover, vars))
				}
				results = append(results, StepResult{c.ID, "login", o})
				if emit != nil {
					emit(results[len(results)-1])
				}
				continue
			}
		}
		if r.DryRun {
			say(c.ID, "login", verbs.Planned, "save the new login for "+c.Name, "")
			continue
		}
		if err := cfg.SetSecret(c.ID, a.Password, pw); err != nil {
			say(c.ID, "login", verbs.Failed, "couldn't save the password: "+err.Error(), "")
			continue
		}
		if reset {
			// a new request: the login container does each one once (it keeps a digest of the last it did)
			if err := cfg.SetSecret(c.ID, a.Reset, randomSecret()); err != nil {
				say(c.ID, "login", verbs.Failed, "the password is saved, but not the reset request: "+err.Error(), "")
				continue
			}
		}
		if a.User != "" && user != oldUser {
			for i := range cfg.Components {
				if cfg.Components[i].ID == n.Instance.ID {
					if cfg.Components[i].Vars == nil {
						cfg.Components[i].Vars = map[string]string{}
					}
					cfg.Components[i].Vars[a.User] = user
				}
			}
			if err := cfg.Save(cfg.Path()); err != nil {
				say(c.ID, "login", verbs.Failed, "the password is saved, but not the user name: "+err.Error(), "")
				continue
			}
		}
		what := "saved the new login"
		switch {
		case ch.Tell:
			what = "saved the login you set in " + c.Name
		case reset:
			what = "saved the new login; " + c.Name + " stops, its login is written into it, and it starts again"
		case a.Method == "api":
			what = "changed the login in " + c.Name + " and saved it"
		case a.Method == "reinstall":
			what = "saved the new login; " + c.Name + " starts again with it"
		}
		if user != "" {
			what += " (user " + user + ")"
		}
		say(c.ID, "login", verbs.Done, what, "")
		changed = append(changed, c.ID)
	}
	return changed, results
}

// loginRules says why a login doesn't suit the app, or "".
func loginRules(c catalog.Component, oldUser, user, pw string) string {
	a := c.Account
	if user != oldUser && !a.Rename {
		return fmt.Sprintf("%s's user name is always %s", c.Name, oldUser)
	}
	if a.MinPassword > 0 && len([]rune(pw)) < a.MinPassword {
		return fmt.Sprintf("%s needs a password of %d characters at least", c.Name, a.MinPassword)
	}
	if a.UserPattern != "" && a.User != "" {
		if ok, _ := regexp.MatchString(a.UserPattern, user); !ok {
			return fmt.Sprintf("%s doesn't take the user name %q (%s)", c.Name, user, a.Rules)
		}
	}
	if user == "" && a.User != "" {
		return "no user name"
	}
	return ""
}

// CheckChanged checks the logins a change saved, once the apply has run, and names what still holds the old
// login: a Home Assistant integration keeps its own copy, which HEMB can't change.
func CheckChanged(ctx context.Context, p *engine.Plan, r *verbs.Runner, changed LoginsChanged, emit func(StepResult)) []StepResult {
	var out []StepResult
	add := func(sr StepResult) {
		out = append(out, sr)
		if emit != nil {
			emit(sr)
		}
	}
	for _, id := range changed {
		n := nodeByID(p, id)
		if n == nil || n.Component.Account == nil {
			continue
		}
		// an app that just started again may take a while to answer (its port opens before its web page does)
		o := r.VerifyAccount(ctx, n.Component, p.Vars(n, nil, nil))
		for wait := 0; o.Status == verbs.Manual && wait < checkWait && ctx.Err() == nil; wait += 3 {
			time.Sleep(3 * time.Second)
			o = r.VerifyAccount(ctx, n.Component, p.Vars(n, nil, nil))
		}
		if o.Status == verbs.Done {
			o.Detail = "the new login " + o.Detail
		}
		add(StepResult{id, "check the login", o})
		for _, rt := range p.Routes {
			if rt.Provider != n {
				continue
			}
			for _, s := range rt.Need.Link {
				if s.Verb != "ha-integration" || !usesLogin(s, n.Component.Account) {
					continue
				}
				add(StepResult{id, "Home Assistant", verbs.Outcome{Status: verbs.Manual,
					Detail: "Home Assistant's " + s.Domain + " integration still has the old login",
					URL:    engine.Expand("{ha_url}/config/integrations/integration/"+s.Domain, p.Vars(rt.Consumer, n, &rt.Endpoint)),
					Text:   "In Home Assistant: Settings > Devices & services > " + n.Component.Name + " > the three dots > Reconfigure (or delete it and run hemb apply), with the new login from HEMB's Logins tab."}})
			}
		}
	}
	return out
}

// checkWait is how long, in seconds, CheckChanged waits for an app that doesn't answer yet.
var checkWait = 90

func usesLogin(s catalog.Step, a *catalog.Account) bool {
	for _, v := range s.Data {
		if strings.Contains(v, "{secret:provider."+a.Password+"}") || (a.User != "" && strings.Contains(v, "{provider.opt."+a.User+"}")) {
			return true
		}
	}
	return false
}
