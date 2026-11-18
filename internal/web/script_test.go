package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The pages' scripts must parse: one stray quote stops the whole wizard at "Loading…". Checked with node when
// it is installed (it is on CI's runners); skipped otherwise.
func TestPageScriptsParse(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node isn't installed")
	}
	for name, html := range map[string][]byte{"index.html": page, "setup.html": setupPage} {
		s := string(html)
		i, j := strings.Index(s, "<script>"), strings.LastIndex(s, "</script>")
		if i < 0 || j < i {
			t.Fatalf("%s: no script", name)
		}
		f := filepath.Join(t.TempDir(), name+".js")
		if err := os.WriteFile(f, []byte(s[i+len("<script>"):j]), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(node, "--check", f).CombinedOutput(); err != nil {
			t.Errorf("%s: the script doesn't parse:\n%s", name, out)
		}
	}
}
