package agent

import (
	"archive/tar"
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// appData makes a data folder like an app leaves: nested folders, a database file, an empty file, a symbolic link
// and a hard link, with their own permissions and times.
func appData(t *testing.T, dir string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "db", "base"), 0o700))
	must(os.WriteFile(filepath.Join(dir, "db", "base", "1259"), bytes.Repeat([]byte("pg"), 300_000), 0o600))
	must(os.WriteFile(filepath.Join(dir, "config.xml"), []byte("<Config><ApiKey>x</ApiKey></Config>"), 0o640))
	must(os.WriteFile(filepath.Join(dir, "empty"), nil, 0o644))
	must(os.Symlink("db/base/1259", filepath.Join(dir, "latest")))
	must(os.Link(filepath.Join(dir, "config.xml"), filepath.Join(dir, "config.bak")))
	old := time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC)
	must(os.Chtimes(filepath.Join(dir, "config.xml"), old, old))
	must(os.Chtimes(filepath.Join(dir, "db"), old, old))
}

func checkAppData(t *testing.T, dir string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "db", "base", "1259"))
	if err != nil || len(b) != 600_000 {
		t.Fatalf("database file: %d bytes, %v", len(b), err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "config.xml")); string(b) != "<Config><ApiKey>x</ApiKey></Config>" {
		t.Errorf("config.xml = %q", b)
	}
	if fi, err := os.Stat(filepath.Join(dir, "config.xml")); err != nil || fi.Mode().Perm() != 0o640 || !fi.ModTime().Equal(time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("config.xml: %v %v", fi.Mode(), err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "db")); err != nil || fi.Mode().Perm() != 0o700 || fi.ModTime().Year() != 2025 {
		t.Errorf("db folder: %v %v %v", fi.Mode(), fi.ModTime(), err)
	}
	if l, err := os.Readlink(filepath.Join(dir, "latest")); err != nil || l != "db/base/1259" {
		t.Errorf("link: %q %v", l, err)
	}
	a, _ := os.Stat(filepath.Join(dir, "config.xml"))
	c, _ := os.Stat(filepath.Join(dir, "config.bak"))
	if a == nil || c == nil || !os.SameFile(a, c) {
		t.Error("the hard link came out as two files")
	}
	if fi, err := os.Stat(filepath.Join(dir, "empty")); err != nil || fi.Size() != 0 {
		t.Errorf("empty file: %v", err)
	}
	if _, err := os.Stat(dir + copySuffix); !os.IsNotExist(err) {
		t.Errorf("the copy's working folder was left behind: %v", err)
	}
}

func TestDataRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links")
	}
	src, dst := t.TempDir(), t.TempDir()
	appData(t, filepath.Join(src, "jellyfin", "config"))
	from := []string{filepath.Join(src, "jellyfin", "config"), filepath.Join(src, "jellyfin", "never-written")}
	to := []string{filepath.Join(dst, "tank", "jellyfin", "config"), filepath.Join(dst, "tank", "jellyfin", "never-written")}
	if err := os.MkdirAll(to[0], 0o755); err != nil { // an empty folder there already is fine
		t.Fatal(err)
	}

	size, err := MeasureData(from)
	if err != nil || size.Files != 4 || size.Bytes != 600_000+2*35 || len(size.Missing) != 1 {
		t.Fatalf("measure: %+v %v", size, err)
	}
	var stream bytes.Buffer
	if err := WriteData(&stream, from); err != nil {
		t.Fatal(err)
	}
	var done []string
	if err := ReadData(bytes.NewReader(stream.Bytes()), to, func(c Copied) {
		done = append(done, c.Detail())
	}); err != nil {
		t.Fatal(err)
	}
	checkAppData(t, to[0])
	if _, err := os.Stat(to[1]); !os.IsNotExist(err) {
		t.Errorf("a folder that wasn't there was made: %v", err)
	}
	if len(done) != 1 || !strings.Contains(done[0], "3 files") || !strings.HasSuffix(done[0], "checked") {
		t.Errorf("reported %q", done) // the hard link is one file on disk
	}

	// again, after the app ran there: what is there is renamed aside and kept, never written over
	if err := os.WriteFile(filepath.Join(to[0], "written-since"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var kept []string
	if err := ReadData(bytes.NewReader(stream.Bytes()), to, func(c Copied) { kept = append(kept, c.KeptAs) }); err != nil {
		t.Fatal(err)
	}
	checkAppData(t, to[0])
	if _, err := os.Stat(filepath.Join(to[0], "written-since")); !os.IsNotExist(err) {
		t.Error("the copy was mixed into what was there")
	}
	if len(kept) != 1 || !strings.HasPrefix(kept[0], to[0]+".before-move-") {
		t.Fatalf("kept %q", kept)
	}
	if _, err := os.Stat(filepath.Join(kept[0], "written-since")); err != nil {
		t.Errorf("what was there before is gone: %v", err)
	}
	if d := (Copied{Folder: to[0], Files: 3, Bytes: 2048, KeptAs: kept[0]}).Detail(); !strings.Contains(d, "kept as "+kept[0]) {
		t.Errorf("detail %q", d)
	}
}

func TestDataCutOffOrChangedIsThrownAway(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "app", "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "app", "data", "library.db"), bytes.Repeat([]byte("A"), 100_000), 0o644); err != nil {
		t.Fatal(err)
	}
	var stream bytes.Buffer
	if err := WriteData(&stream, []string{filepath.Join(src, "app", "data")}); err != nil {
		t.Fatal(err)
	}
	full := stream.Bytes()
	changed := bytes.Replace(append([]byte(nil), full...), []byte("AAAA"), []byte("AAAB"), 1)
	for name, in := range map[string][]byte{
		"cut off":     full[:len(full)/2],
		"no sums":     full[:60_000+1024],
		"changed":     changed,
		"cut at sums": full[:bytes.Index(full, []byte(sumsEntry))+512],
	} {
		dst := filepath.Join(t.TempDir(), "srv", "data")
		err := ReadData(bytes.NewReader(in), []string{dst}, nil)
		if err == nil {
			t.Errorf("%s: put in place", name)
		}
		if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
			t.Errorf("%s: folder made (%v)", name, err)
		}
		if _, serr := os.Stat(dst + copySuffix); !os.IsNotExist(serr) {
			t.Errorf("%s: working folder left (%v)", name, err)
		}
	}
}

func TestDataEntriesStayInsideTheirFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links")
	}
	outside := t.TempDir()
	for name, entries := range map[string][]*tar.Header{
		"dot dot":       {{Name: "0/../../escaped", Typeflag: tar.TypeReg, Mode: 0o644}},
		"other folder":  {{Name: "7/x", Typeflag: tar.TypeReg, Mode: 0o644}},
		"absolute":      {{Name: "/etc/x", Typeflag: tar.TypeReg, Mode: 0o644}},
		"through link":  {{Name: "0/", Typeflag: tar.TypeDir, Mode: 0o755}, {Name: "0/out", Typeflag: tar.TypeSymlink, Linkname: outside}, {Name: "0/out/escaped", Typeflag: tar.TypeReg, Mode: 0o644}},
		"link to other": {{Name: "0/", Typeflag: tar.TypeDir, Mode: 0o755}, {Name: "0/h", Typeflag: tar.TypeLink, Linkname: "0/../../../etc/passwd"}},
	} {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		for _, h := range entries {
			if err := tw.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
		}
		_ = tw.WriteHeader(&tar.Header{Name: sumsEntry, Typeflag: tar.TypeReg, Size: 2, Mode: 0o600})
		_, _ = tw.Write([]byte("{}"))
		_ = tw.Close()
		dst := filepath.Join(t.TempDir(), "srv", "data")
		if err := ReadData(&b, []string{dst}, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Stat(filepath.Join(outside, "escaped")); err == nil {
			t.Fatalf("%s: wrote outside the folder", name)
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Errorf("%s: put in place", name)
		}
	}
}

func TestDataFoldersMustBeAnAppsOwn(t *testing.T) {
	for _, f := range []string{"/", "/srv", "srv/hemb/data", ""} {
		if _, err := MeasureData([]string{f}); err == nil {
			t.Errorf("measured %q", f)
		}
		if err := WriteData(io.Discard, []string{f}); err == nil {
			t.Errorf("sent %q", f)
		}
		if err := ReadData(strings.NewReader(""), []string{f}, nil); err == nil {
			t.Errorf("received into %q", f)
		}
	}
}

