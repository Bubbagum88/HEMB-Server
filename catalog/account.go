package catalog

import (
	"fmt"
	"regexp"
	"strings"
)

// Account is the login a person uses in a program's own web page or app (not HEMB's API key for it): which
// options hold its user name and password, how HEMB checks that the password it keeps still works, and how it
// changes them. The Logins tab and hemb logins are built from it (docs/logins.md).
//
// A login is changed one of two ways:
//
//   - "reinstall": the password reaches the program only through its .env (a one-off login container writes its
//     hash before each start: qBittorrent, Deluge, Mosquitto, Radicale), so HEMB saves the new one and applies:
//     the changed .env starts every service of the app again.
//   - "api": the program keeps its own users (Jellyfin, Audiobookshelf, the *arr apps), so HEMB changes the user
//     through the program's API with its own key, then saves the new login.
//   - "manual": HEMB can't change it yet; the person changes it in the program (Where) and tells HEMB the new one,
//     which HEMB checks.
//
// Either way HEMB then applies, so links that carry the password (qBittorrent's in Sonarr) get the new one.
type Account struct {
	// User is the text option holding the user name; FixedUser is a name the program uses that can't change.
	// Neither: the program's login is a password alone (Deluge's web page).
	User      string `json:"user,omitempty"`
	FixedUser string `json:"fixed_user,omitempty"`
	// Password is the secret option holding the password ("" : the program has no login HEMB keeps).
	Password string `json:"password"`
	// Method is "reinstall" or "api" (see above).
	Method string `json:"method"`
	// Rename: the program lets its user name change (Jellyfin does; a program with one fixed account doesn't).
	Rename bool `json:"rename,omitempty"`
	// MinPassword is the program's own shortest password, when it has one; UserPattern the names it takes.
	MinPassword int    `json:"min_password,omitempty"`
	UserPattern string `json:"user_pattern,omitempty"`
	// Rules says the program's own limits in words, for the Logins tab ("6 characters at least").
	Rules string `json:"rules,omitempty"`
	// Optional: the program runs without a login unless one is set (the *arr apps until you set one).
	Optional bool `json:"optional,omitempty"`
	// Verify signs in with the login HEMB keeps: does it still work?
	Verify *AccountVerify `json:"verify,omitempty"`
	// Change: the API calls that change the login (method api), with HEMB's key. {account.user} and
	// {secret:account.password} are the new login; the options themselves are still the old one.
	Change []AccountCall `json:"change,omitempty"`
	// Where: where to change it by hand, in the program's own words.
	Where string `json:"where,omitempty"`
	// Reset is the secret option that asks for an offline reset: a one-off login container in the app's compose
	// file reads it at every start and, when it holds a request it hasn't done yet, writes the login HEMB keeps
	// straight into the program's own user store while the program is stopped (it then also clears a lockout).
	// For a lost password, or an app whose API HEMB can't reach. "" : the app has none (docs/login-recovery.md).
	Reset string `json:"reset,omitempty"`
	// Recover says, in the program's own words, how a person gets back in when HEMB can't: its own reset
	// command or page. Shown on the Logins tab beside a login that doesn't sign in.
	Recover string `json:"recover,omitempty"`
	// Locked is the HTTP status the program answers a sign-in with when the account is locked or turned off
	// (Jellyfin: 403, after too many wrong passwords, whatever password is sent), so the Logins tab says so.
	Locked int `json:"locked,omitempty"`
}

// AccountVerify is one sign-in with the kept login. Default when Path is "": the program's login session.
type AccountVerify struct {
	Method string `json:"method,omitempty"` // default POST (GET with basic)
	Path   string `json:"path,omitempty"`   // from the program's root
	Body   string `json:"body,omitempty"`   // JSON, or form fields; {secret:consumer.<option>} for the password
	Header string `json:"header,omitempty"` // value for the login header (Jellyfin's client name)
	Basic  bool   `json:"basic,omitempty"`  // HTTP basic auth with the user and password
	// What a working login answers: a 2xx (or Expect), whose body holds Contains, that doesn't send the browser to a
	// Location holding Deny (the *arr apps answer a wrong password with a redirect to /login?loginFailed=true).
	Expect   int    `json:"expect,omitempty"`
	Contains string `json:"contains,omitempty"`
	Deny     string `json:"deny,omitempty"`
	// Refuse: a body that means no, from a program that answers a wrong password with a 2xx (older qBittorrent:
	// 200 "Fails.").
	Refuse string `json:"refuse,omitempty"`
	// Off: how the program's own API says its sign-in is turned off (an *arr app that lost its data), asked with
	// HEMB's key before trying the login: signing in would say no more than "refused", and an *arr app that's asked
	// to sign someone in while its sign-in is off goes on refusing everyone until it restarts.
	Off *AccountOff `json:"off,omitempty"`
	// Probe: sign in with a protocol probe instead of HTTP ("mqtt").
	Probe string `json:"probe,omitempty"`
}

