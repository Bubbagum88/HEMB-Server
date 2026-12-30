package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// Changed is told of every change to a saved setup, for HEMB's history (internal/events): the settings that differ,
// or the name of the secret that was saved, never its value. Set by the hemb command; nil: nobody listens.
var Changed func(c Config, changes []Difference, secret string)

// Difference is one setting before and after, ready to show: secrets are hidden. Empty: not set.
type Difference struct{ What, Old, New string }

// For says who changes this config (kept in memory only), for Changed.
func (c Config) For(who any) Config { c.who = who; return c }

// Who is what For was told, nil when nobody said.
func (c Config) Who() any { return c.who }

// Diff lists the settings that differ between two setups, in words a person can follow: jellyfin.vars.gpu.
func Diff(old, now Config) []Difference {
	a, b := flat(old), flat(now)
	names := slices.Collect(maps.Keys(a))
	for k := range b {
		if _, ok := a[k]; !ok {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	var out []Difference
	for _, k := range names {
		if a[k] != b[k] {
			out = append(out, Difference{What: k, Old: shown(k, a[k]), New: shown(k, b[k])})
		}
	}
	return out
}

// flat is a setup as setting name to value.
func flat(c Config) map[string]string {
	out := map[string]string{}
	b, err := json.Marshal(c)
	if err != nil {
		return out
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	if dec.Decode(&v) == nil {
		flatten(out, "", v)
	}
	return out
}

func flatten(out map[string]string, name string, v any) {
	sub := func(k string) string {
		if name == "" {
			return k
		}
		return name + "." + k
	}
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			flatten(out, sub(k), x)
		}
	case []any:
		var plain []string
		for i, x := range t {
			m, ok := x.(map[string]any)
			if !ok {
				plain = append(plain, fmt.Sprint(x))
				continue
			}
			// named by what it is, not by its place in the list: moving one isn't a change to all after it
			key := fmt.Sprint(i + 1)
			for _, k := range []string{"id", "name", "at", "share", "guest"} {
				if s, ok := m[k].(string); ok && s != "" {
					key = s
					break
				}
			}
			if name == "components" {
				out[key] = "in this home"
				delete(m, "id")
				flatten(out, key, m)
				continue
			}
			for base, n := key, 2; hasPrefixKey(out, sub(key)); n++ {
				key = fmt.Sprintf("%s (%d)", base, n)
			}
			flatten(out, sub(key), m)
		}
		if len(plain) > 0 {
			out[name] = strings.Join(plain, ", ")
		}
	case nil:
	case string:
		if t != "" {
			out[name] = t
		}
	default:
		out[name] = fmt.Sprint(t)
	}
}

func hasPrefixKey(m map[string]string, p string) bool {
	for k := range m {
		if k == p || strings.HasPrefix(k, p+".") {
			return true
		}
	}
	return false
}

// shown is a value for the history: hidden when its name says it's a secret, without a login in an address, and cut
// short when it's long.
func shown(name, v string) string {
	if v == "" {
		return ""
	}
	last := strings.ToLower(name[strings.LastIndexByte(name, '.')+1:])
	if !strings.HasSuffix(last, "_file") {
		for _, s := range []string{"pass", "secret", "token", "api_key", "apikey", "private"} {
			if strings.Contains(last, s) {
				return "(hidden)"
			}
		}
	}
	if u, err := url.Parse(v); err == nil && u.User != nil {
		u.User = url.User("hidden")
		v = u.String()
	}
	if strings.Contains(strings.ToLower(v), "pass") && strings.Contains(v, "=") { // mount options with a login in them
		return "(hidden)"
	}
	if r := []rune(v); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return v
}