// Machine to machine: the HEMB machine asks A for a ticket and B to fetch with it; the data goes from A to B.
func TestDataMachineToMachine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links")
	}
	a, b := newServer(t), newServer(t)
	ca, cb := pairedClient(t, a), pairedClient(t, b)
	src := filepath.Join(t.TempDir(), "volume1", "hemb", "immich")
	appData(t, src)
	dst := filepath.Join(t.TempDir(), "tank", "hemb", "immich")

	o, err := ca.OfferData(ctx(t), OfferRequest{Version: "v1", Folders: []string{src}})
	if err != nil || o.Files != 4 || len(o.Ticket) < 32 {
		t.Fatalf("offer %+v %v", o, err)
	}
	var steps []Step
	if err := cb.ReceiveData(ctx(t), ReceiveRequest{Version: "v1", To: []string{dst}, From: ptrTo(ca.Source(o))}, func(st Step) { steps = append(steps, st) }); err != nil {
		t.Fatal(err)
	}
	checkAppData(t, dst)
	if len(steps) != 1 || steps[0].Outcome.Status != verbs.Done || !strings.Contains(steps[0].Outcome.Detail, dst) {
		t.Errorf("steps %+v", steps)
	}

	// a ticket works once
	err = cb.ReceiveData(ctx(t), ReceiveRequest{Version: "v1", To: []string{dst + "2"}, From: ptrTo(ca.Source(o))}, nil)
	if err == nil || !strings.Contains(err.Error(), "ticket isn't good") {
		t.Errorf("ticket used twice: %v", err)
	}
	// and not after 15 minutes
	o, _ = ca.OfferData(ctx(t), OfferRequest{Version: "v1", Folders: []string{src}})
	a.now = func() time.Time { return time.Now().Add(16 * time.Minute) }
	if _, err := ca.FetchData(ctx(t), o); err == nil || !strings.Contains(err.Error(), "ticket isn't good") {
		t.Errorf("old ticket: %v", err)
	}
	a.now = nil
	// a controller's key isn't a ticket, and nothing else opens the stream
	req, _ := http.NewRequest(http.MethodGet, "https://"+ca.Addr+"/v1/data/fetch", nil)
	req.Header.Set("Authorization", "Bearer "+ca.Token)
	if resp, err := pinned(ca.Fingerprint, 5*time.Second).Do(req); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("fetch with the controller's key: %v %v", resp, err)
	}
	// only a paired controller may ask for a ticket or a copy
	stranger := &Client{Addr: ca.Addr, Fingerprint: ca.Fingerprint, Token: strings.Repeat("0", 64)}
	if _, err := stranger.OfferData(ctx(t), OfferRequest{Version: "v1", Folders: []string{src}}); err == nil {
		t.Error("an unpaired client got a ticket")
	}
	// another HEMB version
	if _, err := ca.OfferData(ctx(t), OfferRequest{Version: "v2", Folders: []string{src}}); err == nil || !strings.Contains(err.Error(), "same version") {
		t.Errorf("other version: %v", err)
	}
}

// From and to the HEMB machine itself: it sends its folders as the request's body, or fetches them.
func TestDataToAndFromTheHEMBMachine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links")
	}
	s := newServer(t)
	c := pairedClient(t, s)
	here := filepath.Join(t.TempDir(), "srv", "hemb", "mealie")
	appData(t, here)
	there := filepath.Join(t.TempDir(), "tank", "hemb", "mealie")
	if err := c.SendData(ctx(t), "v1", []string{here}, []string{there}, nil); err != nil {
		t.Fatal(err)
	}
	checkAppData(t, there)
	// a folder there that holds files is renamed aside, and the step says so
	var steps []Step
	if err := c.SendData(ctx(t), "v1", []string{here}, []string{there}, func(st Step) { steps = append(steps, st) }); err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || !strings.Contains(steps[0].Outcome.Detail, "kept as "+there+".before-move-") {
		t.Errorf("second send: %+v", steps)
	}
	checkAppData(t, there)

	o, err := c.OfferData(ctx(t), OfferRequest{Version: "v1", Folders: []string{there}})
	if err != nil {
		t.Fatal(err)
	}
	body, err := c.FetchData(ctx(t), o)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	back := filepath.Join(t.TempDir(), "srv", "hemb", "mealie")
	if err := ReadData(body, []string{back}, nil); err != nil {
		t.Fatal(err)
	}
	checkAppData(t, back)
}

func TestHumanBytes(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1536: "1.5 KB", 5 << 30: "5.0 GB"} {
		if got := HumanBytes(n); got != want {
			t.Errorf("%d: %q", n, got)
		}
	}
}

func ptrTo[T any](v T) *T { return &v }