// AccountOff is a settings object in the program's API (path under login.base) whose field has this value when the
// sign-in is off.
type AccountOff struct {
	Path   string `json:"path"`
	Field  string `json:"field"`
	Equals string `json:"equals"`
}

// AccountCall is one API call of a login change.
type AccountCall struct {
	// When: "rename" (only when the user name changes); "password" and "" always run (the app may hold another
	// password than the one HEMB keeps, when it was changed by hand).
	When string `json:"when,omitempty"`
	// Find looks the user up first: the call's paths and body can then use {found.<field>}.
	Find *AccountFind `json:"find,omitempty"`
	// Get reads an object, Set changes its fields, and the result is sent to Path (a program that wants the whole
	// object back: Jellyfin's users, the *arr apps' host settings); Path can then use the object's {found.<field>}.
	Get string            `json:"get,omitempty"`
	Set map[string]string `json:"set,omitempty"`
	// Part: send only this field of the object Get read, with Set applied to it (Jellyfin's user Policy).
	Part   string `json:"part,omitempty"`
	Method string `json:"method,omitempty"` // default POST
	Path   string `json:"path,omitempty"`
	Body   string `json:"body,omitempty"`
}

// AccountFind is a list to find the user in.
type AccountFind struct {
	List  string            `json:"list"`
	Items string            `json:"items,omitempty"`
	Match map[string]string `json:"match"`
}

// AccountMethods are the ways a login is changed.
var AccountMethods = []string{"reinstall", "api", "manual"}

func (cat *Catalog) validateAccounts() []error {
	var errs []error
	for _, c := range cat.List {
		a := c.Account
		if a == nil {
			continue
		}
		bad := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("%s: account: %s", c.ID, fmt.Sprintf(format, args...)))
		}
		opt := func(name string) *Option {
			for i := range c.Options {
				if c.Options[i].Name == name {
					return &c.Options[i]
				}
			}
			return nil
		}
		if o := opt(a.Password); o == nil || o.Type != "secret" {
			bad("password %q must be a secret option", a.Password)
		}
		if a.User != "" {
			if o := opt(a.User); o == nil || o.Type != "text" {
				bad("user %q must be a text option", a.User)
			}
		}
		if a.User != "" && a.FixedUser != "" {
			bad("give user (an option) or fixed_user, not both (neither: a password with no user name, like Deluge's)")
		}
		if a.Rename && a.User == "" {
			bad("rename needs a user option")
		}
		switch a.Method {
		case "reinstall":
			if len(c.Install) == 0 {
				bad("reinstall: HEMB doesn't install it")
			}
			if len(a.Change) > 0 {
				bad("reinstall takes no change calls")
			}
		case "api":
			if c.Login == nil {
				bad("api: the program needs a login (HEMB's key for its API)")
			}
			if len(a.Change) == 0 {
				bad("api: no change calls")
			}
		case "manual":
			if len(a.Change) > 0 {
				bad("manual takes no change calls")
			}
		default:
			bad("method %q: one of %s", a.Method, strings.Join(AccountMethods, ", "))
		}
		for i, call := range a.Change {
			if call.Path == "" && call.Find == nil {
				bad("change %d: no path", i+1)
			}
			if call.When != "" && call.When != "rename" && call.When != "password" {
				bad("change %d: when is rename or password", i+1)
			}
			if call.When == "rename" && !a.Rename {
				bad("change %d: a rename call, but rename is off", i+1)
			}
			if call.Find != nil && (call.Find.List == "" || len(call.Find.Match) == 0) {
				bad("change %d: find needs list and match", i+1)
			}
			if (call.Get == "") != (len(call.Set) == 0) {
				bad("change %d: get and set go together", i+1)
			}
			if call.Part != "" && call.Get == "" {
				bad("change %d: part needs get", i+1)
			}
		}
		if a.UserPattern != "" {
			if _, err := regexp.Compile(a.UserPattern); err != nil {
				bad("user_pattern: %v", err)
			}
		}
		v := a.Verify
		if v == nil && (c.Login == nil || c.Login.Session == nil) {
			bad("no verify, and no login session to sign in with")
		}
		if v != nil && v.Path == "" && v.Probe == "" {
			bad("verify needs a path or a probe")
		}
		if v != nil && v.Off != nil && (!strings.HasPrefix(v.Off.Path, "/") || v.Off.Field == "" || v.Off.Equals == "" || c.Login == nil) {
			bad("verify off needs a path (starting with /), field and equals, and a login in the manifest to read it with")
		}
		if a.Where == "" {
			bad("where: say where to change it by hand")
		}
		if a.Reset != "" {
			if o := opt(a.Reset); o == nil || o.Type != "secret" || o.Env == "" || o.Generate || o.Required {
				bad("reset %q must be a secret option with env, neither generated nor required", a.Reset)
			}
			if a.Method == "reinstall" {
				bad("reset: a reinstall login is already written at every start")
			}
			if len(c.Install) == 0 {
				bad("reset: HEMB doesn't install it")
			}
		}
	}
	return errs
}
