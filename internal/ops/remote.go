package ops

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/agent"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// Version is this HEMB's version, sent to agents (they refuse a different one). Set by the hemb command.
var Version = "dev"

// agentInstaller reaches a paired machine's agent (tests replace it).
var agentInstaller = func(cfg config.Config, host string) (interface {
	Install(ctx context.Context, req agent.InstallRequest, progress func(agent.Step)) (map[string]string, error)
}, error) {
	return agent.For(cfg, host)
}

// agentRemover reaches a paired machine's agent to remove an app there (tests replace it).
var agentRemover = func(cfg config.Config, host string) (interface {
	Remove(ctx context.Context, req agent.RemoveRequest, progress func(agent.Step)) error
}, error) {
	return agent.For(cfg, host)
}

// removeRemote has the agent of the machine an app was installed on take it off there: its remove steps, then its
// containers and network. A machine that doesn't answer stops the removal, so nothing here changes either.
func removeRemote(ctx context.Context, cfg config.Config, inst config.Instance, dry bool, emit func(StepResult)) error {
	m, _ := cfg.MachineFor(inst.Host)
	where := "on " + m.Label(inst.Host)
	c, err := agentRemover(cfg, inst.Host)
	if err != nil {
		emit(StepResult{inst.ID, where, verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}})
		return fmt.Errorf("couldn't reach %s's agent; nothing was changed: %w", m.Label(inst.Host), err)
	}
	err = c.Remove(onMachine(ctx, where), agent.RemoveRequest{Version: Version, ID: inst.ID, DryRun: dry, History: events.From(ctx).Job}, func(st agent.Step) {
		emit(StepResult{st.Component, where + ": " + st.Label, st.Outcome})
	})
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		emit(StepResult{inst.ID, where, stoppedThere(err)})
		return fmt.Errorf("stopped: %s is still in this home; remove it again to finish", inst.ID)
	case unreachable(err):
		o := waitsFor(m, inst.Host, err.Error())
		o.Text = strings.Replace(o.Text, "its apps wait", inst.ID+" can't be removed now", 1)
		emit(StepResult{inst.ID, where, o})
		return fmt.Errorf("%s doesn't answer, so %s stays as it is; remove it again once that machine is back", m.Label(inst.Host), inst.ID)
	}
	emit(StepResult{inst.ID, where, verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}})
	return fmt.Errorf("couldn't remove %s on %s; it stays in this home: %w", inst.ID, m.Label(inst.Host), err)
}

// installRemote installs an app on another machine through that machine's agent. The agent runs the same install
// steps there; the app's secrets are made here first (this config stays the one place they live) and any key the
// program makes during setup comes back to be kept here too, so the links HEMB makes from this machine can use it.
func installRemote(ctx context.Context, p *engine.Plan, r *verbs.Runner, n *engine.Node, emit func(StepResult), down map[string]string) {
	host := n.Instance.Host
	m, _ := p.Cfg.MachineFor(host)
	where := "on " + m.Label(host)
	if why, ok := down[strings.ToLower(host)]; ok { // found off earlier in this apply: don't wait for it again
		emit(StepResult{n.Component.ID, where, waitsFor(m, host, why)})
		return
	}
	if !r.DryRun {
		for _, msg := range ensureSecrets(p.Cfg, n.Component) {
			emit(StepResult{n.Component.ID, "secret", verbs.Outcome{Status: verbs.Done, Detail: msg}})
		}
	}
	c, err := agentInstaller(p.Cfg, host)
	if err != nil {
		emit(StepResult{n.Component.ID, where, verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}})
		return
	}
	req := agent.InstallRequest{Version: Version, Config: SubConfig(p.Cfg, host, n.Instance.ID), ID: n.Instance.ID,
		Secrets: secretsOf(p.Cfg, n.Component), ShareLogins: shareLogins(p.Cfg, host), DryRun: r.DryRun, History: events.From(ctx).Job}
	saved, err := c.Install(onMachine(ctx, where), req, func(st agent.Step) {
		emit(StepResult{st.Component, where + ": " + st.Label, st.Outcome})
	})
	if err != nil && ctx.Err() != nil {
		emit(StepResult{n.Component.ID, where, stoppedThere(err)})
		return
	}
	if err != nil && unreachable(err) && !r.DryRun {
		down[strings.ToLower(host)] = err.Error()
		emit(StepResult{n.Component.ID, where, waitsFor(m, host, err.Error())})
		return
	}
	if err != nil {
		emit(StepResult{n.Component.ID, where, verbs.Outcome{Status: verbs.Failed, Detail: err.Error()}})
		return
	}
	for opt, v := range saved {
		if old, _ := p.Cfg.Secret(n.Component.ID, opt); v != "" && old != v && !r.DryRun {
			if err := p.Cfg.SetSecret(n.Component.ID, opt, v); err != nil {
				emit(StepResult{n.Component.ID, where, verbs.Outcome{Status: verbs.Failed, Detail: "couldn't keep " + opt + " here: " + err.Error()}})
			}
		}
	}
}

// stoppedThere is the step a Stop ended on another machine, saying so when that machine couldn't be told.
func stoppedThere(err error) verbs.Outcome {
	o := stopped
	if errors.Is(err, agent.ErrStopNotHeard) {
		o.Detail += ": " + err.Error()
	}
	return o
}

