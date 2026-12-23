package ops

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// dataMachine plays a paired machine's agent with the real copy code on this machine's folders.
type dataMachine struct {
	host    string
	free    uint64 // 0: doesn't say
	offered []string
	asked   []string // what it was asked to do
	others  map[string]*dataMachine
}

func (m *dataMachine) OfferData(_ context.Context, req agent.OfferRequest) (agent.Offer, error) {
	m.asked = append(m.asked, "offer")
	size, err := agent.MeasureData(req.Folders)
	m.offered = req.Folders
	return agent.Offer{Ticket: "t-" + m.host, DataSize: size}, err
}

func (m *dataMachine) Source(o agent.Offer) agent.DataSource {
	return agent.DataSource{Addr: m.host + ":8781", Fingerprint: "sha256:" + m.host, Ticket: o.Ticket}
}

func (m *dataMachine) stream() io.ReadCloser {
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(agent.WriteData(pw, m.offered)) }()
	return pr
}

func (m *dataMachine) FetchData(context.Context, agent.Offer) (io.ReadCloser, error) {
	m.asked = append(m.asked, "fetch")
	return m.stream(), nil
}

func (m *dataMachine) ReceiveData(_ context.Context, req agent.ReceiveRequest, progress func(agent.Step)) error {
	m.asked = append(m.asked, "receive from "+req.From.Addr)
	src := m.others[strings.TrimSuffix(req.From.Addr, ":8781")]
	if src == nil || req.From.Ticket != "t-"+src.host {
		return errors.New("bad source")
	}
	body := src.stream()
	defer body.Close()
	return agent.ReadData(body, req.To, func(c agent.Copied) {
		progress(agent.Step{Label: "data", Outcome: verbs.Outcome{Status: verbs.Done, Detail: c.Detail()}})
	})
}

func (m *dataMachine) SendData(_ context.Context, _ string, folders, to []string, progress func(agent.Step)) error {
	m.asked = append(m.asked, "receive from here")
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(agent.WriteData(pw, folders)) }()
	defer pr.Close()
	return agent.ReadData(pr, to, func(c agent.Copied) {
		progress(agent.Step{Label: "data", Outcome: verbs.Outcome{Status: verbs.Done, Detail: c.Detail()}})
	})
}

func (m *dataMachine) DiskOf(_ context.Context, folder string) (*agent.DiskUse, error) {
	if m.free == 0 {
		return nil, nil
	}
	return &agent.DiskUse{Path: folder, Free: m.free}, nil
}

func useMachines(t *testing.T, ms ...*dataMachine) {
	t.Helper()
	all := map[string]*dataMachine{}
	for _, m := range ms {
		all[m.host], m.others = m, all
	}
	old := agentForData
	t.Cleanup(func() { agentForData = old })
	agentForData = func(_ config.Config, host string) (dataAgent, error) {
		if m := all[host]; m != nil {
			return m, nil
		}
		return nil, errors.New(host + " isn't paired")
	}
}

