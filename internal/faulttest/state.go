package faulttest

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// timestamp: an RFC 3339 time, which differs between any two runs.
var timestamp = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)`)

// Files reads every file under dir, by path relative to dir, with dir itself written as <dir> inside the contents
// (so two runs in different folders compare) and times as <time>. HEMB's leftover temporary files are listed under Temp instead.
type State struct {
	Files map[string]string
	Modes map[string]fs.FileMode
	Temp  []string
}

func Read(t *testing.T, dir string) State {
	t.Helper()
	st := State{Files: map[string]string{}, Modes: map[string]fs.FileMode{}}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if strings.Contains(d.Name(), ".hemb-tmp-") {
			st.Temp = append(st.Temp, rel)
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		info, _ := d.Info()
		st.Files[rel] = timestamp.ReplaceAllString(strings.ReplaceAll(string(b), dir, "<dir>"), "<time>")
		st.Modes[rel] = info.Mode().Perm()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// Mask replaces each secret's value, wherever it appears, with its name, so states with different generated
// passwords compare. secrets maps a file (relative path) holding one secret to the name to show.
func (st State) Mask(secrets map[string]string) State {
	out := State{Files: map[string]string{}, Modes: st.Modes, Temp: st.Temp}
	type pair struct{ value, name string }
	var vals []pair
	for f, name := range secrets {
		if v := strings.TrimSpace(st.Files[f]); v != "" {
			vals = append(vals, pair{v, "<secret " + name + ">"})
		}
	}
	sort.Slice(vals, func(i, j int) bool { return len(vals[i].value) > len(vals[j].value) })
	for f, c := range st.Files {
		for _, p := range vals {
			c = strings.ReplaceAll(c, p.value, p.name)
		}
		out.Files[f] = c
	}
	return out
}

// Diff lists how got differs from want: missing and extra files, other contents and modes. Files for which skip
// is true aren't compared.
func Diff(want, got State, skip func(path string) bool) []string {
	var d []string
	for f, w := range want.Files {
		if skip != nil && skip(f) {
			continue
		}
		g, ok := got.Files[f]
		switch {
		case !ok:
			d = append(d, "missing "+f)
		case g != w:
			d = append(d, "different "+f+":\n--- want\n"+w+"\n--- got\n"+g)
		case got.Modes[f] != want.Modes[f]:
			d = append(d, "mode of "+f+": "+got.Modes[f].String()+", want "+want.Modes[f].String())
		}
	}
	for f := range got.Files {
		if _, ok := want.Files[f]; !ok && (skip == nil || !skip(f)) {
			d = append(d, "extra "+f)
		}
	}
	sort.Strings(d)
	return d
}
