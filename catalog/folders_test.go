package catalog

import (
	"regexp"
	"strings"
	"testing"
)

// Folders HEMB makes before an app starts (docs/lifecycle-and-data.md §3.1, issue #38). Bind mounts under HEMB's
// folders are made owned by the media user; a database's own folder must say owner "image", because the database
// image sets its owner and mode itself (Postgres wants 0700 and its own user) and a folder made for the media
// user would be wrong for it.

var (
	databaseImage = regexp.MustCompile(`image:\s*\S*(postgres|mariadb|mysql|mongo)\S*`)
	volumeLine    = regexp.MustCompile(`(?m)^\s*-\s+["']?([^:"'\s]+):/[^\s]*`)
	folderOwner   = regexp.MustCompile(`^(|image|\d+:\d+)$`)
)

func TestFolders(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cat.List {
		declared := map[string]string{}
		for _, f := range c.Folders {
			if !strings.HasPrefix(f.Path, "/") && !strings.HasPrefix(f.Path, "{") {
				t.Errorf("%s: folder %q must be an absolute path or start with a {folder} var", c.ID, f.Path)
			}
			if !folderOwner.MatchString(f.Owner) {
				t.Errorf("%s: folder %s owner %q: want \"\" (the media user), \"image\" or \"uid:gid\"", c.ID, f.Path, f.Owner)
			}
			declared[f.Path] = f.Owner
		}
		if len(c.Folders) > 0 && len(c.Install) == 0 {
			t.Errorf("%s: has folders but HEMB doesn't install it", c.ID)
		}
		for _, file := range allComposeFiles(c) {
			b, err := c.File(file)
			if err != nil {
				t.Fatal(err)
			}
			for name, block := range services(string(b)) {
				db := databaseImage.MatchString(block)
				for _, m := range volumeLine.FindAllStringSubmatch(block, -1) {
					src := m[1]
					if !strings.HasPrefix(src, "/") && !strings.HasPrefix(src, "{") && !strings.HasPrefix(src, ".") {
						t.Errorf("%s/%s: service %s mounts the named volume %q; use a bind mount under {data_dir}/%s", c.ID, file, name, src, c.ID)
					}
					if db && strings.HasPrefix(src, "{data_dir}") && declared[src] != "image" {
						t.Errorf("%s/%s: database service %s mounts %s; add it to folders with \"owner\": \"image\" so HEMB leaves its owner to the image", c.ID, file, name, src)
					}
				}
			}
		}
	}
}
