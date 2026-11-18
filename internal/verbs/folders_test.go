package verbs

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// folderVars are a component's vars with HEMB's folders in a temporary directory.
func folderVars(t *testing.T, cat *catalog.Catalog, c catalog.Component) (map[string]string, string) {
	t.Helper()
	root := t.TempDir()
	cfg := config.Default()
	cfg.ServerIP = "192.168.1.50"
	cfg.DataDir = filepath.Join(root, "hemb")
	cfg.MediaDir = filepath.Join(root, "hemb", "media")
	cfg.DownloadsDir = filepath.Join(root, "hemb", "downloads")
	p := engine.Build(cfg, cat, sysinfo.Info{})
	return p.Vars(&engine.Node{Instance: config.Instance{ID: c.ID, Install: true}, Component: c, Host: "192.168.1.50"}, nil, nil), root
}

func TestFoldersAreMadeForTheMediaUser(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cat.Get("immich")
	vars, root := folderVars(t, cat, c)
	owners := map[string]string{}
	r := New(nil, t.TempDir(), false)
	r.Chown = func(p string, uid, gid int) error {
		owners[strings.TrimPrefix(p, root)] = vars["puid"] + ":" + vars["pgid"]
		if uid != 1000 || gid != 1000 {
			t.Errorf("%s given to %d:%d, want the media user", p, uid, gid)
		}
		return nil
	}
	o, made := r.Folders(context.Background(), c, vars)
	if o.Status != Done {
		t.Fatalf("%+v", o)
	}
	var got []string
	for _, m := range made {
		got = append(got, strings.TrimPrefix(m, root))
	}
	sort.Strings(got)
	want := []string{"/hemb/immich", "/hemb/immich/model-cache", "/hemb/immich/postgres", "/hemb/media/photos", "/hemb/media/photos/immich"} // not /hemb or /hemb/media: HEMB's own
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("made %v\nwant %v", got, want)
	}
	// The database's folder is made empty and left to the image; every other one goes to the media user.
	if _, ok := owners["/hemb/immich/postgres"]; ok {
		t.Error("the Postgres folder was given to the media user; the image sets its own owner")
	}
	if _, ok := owners["/hemb/media/photos/immich"]; !ok {
		t.Error("Immich's photos folder wasn't given to the media user")
	}
	if st, err := os.Stat(filepath.Join(root, "hemb/immich")); err != nil || st.Mode()&os.ModeSetgid == 0 || st.Mode().Perm() != 0o775 {
		t.Errorf("mode of a folder for the media user: %v %v, want 2775", st.Mode(), err)
	}

	// Applying again changes nothing and makes nothing.
	o, made = r.Folders(context.Background(), c, vars)
	if o.Status != Done || len(made) != 0 {
		t.Fatalf("second run: %+v %v", o, made)
	}
}

func TestFoldersSkipFilesAndOtherPeoplesFolders(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cat.Get("sabnzbd") // mounts {data_dir}/sabnzbd/hemb-key.py, a file a template step writes
	vars, root := folderVars(t, cat, c)
	if err := os.MkdirAll(filepath.Join(root, "hemb", "sabnzbd"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := New(nil, t.TempDir(), false)
	r.Chown = func(p string, uid, gid int) error {
		if strings.HasSuffix(p, "/sabnzbd") {
			t.Errorf("an existing folder was changed: %s", p)
		}
		return nil
	}
	_, made := r.Folders(context.Background(), c, vars)
	for _, m := range made {
		if strings.HasSuffix(m, ".py") || strings.HasSuffix(m, "/sabnzbd") {
			t.Errorf("made %s", m)
		}
	}
	if st, err := os.Stat(filepath.Join(root, "hemb", "sabnzbd", "hemb-key.py")); err == nil && st.IsDir() {
		t.Error("the key script's path became a folder")
	}
}

func TestFoldersDryRunMakesNothing(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cat.Get("jellyfin")
	vars, root := folderVars(t, cat, c)
	r := New(nil, t.TempDir(), true)
	o, made := r.Folders(context.Background(), c, vars)
	if o.Status != Planned || len(made) != 0 || !strings.Contains(o.Detail, "media/movies") {
		t.Fatalf("%+v %v", o, made)
	}
	if _, err := os.Stat(filepath.Join(root, "hemb")); err == nil {
		t.Error("a dry run made a folder")
	}
}

func TestMountSources(t *testing.T) {
	got := MountSources("services:\n  a:\n    volumes:\n      - /srv/x:/config\n      - \"/srv/y:/y:ro\"\n      - ./rel:/r\n    environment:\n      - TZ=UTC\n    ports:\n      - \"8080:80\"\n")
	if strings.Join(got, " ") != "/srv/x /srv/y" {
		t.Errorf("%v", got)
	}
}

// A download client mounts the folder above the library as /data: the library and downloads folders inside it are
// made with it, so hardlinks and moves work from the first download.
func TestFoldersUnderLibraryRoot(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cat.Get("sonarr")
	vars, _ := folderVars(t, cat, c)
	r := New(nil, t.TempDir(), false)
	r.Chown = func(string, int, int) error { return nil }
	if o, _ := r.Folders(context.Background(), c, vars); o.Status != Done {
		t.Fatalf("%+v", o)
	}
	for _, d := range []string{vars["downloads_dir"], vars["media_dir"] + "/tv"} {
		if _, err := os.Stat(d); err != nil {
			t.Errorf("%s wasn't made: %v", d, err)
		}
	}
}
