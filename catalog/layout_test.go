package catalog

import (
	"regexp"
	"strings"
	"testing"
)

// otherMediaPath lists the components allowed to see the media folder somewhere other than /data/media, and
// why. Everything else uses one path, so a program can tell another about a file (Sonarr asking Jellyfin to
// rescan /data/media/tv/Show) and the other finds it.
var otherMediaPath = map[string]string{
	"gerbera":  "DLNA server: serves files to TVs, nothing passes it paths",
	"backrest": "backs up /media read-only; its backup plan names those paths",
}

// ownUser lists the components that write into the library as a user of their own, and why that's accepted.
var ownUser = map[string]string{}

var mount = regexp.MustCompile(`["\s-]\{(media_dir|library_root)\}((?:/[\w.-]+)*):([\w/.-]+)(:ro)?`)

// The one-folder layout: the folder above the library is /data in every program that moves files (so moves
// are instant and hardlinks work), the library itself is /data/media in every program that reads it, and any
// program that can write there runs as the one media user, so the others can rename and delete its files.
func TestOneMediaLayout(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cat.List {
		for _, f := range composeFiles(c) {
			b, err := c.File(f)
			if err != nil {
				t.Fatal(err)
			}
			text := string(b)
			for _, m := range mount.FindAllStringSubmatch(text, -1) {
				v, sub, target, ro := m[1], m[2], m[3], m[4] != ""
				switch {
				case v == "library_root" && (sub != "" || target != "/data"):
					t.Errorf("%s/%s: {library_root} must be mounted whole at /data, not %s%s", c.ID, f, sub, target)
				case v == "media_dir" && sub == "" && target != "/data/media" && otherMediaPath[c.ID] == "":
					t.Errorf("%s/%s: {media_dir} is at %s; mount it at /data/media like every other program (or add a reason to otherMediaPath)", c.ID, f, target)
				}
				if !ro && !mediaUser(text) && ownUser[c.ID] == "" {
					t.Errorf("%s/%s: writes to {%s}%s but doesn't run as the media user (PUID/PGID, user: \"{puid}:{pgid}\" or the image's own setting)", c.ID, f, v, sub)
				}
			}
			// folders inside the library chosen through an option ({photos_dir} = {media_dir}/photos)
			for _, o := range c.Options {
				if o.Type != "path" || !(strings.HasPrefix(o.Default, "{media_dir}") || strings.HasPrefix(o.Default, "{library_root}")) {
					continue
				}
				for _, m := range regexp.MustCompile(`\{`+o.Name+`\}((?:/[\w.-]+)*):([\w/.-]+)(:ro)?`).FindAllStringSubmatch(text, -1) {
					if m[3] == "" && !mediaUser(text) && ownUser[c.ID] == "" {
						t.Errorf("%s/%s: writes to {%s} (inside the library) but doesn't run as the media user", c.ID, f, o.Name)
					}
				}
			}
		}
	}
}

func composeFiles(c Component) []string {
	var out []string
	seen := map[string]bool{}
	add := func(f string) {
		if strings.HasSuffix(f, ".yaml") && !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	for _, s := range c.Install {
		add(s.File)
	}
	return out
}

func mediaUser(compose string) bool {
	for _, s := range []string{`PUID: "{puid}"`, `user: "{puid}:{pgid}"`, `UID: "{puid}"`} {
		if strings.Contains(compose, s) {
			return true
		}
	}
	return false
}
