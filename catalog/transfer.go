package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

// Transfer says how hemb migrate reads a program's libraries and users out through its own API, writes them into
// another program, and which existing tool carries its watch history (docs/migrate.md). It is data, like the rest
// of a manifest: moving between any two programs that both have a transfer block needs no new Go code.
type Transfer struct {
	Libraries *TransferKind `json:"libraries,omitempty"`
	Users     *TransferKind `json:"users,omitempty"`
	Watched   *Watched      `json:"watched,omitempty"`
	Notes     string        `json:"notes,omitempty"`
}

// TransferKind is one kind of thing (libraries, users) in one program: how to read the list and how to add one.
// Read and add use shared names, so any reader pairs with any writer:
//
//	name   the library's or user's name
//	type   a library's content: movies, tvshows, music, musicvideos, photos, homevideos, books, mixed
//	paths  a library's folders, as the program sees them
type TransferKind struct {
	List   string            `json:"list,omitempty"`   // read: the API path of the list, under the login base
	Items  string            `json:"items,omitempty"`  // the answer's field holding the list; dots go into objects (MediaContainer.Directory)
	Fields map[string]string `json:"fields,omitempty"` // shared name <- the program's field; dots go into objects and lists (Location.path)
	Skip   map[string]string `json:"skip,omitempty"`   // leave out items whose field has this value (Plex's account 0 is the server itself)
	Types  map[string]string `json:"types,omitempty"`  // read: the program's type -> the shared type

	Add      *Step             `json:"add,omitempty"`       // write: an api-ensure step; {item.name}, {item.type}, {item.name_q}, {item.paths_q}
	AddTypes map[string]string `json:"add_types,omitempty"` // write: shared type -> the program's type (a type left out can't be added)
	// PathsParam is the query parameter that carries one folder in add's URL; {item.paths_q} repeats it for each
	// (Jellyfin: paths=%2Fdata%2Fmedia%2Fmovies&paths=...).
	PathsParam string `json:"paths_param,omitempty"`
	// Password: users get a password HEMB makes, one each, kept in secrets/<id>.user-<name> beside hemb.json and
	// sent as {secret:consumer.user} in add's body.
	Password bool `json:"password,omitempty"`
}

// Watched names the existing tool that copies watch history from or to this program, and how it calls it.
type Watched struct {
	Tool string `json:"tool"` // a tool in migrate/<id>.json
	As   string `json:"as"`   // the tool's name for this kind of server (JellyPlex-Watched: plex, jellyfin, emby)
	// Busy: while an object matching it is in the list, the program is still reading its folders and the tool
	// would find little to match (Jellyfin: the RefreshLibrary task is Running).
	Busy *Busy `json:"busy,omitempty"`
}

type Busy struct {
	List  string            `json:"list"`
	Items string            `json:"items,omitempty"`
	Match map[string]string `json:"match"`
	Text  string            `json:"text"` // what the person waits for
}

// Tool is an existing program hemb migrate runs once, in a throwaway container, to carry something HEMB doesn't
// copy itself (watch history). HEMB writes its config file from the template and passes the two programs' API
// keys only in an environment variable, so no key is ever written to disk outside HEMB's secrets folder.
type Tool struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Homepage string `json:"homepage"`
	Image    string `json:"image"`
	// Config is a template in migrate/<id>/ that HEMB fills ({source.as}, {source.url}, {target.as},
	// {target.url}, {library_mappings}, {user_mappings}) and mounts read-only at Mount.
	Config string `json:"config"`
	Mount  string `json:"mount"`
	// TokensEnv is the variable that takes the keys, as a JSON object {"source": key, "target": key}.
	TokensEnv string `json:"tokens_env"`
	// LibraryMap and UserMap are the template for one mapping entry ({source} and {target} names, JSON-quoted),
	// added under {library_mappings} / {user_mappings} for names that differ between the two programs.
	LibraryMap string `json:"library_map,omitempty"`
	UserMap    string `json:"user_map,omitempty"`
	Notes      string `json:"notes,omitempty"`

	fsys fs.FS
}

