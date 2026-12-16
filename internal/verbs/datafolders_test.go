package verbs

import (
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

func TestDataFolders(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.DataDir, cfg.MediaDir = "/srv/hemb", "/srv/media/library"
	for _, id := range []string{"jellyfin", "immich", "sonarr", "radicale", "mealie"} {
		cfg.Components = []config.Instance{{ID: id, Install: true}}
		p := engine.Build(cfg, cat, sysinfo.Info{})
		var n *engine.Node
		for _, x := range p.Nodes {
			if x.Component.ID == id {
				n = x
			}
		}
		if n == nil {
			t.Fatalf("%s not in the plan", id)
		}
		got, err := DataFolders(n.Component, p.Vars(n, nil, nil))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 {
			t.Errorf("%s: no data folders", id)
		}
		for _, f := range got {
			if f == "/srv/hemb" || len(f) <= len("/srv/hemb/") || f[:len("/srv/hemb/")] != "/srv/hemb/" {
				t.Errorf("%s: %s isn't inside data_dir", id, f)
			}
		}
		t.Logf("%s: %v", id, got)
	}
}