func dataFolder(t *testing.T, name string) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "hemb", name)
	if err := os.MkdirAll(filepath.Join(d, "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "db", "library.db"), []byte(strings.Repeat("row\n", 1000)), 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

func steps(out []StepResult) string {
	var b strings.Builder
	for _, s := range out {
		b.WriteString(string(s.Outcome.Status) + " " + s.Label + ": " + s.Outcome.Detail + "\n")
	}
	return b.String()
}

func TestCopyByAgentsEveryWay(t *testing.T) {
	cfg, _ := moveHome(t)
	nas, r730 := &dataMachine{host: "nas.lan"}, &dataMachine{host: "r730.lan"}
	useMachines(t, nas, r730)
	for _, tc := range []struct {
		name, from, to string
		asked          *dataMachine
		want           []string
	}{
		{"machine to machine", "nas.lan", "r730.lan", r730, []string{"receive from nas.lan:8781"}},
		{"from here", "", "r730.lan", r730, []string{"receive from here"}},
		{"to here", "nas.lan", "", nas, []string{"offer", "fetch"}},
	} {
		nas.asked, r730.asked = nil, nil
		src := dataFolder(t, "immich")
		dst := filepath.Join(t.TempDir(), "tank", "hemb", "immich")
		var out []StepResult
		err := CopyByAgents(context.Background(), cfg, "immich", tc.from, tc.to, []DataMove{{From: src, To: dst}}, func(s StepResult) { out = append(out, s) })
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if b, _ := os.ReadFile(filepath.Join(dst, "db", "library.db")); len(b) != 4000 {
			t.Errorf("%s: copy has %d bytes", tc.name, len(b))
		}
		if _, err := os.Stat(filepath.Join(src, "db", "library.db")); err != nil {
			t.Errorf("%s: the old machine keeps its data: %v", tc.name, err)
		}
		got := tc.asked.asked
		if tc.from != "" && tc.to != "" {
			got = got[len(got)-1:]
		}
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("%s: asked %v", tc.name, tc.asked.asked)
		}
		if s := steps(out); !strings.Contains(s, "copying 1 files") || !strings.Contains(s, "1 files, 3.9 KB, checked") {
			t.Errorf("%s: steps\n%s", tc.name, s)
		}
	}
}

func TestCopyByAgentsChecksRoomFirst(t *testing.T) {
	cfg, _ := moveHome(t)
	nas, r730 := &dataMachine{host: "nas.lan"}, &dataMachine{host: "r730.lan", free: 100 << 20}
	useMachines(t, nas, r730)
	src := dataFolder(t, "immich")
	dst := filepath.Join(t.TempDir(), "tank", "hemb", "immich")
	big, err := os.Create(filepath.Join(src, "upload.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if err := big.Truncate(200 << 20); err != nil { // sparse: big on paper, nothing on disk
		t.Fatal(err)
	}
	big.Close()
	err = CopyByAgents(context.Background(), cfg, "immich", "nas.lan", "r730.lan", []DataMove{{From: src, To: dst}}, func(StepResult) {})
	if err == nil || !strings.Contains(err.Error(), "make room there first") {
		t.Errorf("err %v", err)
	}
	for _, a := range r730.asked {
		if strings.HasPrefix(a, "receive") {
			t.Error("asked to receive data it has no room for")
		}
	}

	// the same check on this machine's own drive
	old := localDisk
	t.Cleanup(func() { localDisk = old })
	localDisk = func(string) (uint64, bool) { return 1 << 20, true }
	err = CopyByAgents(context.Background(), cfg, "immich", "nas.lan", "", []DataMove{{From: src, To: dst}}, func(StepResult) {})
	if err == nil || !strings.Contains(err.Error(), "this machine has 1.0 MB free") {
		t.Errorf("here: %v", err)
	}
}

func TestCopyByAgentsWithNothingWritten(t *testing.T) {
	cfg, _ := moveHome(t)
	useMachines(t, &dataMachine{host: "nas.lan"}, &dataMachine{host: "r730.lan"})
	var out []StepResult
	never := filepath.Join(t.TempDir(), "hemb", "immich")
	if err := CopyByAgents(context.Background(), cfg, "immich", "nas.lan", "r730.lan", []DataMove{{From: never, To: never}}, func(s StepResult) { out = append(out, s) }); err != nil {
		t.Fatal(err)
	}
	if s := steps(out); !strings.Contains(s, "nothing to copy") {
		t.Errorf("steps %s", s)
	}
}

// A copy cut off midway: apply leaves the app alone, the same move picks the copy up, and then it's done.
func TestMoveCopyCutOffIsPickedUpAgain(t *testing.T) {
	cfg, cat := moveHome(t)
	mp, err := PlanMove(cfg, cat, "jellyfin", "r730.lan")
	if err != nil {
		t.Fatal(err)
	}
	old := CopyData
	t.Cleanup(func() { CopyData = old })
	CopyData = func(context.Context, config.Config, string, string, string, []DataMove, func(StepResult)) error {
		return errors.New("the agent at r730.lan:8781: connection reset by peer")
	}
	r := verbs.New(nil, t.TempDir(), false)
	r.Exec = func(context.Context, string, ...string) ([]byte, error) { return nil, nil }
	if _, _, err := Move(context.Background(), cfg, cat, r, mp, nil); err == nil || !strings.Contains(err.Error(), "run the same move again") {
		t.Fatalf("err %v", err)
	}
	cfg, err = config.Load(cfg.Path())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := PendingMove(cfg, "jellyfin"); !ok {
		t.Fatal("no note for the copy that didn't finish")
	}

	// apply doesn't start it empty on the R730
	oldInst := agentInstaller
	t.Cleanup(func() { agentInstaller = oldInst })
	agentInstaller = func(config.Config, string) (interface {
		Install(context.Context, agent.InstallRequest, func(agent.Step)) (map[string]string, error)
	}, error) {
		t.Error("jellyfin was installed on the R730 before its data got there")
		return nil, errors.New("no")
	}
	cfg.Components = cfg.Components[1:2] // jellyfin only
	if cfg.Components[0].ID != "jellyfin" {
		t.Fatalf("components %+v", cfg.Components)
	}
	waits := false
	for _, s := range Apply(context.Background(), engine.Build(cfg, cat, sysinfo.Info{}), r, nil) {
		waits = waits || (s.Component == "jellyfin" && s.Outcome.Status == verbs.Manual && strings.Contains(s.Outcome.Text, "hemb move jellyfin --to r730.lan"))
	}
	if !waits {
		t.Error("apply doesn't say the move has to finish first")
	}

	// the same command picks it up: no second take-down, just the copy
	cfg, _ = config.Load(cfg.Path())
	again, err := PlanMove(cfg, cat, "jellyfin", "R730.lan")
	if err != nil || !again.Resume || again.From != "" || len(again.Folders) != len(mp.Folders) {
		t.Fatalf("resume plan %+v %v", again, err)
	}
	copies := 0
	CopyData = func(_ context.Context, _ config.Config, id, from, to string, _ []DataMove, _ func(StepResult)) error {
		copies++
		if id != "jellyfin" || from != "" || to != "r730.lan" {
			t.Errorf("copy %s %q -> %q", id, from, to)
		}
		return nil
	}
	r.Exec = func(_ context.Context, name string, args ...string) ([]byte, error) {
		t.Errorf("picking the copy up ran %s %v", name, args)
		return nil, nil
	}
	_, ready, err := Move(context.Background(), cfg, cat, r, again, nil)
	if err != nil || !ready || copies != 1 {
		t.Fatalf("ready=%v err=%v copies=%d", ready, err, copies)
	}
	if _, ok := PendingMove(cfg, "jellyfin"); ok {
		t.Error("the note stays after the copy finished")
	}
	if _, err := PlanMove(cfg, cat, "jellyfin", "r730.lan"); err == nil || !strings.Contains(err.Error(), "already runs on") {
		t.Errorf("after it's done: %v", err)
	}
}

// Moving it back instead of finishing: the note goes, since its data never left.
func TestMoveBackInsteadOfFinishingTheCopy(t *testing.T) {
	cfg, cat := moveHome(t)
	mp, _ := PlanMove(cfg, cat, "jellyfin", "r730.lan")
	old := CopyData
	t.Cleanup(func() { CopyData = old })
	CopyData = func(context.Context, config.Config, string, string, string, []DataMove, func(StepResult)) error {
		return errors.New("cut off")
	}
	r := verbs.New(nil, t.TempDir(), false)
	r.Exec = func(context.Context, string, ...string) ([]byte, error) { return nil, nil }
	_, _, _ = Move(context.Background(), cfg, cat, r, mp, nil)

	oldR := agentRemover
	t.Cleanup(func() { agentRemover = oldR })
	agentRemover = func(config.Config, string) (interface {
		Remove(context.Context, agent.RemoveRequest, func(agent.Step)) error
	}, error) {
		return notThere{}, nil
	}
	CopyData = func(context.Context, config.Config, string, string, string, []DataMove, func(StepResult)) error {
		t.Error("its data never left this machine: nothing to copy back")
		return nil
	}
	cfg, _ = config.Load(cfg.Path())
	back, err := PlanMove(cfg, cat, "jellyfin", "local")
	if err != nil || back.Resume {
		t.Fatalf("back %+v %v", back, err)
	}
	if _, ready, err := Move(context.Background(), cfg, cat, r, back, nil); err != nil || !ready {
		t.Fatalf("ready=%v err=%v", ready, err)
	}
	if _, ok := PendingMove(cfg, "jellyfin"); ok {
		t.Error("the note for the copy stays after moving back")
	}
}