// File reads a file from the tool's folder (its config template).
func (t Tool) File(name string) ([]byte, error) {
	if strings.Contains(name, "..") || strings.HasPrefix(name, "/") {
		return nil, fmt.Errorf("%s: bad file name %q", t.ID, name)
	}
	return fs.ReadFile(t.fsys, path.Join("migrate", t.ID, name))
}

// SharedTypes are the library types every transfer block speaks.
var SharedTypes = map[string]bool{"movies": true, "tvshows": true, "music": true, "musicvideos": true, "photos": true,
	"homevideos": true, "books": true, "mixed": true}

func loadTools(fsys fs.FS) ([]Tool, error) {
	entries, err := fs.ReadDir(fsys, "migrate")
	if errors.Is(err, fs.ErrNotExist) { // test catalogs leave it out
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Tool
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := fs.ReadFile(fsys, path.Join("migrate", e.Name()))
		if err != nil {
			return nil, err
		}
		var t Tool
		dec := json.NewDecoder(strings.NewReader(string(b)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&t); err != nil {
			return nil, fmt.Errorf("migrate/%s: %w", e.Name(), err)
		}
		if t.ID+".json" != e.Name() {
			return nil, fmt.Errorf("migrate/%s: id %q must match the file name", e.Name(), t.ID)
		}
		t.fsys = fsys
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Tool finds a migrate tool by id.
func (cat *Catalog) Tool(id string) (Tool, bool) {
	for _, t := range cat.Tools {
		if t.ID == id {
			return t, true
		}
	}
	return Tool{}, false
}

// validateTransfer checks every transfer block: reads have a list and a name field, types map to shared types,
// adds are api-ensure steps on a program HEMB can sign in to, and watched names a tool that exists.
func (cat *Catalog) validateTransfer() []error {
	var errs []error
	bad := func(c Component, format string, a ...any) {
		errs = append(errs, fmt.Errorf("%s: transfer: %s", c.ID, fmt.Sprintf(format, a...)))
	}
	for _, t := range cat.Tools {
		if t.Name == "" || t.Image == "" || t.Config == "" || t.Mount == "" || t.TokensEnv == "" {
			errs = append(errs, fmt.Errorf("migrate/%s: name, image, config, mount and tokens_env are required", t.ID))
		}
		if _, err := t.File(t.Config); err != nil {
			errs = append(errs, fmt.Errorf("migrate/%s: %v", t.ID, err))
		}
	}
	for _, c := range cat.List {
		tr := c.Transfer
		if tr == nil {
			continue
		}
		if c.Login == nil {
			bad(c, "HEMB reads and writes through the program's API, so it needs a login")
		}
		for kind, k := range map[string]*TransferKind{"libraries": tr.Libraries, "users": tr.Users} {
			if k == nil {
				continue
			}
			if k.List == "" && k.Add == nil {
				bad(c, "%s: neither list nor add", kind)
			}
			if k.List != "" && k.Fields["name"] == "" {
				bad(c, "%s: list needs fields.name", kind)
			}
			for f := range k.Fields {
				if f != "name" && f != "type" && f != "paths" {
					bad(c, "%s: unknown shared field %q (name, type, paths)", kind, f)
				}
			}
			for from, to := range k.Types {
				if !SharedTypes[to] {
					bad(c, "%s: types: %s maps to %q, not a shared type", kind, from, to)
				}
			}
			for from := range k.AddTypes {
				if !SharedTypes[from] {
					bad(c, "%s: add_types: %q isn't a shared type", kind, from)
				}
			}
			if k.Add != nil {
				if k.Add.Verb != "api-ensure" || k.Add.Collection == "" || len(k.Add.Match) == 0 {
					bad(c, "%s: add must be an api-ensure step with a collection and a match", kind)
				}
				if kind == "libraries" && (len(k.AddTypes) == 0 || k.PathsParam == "") {
					bad(c, "%s: add needs add_types and paths_param", kind)
				}
			}
		}
		if w := tr.Watched; w != nil {
			if _, ok := cat.Tool(w.Tool); !ok {
				bad(c, "watched: no tool %q in migrate/", w.Tool)
			}
			if w.As == "" {
				bad(c, "watched: as is required")
			}
			if b := w.Busy; b != nil && (b.List == "" || len(b.Match) == 0 || b.Text == "") {
				bad(c, "watched: busy needs list, match and text")
			}
		}
	}
	return errs
}