// onMachine names the machine on the live progress that comes back from its agent, as its steps' labels do.
func onMachine(ctx context.Context, where string) context.Context {
	return live.Map(ctx, func(e live.Event) live.Event {
		if e.Label != "" {
			e.Label = where + ": " + e.Label
		}
		if e.Doing != "" {
			e.Doing += " " + where
		}
		return e
	})
}

// shareLogins are the SMB logins kept here for a machine's shares, by the name the machine keeps them under.
func shareLogins(cfg config.Config, host string) map[string]map[string]string {
	m, _ := cfg.MachineFor(host)
	out := map[string]map[string]string{}
	for _, s := range m.Shares {
		if s.Type() != "smb" {
			continue
		}
		name := config.ShareSecretName(host, s)
		u, uok := cfg.Secret(name, "username")
		pw, pok := cfg.Secret(name, "password")
		if uok && pok {
			out[s.SecretName()] = map[string]string{"username": u, "password": pw}
		}
	}
	return out
}

// secretsOf is the app's secret options that are set here (option name to value).
func secretsOf(cfg config.Config, c catalog.Component) map[string]string {
	out := map[string]string{}
	for _, o := range c.Options {
		if o.Type != "secret" {
			continue
		}
		if v, ok := cfg.Secret(c.ID, o.Name); ok {
			out[o.Name] = v
		}
	}
	return out
}

// SubConfig is the home as a paired machine sees it, for installing id there: id with install set and no host,
// the apps this machine installs by this machine's address, and that machine's folders and media user when its
// machines entry gives them.
func SubConfig(cfg config.Config, host, id string) config.Config {
	sub := cfg
	m, _ := cfg.MachineFor(host)
	sub.ServerIP, sub.ServerName = host, host
	if m.Name != "" {
		sub.ServerName = m.Name
	}
	if m.DataDir != "" {
		sub.DataDir = m.DataDir
	}
	if m.MediaDir != "" {
		sub.MediaDir = m.MediaDir
		sub.DownloadsDir = filepath.ToSlash(filepath.Join(filepath.Dir(m.MediaDir), "downloads")) // beside the library, so moves stay instant
	}
	if m.PUID > 0 {
		sub.PUID = m.PUID
	}
	if m.PGID > 0 {
		sub.PGID = m.PGID
	}
	here := cfg.ServerIP
	if here == "" {
		here = cfg.ServerName
	}
	sub.Components = nil
	for _, in := range cfg.Components {
		switch {
		case in.ID == id || (in.Install && strings.EqualFold(in.Host, host)):
			in.Host, in.Install = "", true // installs there (this app now, the others already or later)
		case in.Local():
			in.Host, in.Install, in.Stack = here, false, "" // on this machine: reached by its address
		case strings.EqualFold(in.Host, host):
			in.Host, in.Stack = "local", "" // already on that machine, run by something else
		}
		sub.Components = append(sub.Components, in)
	}
	sub.Shares = m.Shares
	sub.Machines, sub.Voice = nil, nil
	sub.HA.TokenFile, sub.HA.ConfigDir, sub.HA.Packages = "", "", nil // Home Assistant is set up from this machine, not there
	return sub
}

// InstallOne runs one app's install steps on this machine: what hemb agent does when asked. It returns the app's
// secrets afterwards (a key the program made during setup included).
func InstallOne(ctx context.Context, p *engine.Plan, r *verbs.Runner, id string, progress func(StepResult)) (map[string]string, error) {
	var n *engine.Node
	for _, x := range p.Nodes {
		if x.Instance.ID == id && x.Instance.InstallsHere() {
			n = x
		}
	}
	if n == nil {
		return nil, fmt.Errorf("%s isn't marked to install on this machine", id)
	}
	if r.SaveSecret == nil {
		r.SaveSecret = p.Cfg.SetSecret
	}
	emit := func(sr StepResult) {
		if progress != nil {
			progress(sr)
		}
	}
	if !applyShares(ctx, p.Cfg, r, emit) {
		emit(StepResult{n.Component.ID, "install", sharesWait})
	} else {
		installNode(ctx, p, r, n, emit)
	}
	return secretsOf(p.Cfg, n.Component), nil
}

// unreachable: the machine didn't answer at all (off, no network, its agent not running), as opposed to an
// answer that refused or failed the install.
func unreachable(err error) bool {
	var op *net.OpError
	var ne net.Error
	return errors.As(err, &op) || (errors.As(err, &ne) && ne.Timeout())
}

// waitsFor is the step for an app whose machine is off: it waits, it hasn't failed. Running apply again (or the
// dashboard's Finish it) installs it once the machine is back.
func waitsFor(m config.Machine, host, why string) verbs.Outcome {
	text := m.Label(host) + " doesn't answer, so its apps wait. When it's back, run apply again (or press Finish it on the dashboard)."
	if m.PowerOn != "" {
		text = m.Label(host) + " doesn't answer, so its apps wait. To turn it on: " + m.PowerOn + ". Then run apply again."
	}
	return verbs.Outcome{Status: verbs.Manual, Detail: "waits: " + why, Text: text}
}
