package ops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

func shareRig(t *testing.T, helpers ...string) (config.Config, *verbs.Runner, *[]string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("shares are set up on Linux")
	}
	oldDir, oldLook := unitDir, lookPath
	t.Cleanup(func() { unitDir, lookPath = oldDir, oldLook })
	unitDir = t.TempDir()
	lookPath = func(name string) (string, error) {
		for _, h := range helpers {
			if h == name {
				return "/sbin/" + name, nil
			}
		}
		return "", errors.New("not found")
	}
	root := t.TempDir()
	cfg := config.Default().WithPath(filepath.Join(root, "hemb.json"))
	cfg.Shares = []config.Share{
		{Source: "nas.lan:/volume1/media", At: filepath.Join(root, "mnt", "media")},
		{Source: "//nas.lan/photos", At: filepath.Join(root, "mnt", "photos"), ReadOnly: true},
	}
	var ran []string
	r := verbs.New(nil, t.TempDir(), false)
	r.Exec = func(_ context.Context, name string, args ...string) ([]byte, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		return nil, nil
	}
	return cfg, r, &ran
}

func TestApplyShares(t *testing.T) {
	cfg, r, ran := shareRig(t, "mount.nfs", "mount.cifs")
	var steps []StepResult
	emit := func(s StepResult) { steps = append(steps, s) }

	// the SMB share has no login yet: it waits, the NFS one is mounted
	if applyShares(context.Background(), cfg, r, emit) {
		t.Fatal("a share without its login isn't ready")
	}
	if len(steps) != 2 || steps[0].Outcome.Status != verbs.Manual || !strings.Contains(steps[0].Outcome.Text, "hemb share login") || steps[1].Outcome.Status != verbs.Done {
		t.Fatalf("steps %+v", steps)
	}
	nfs := cfg.Shares[0]
	unit, err := os.ReadFile(filepath.Join(unitDir, mountUnit(nfs.At)))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"What=nas.lan:/volume1/media", "Where=" + nfs.At, "Type=nfs", "Options=_netdev,nofail,rw", "WantedBy=remote-fs.target"} {
		if !strings.Contains(string(unit), want) {
			t.Errorf("unit has no %q:\n%s", want, unit)
		}
	}
	drop, _ := os.ReadFile(filepath.Join(unitDir, "docker.service.d", "hemb-shares.conf"))
	if !strings.Contains(string(drop), "RequiresMountsFor=") || !strings.Contains(string(drop), nfs.At) {
		t.Errorf("drop-in: %s", drop)
	}
	if strings.Join(*ran, "\n") != "systemctl daemon-reload\nsystemctl enable --now "+mountUnit(nfs.At) {
		t.Errorf("ran %q", *ran)
	}

	// with the login saved, both mount; the login is a 0600 file the unit points at, never in the unit itself
	if err := cfg.SetSecret(cfg.Shares[1].SecretName(), "username", "family"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetSecret(cfg.Shares[1].SecretName(), "password", "pa55"); err != nil {
		t.Fatal(err)
	}
	*ran, steps = nil, nil
	if !applyShares(context.Background(), cfg, r, emit) {
		t.Fatalf("not ready: %+v", steps)
	}
	smb := cfg.Shares[1]
	unit, _ = os.ReadFile(filepath.Join(unitDir, mountUnit(smb.At)))
	cred := cfg.SecretPath(smb.SecretName(), "cifs")
	for _, want := range []string{"Type=cifs", "uid=1000,gid=1000", "credentials=" + cred, ",ro"} {
		if !strings.Contains(string(unit), want) {
			t.Errorf("smb unit has no %q:\n%s", want, unit)
		}
	}
	if strings.Contains(string(unit), "pa55") {
		t.Error("the password must not be in the unit")
	}
	if st, err := os.Stat(cred); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("login file: %v", err)
	}

	// nothing changed: no daemon-reload, the mounts are just started (enable --now is a no-op when they are up)
	*ran = nil
	applyShares(context.Background(), cfg, r, emit)
	for _, c := range *ran {
		if strings.Contains(c, "daemon-reload") {
			t.Errorf("reloaded systemd without a change: %q", *ran)
		}
	}
}

func TestSharesWaitForTheMountHelper(t *testing.T) {
	cfg, r, ran := shareRig(t) // neither mount.nfs nor mount.cifs
	cfg.Shares = cfg.Shares[:1]
	var steps []StepResult
	if applyShares(context.Background(), cfg, r, func(s StepResult) { steps = append(steps, s) }) {
		t.Fatal("no mount.nfs: not ready")
	}
	if len(steps) != 1 || !strings.Contains(steps[0].Outcome.Text, "apt install nfs-common") || len(*ran) != 0 {
		t.Errorf("steps %+v ran %q", steps, *ran)
	}
	r.DryRun = true
	lookPath = func(string) (string, error) { return "/sbin/mount.nfs", nil }
	steps = nil
	applyShares(context.Background(), cfg, r, func(s StepResult) { steps = append(steps, s) })
	if len(steps) != 1 || steps[0].Outcome.Status != verbs.Planned {
		t.Errorf("dry run: %+v", steps)
	}
	if _, err := os.Stat(filepath.Join(unitDir, mountUnit(cfg.Shares[0].At))); err == nil {
		t.Error("a dry run writes nothing")
	}
}

func TestSharesGoToTheirMachine(t *testing.T) {
	cfg := pairedHome(t)
	m := cfg.Machines["nas.lan"]
	m.Shares = []config.Share{{Source: "//store/media", At: "/mnt/media"}}
	cfg.Machines["nas.lan"] = m
	if err := cfg.SetSecret(config.ShareSecretName("nas.lan", m.Shares[0]), "username", "u"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetSecret(config.ShareSecretName("nas.lan", m.Shares[0]), "password", "p"); err != nil {
		t.Fatal(err)
	}
	sub := SubConfig(cfg, "nas.lan", "immich")
	if len(sub.Shares) != 1 || sub.Shares[0].At != "/mnt/media" {
		t.Errorf("shares %+v", sub.Shares)
	}
	got := shareLogins(cfg, "nas.lan")
	if got["share-mnt-media"]["username"] != "u" || got["share-mnt-media"]["password"] != "p" {
		t.Errorf("logins %v", got)
	}
	if e := shareEntries(sub); len(e) != 1 || e[0].typ != "cifs" || !e[0].opts["nofail"] {
		t.Errorf("hemb check sees it like an fstab line: %+v", e)
	}
}

func TestAppsWaitForTheShares(t *testing.T) {
	cfg, r, _ := shareRig(t) // no mount helpers: the shares can't be mounted
	cfg.Components = []config.Instance{{ID: "jellyfin", Install: true}}
	cat := mustCat(t)
	p := engine.Build(cfg, cat, sysinfo.Info{})
	waited := false
	for _, s := range Apply(context.Background(), p, r, nil) {
		if s.Component == "jellyfin" && s.Label == "install" && strings.Contains(s.Outcome.Detail, "waits for the shares") {
			waited = true
		}
		if s.Component == "jellyfin" && strings.HasPrefix(s.Label, "install step") {
			t.Errorf("jellyfin ran %s with its share missing", s.Label)
		}
	}
	if !waited {
		t.Error("jellyfin should wait for the shares")
	}
}

func mustCat(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	return cat
}
