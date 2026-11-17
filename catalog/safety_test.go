package catalog

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The container-safety lines of the security baseline (docs/practices.md §4) that the catalog itself must keep:
//
//   - SB-5: no container runs privileged, and the Docker socket is mounted only read-only, only in components
//     listed in socketUsers with the reason they need it.
//   - SB-6: app data lives in bind mounts (under {data_dir} or the media folders), never in named volumes, so it
//     stays visible, easy to back up and is never hit by a volume prune.
//   - SB-7: every service has a restart policy, so it comes back after a reboot or power cut. One-off helpers
//     that run and exit (Radicale's login writer) say restart: "no" on purpose.

// socketUsers lists the components allowed to read the Docker socket, and why. Read access to the socket can
// still see every container's settings (including environment variables), so the list stays short.
var socketUsers = map[string]string{
	"diun":    "reads which images the running containers use, to say when a new version is out; it never changes them",
	"glances": "shows each container's CPU and memory use; read-only",
}

var (
	privileged  = regexp.MustCompile(`(?m)^\s*privileged:\s*(true|"true"|yes)\s*$`)
	socketMount = regexp.MustCompile(`/var/run/docker\.sock:[^\s"',\]]+`)
	namedVolume = regexp.MustCompile(`(?m)^volumes:`)
	serviceLine = regexp.MustCompile(`^  ([A-Za-z0-9_.-]+):\s*(#.*)?$`)
)

func TestContainerSafety(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cat.List {
		base := map[string]bool{} // services defined in the base compose files
		for _, f := range composeFiles(c) {
			b, err := c.File(f)
			if err != nil {
				t.Fatal(err)
			}
			for name := range services(string(b)) {
				base[name] = true
			}
		}
		for _, f := range allComposeFiles(c) {
			b, err := c.File(f)
			if err != nil {
				t.Fatal(err)
			}
			text := string(b)
			if privileged.MatchString(text) {
				t.Errorf("%s/%s: privileged containers can do anything on the machine; pass the one device or capability it needs instead", c.ID, f)
			}
			for _, m := range socketMount.FindAllString(text, -1) {
				if socketUsers[c.ID] == "" {
					t.Errorf("%s/%s: mounts the Docker socket; add the reason to socketUsers in catalog/safety_test.go, or drop it", c.ID, f)
				}
				if !strings.HasSuffix(m, ":ro") {
					t.Errorf("%s/%s: the Docker socket must be mounted read-only (%s:ro)", c.ID, f, strings.Split(m, ":")[0])
				}
			}
			if namedVolume.MatchString(text) {
				t.Errorf("%s/%s: uses named volumes; keep app data in a bind mount under {data_dir}/%s so it's visible, backed up and never pruned", c.ID, f, c.ID)
			}
			// A service needs a restart policy where it is defined: in the base file, or in the overlay that adds it.
			for name, block := range services(text) {
				isBase := false
				for _, bf := range composeFiles(c) {
					if bf == f {
						isBase = true
					}
				}
				if !isBase && base[name] {
					continue // an overlay changing a service the base file defines
				}
				if !strings.Contains(block, "\n    restart:") {
					t.Errorf("%s/%s: service %s has no restart policy; add restart: unless-stopped (or restart: \"no\" for a helper that runs once and exits)", c.ID, f, name)
				}
			}
		}
	}
	// Every entry in socketUsers must still be needed, so the list can't silently grow stale.
	for id := range socketUsers {
		c, ok := cat.Get(id)
		if !ok {
			t.Errorf("socketUsers: %s is not in the catalog", id)
			continue
		}
		uses := false
		for _, f := range allComposeFiles(c) {
			if b, err := c.File(f); err == nil && socketMount.Match(b) {
				uses = true
			}
		}
		if !uses {
			t.Errorf("socketUsers: %s no longer mounts the Docker socket; remove it from the list", id)
		}
	}
}

// allComposeFiles is the base compose files plus every overlay an option can add.
func allComposeFiles(c Component) []string {
	out := composeFiles(c)
	seen := map[string]bool{}
	for _, f := range out {
		seen[f] = true
	}
	var extra []string
	for _, o := range c.Options {
		for _, f := range o.Overlay {
			if strings.HasSuffix(f, ".yaml") && !seen[f] {
				seen[f] = true
				extra = append(extra, f)
			}
		}
	}
	sort.Strings(extra)
	return append(out, extra...)
}

// services maps each service name under the top-level services: key to its block of lines. The catalog's
// compose files use two-space indents, which go test ./internal/verbs confirms through docker compose config.
func services(compose string) map[string]string {
	out := map[string]string{}
	in, name := false, ""
	var block strings.Builder
	flush := func() {
		if name != "" {
			out[name] = block.String()
		}
		name = ""
		block.Reset()
	}
	for _, line := range strings.Split(compose, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") { // a top-level key
			flush()
			in = strings.HasPrefix(line, "services:")
			continue
		}
		if !in {
			continue
		}
		if m := serviceLine.FindStringSubmatch(line); m != nil {
			flush()
			name = m[1]
			continue
		}
		block.WriteString("\n" + line)
	}
	flush()
	return out
}
