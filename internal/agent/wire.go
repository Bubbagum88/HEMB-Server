package agent

import (
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/live"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
	"github.com/Bubbagum88/hemb-server/internal/verbs"
)

// Facts is what the agent reads from its machine.
type Facts struct {
	Version string         `json:"version"`
	Sys     sysinfo.Info   `json:"sys"`
	Docker  sysinfo.Docker `json:"docker"`
	// Disk is the drive holding the folder asked for with /v1/facts?disk=<folder> (the media folder there),
	// so HEMB's dashboard can show the media drive when it is on another machine. Older agents leave it out.
	Disk *DiskUse `json:"disk,omitempty"`
}

// DiskUse is the size and free space of the filesystem holding Path, in bytes.
type DiskUse struct {
	Path string `json:"path"`
	Size uint64 `json:"size"`
	Free uint64 `json:"free"`
	// SystemDisk: the folder is on the same filesystem as / (no separate drive or share is mounted there), so
	// the numbers are the machine's own system disk.
	SystemDisk bool `json:"system_disk,omitempty"`
}

// GPU sums up the graphics apps there can use, in the gpu option's values.
func (f Facts) GPU() string {
	g := f.Sys.Graphics
	switch {
	case g.NVIDIA && g.NVIDIAToolkit:
		return "nvidia"
	case len(g.RenderNodes) > 0:
		return "intel-amd"
	}
	return "none"
}

// Arch in the names catalog requires.arch uses.
func (f Facts) Arch() string {
	if f.Sys.Arch == "arm" {
		return "arm"
	}
	return f.Sys.Arch
}

// Fill writes what the agent read into a machine entry, keeping what the family wrote that it can't read.
func (f Facts) Fill(m *config.Machine) {
	if m.Platform == "" {
		m.Platform = "linux"
	}
	m.Arch, m.Cores, m.RAMMB, m.GPU = f.Arch(), f.Sys.Cores, f.Sys.RAMMB, f.GPU()
}

type pairRequest struct {
	Nonce      string `json:"nonce"`
	Proof      string `json:"proof"`
	Controller string `json:"controller"` // the controller's name, for the agent's list of who may use it
}

type pairResponse struct {
	Token string `json:"token"`
	Proof string `json:"proof"`
	Facts Facts  `json:"facts"`
}

// InstallRequest asks the agent to install one app on its machine with HEMB's own install steps.
type InstallRequest struct {
	Version string `json:"version"`
	// Config is the home as that machine sees it: the app with install set and no host, the other apps by
	// address, and that machine's folders and media user.
	Config config.Config `json:"config"`
	ID     string        `json:"id"`
	// Secrets are the app's secret options (option name to value), made or chosen on the controller.
	Secrets map[string]string `json:"secrets,omitempty"`
	// ShareLogins are the SMB logins for that machine's shares (the share's secret name to username and password).
	ShareLogins map[string]map[string]string `json:"share_logins,omitempty"`
	DryRun      bool                         `json:"dry_run,omitempty"`
	// Job names the install, so it can be asked for again after the connection drops (jobs.go; Client sets it).
	// History is the controller's job it is part of, for the history on both machines.
	Job     string `json:"job,omitempty"`
	History string `json:"history,omitempty"`
}

// Step is one install step's result, as hemb apply shows it.
type Step struct {
	Component string        `json:"component"`
	Label     string        `json:"label"`
	Outcome   verbs.Outcome `json:"outcome"`
}

// installLine is one line of the install answer (newline-delimited JSON): a step as it finishes, then the end.
type installLine struct {
	Step  *Step             `json:"step,omitempty"`
	Done  bool              `json:"done,omitempty"`
	Saved map[string]string `json:"saved,omitempty"` // the app's secrets afterwards (a key the program made)
	Error string            `json:"error,omitempty"`
	// Live is what the running step is doing (a line a command printed, how far a download is). Beat is sent every
	// few seconds whatever happens, so the controller can tell a slow step from a machine that's gone. A controller
	// older than these skips the lines.
	Live *live.Event `json:"live,omitempty"`
	Beat bool        `json:"beat,omitempty"`
	// From, on the first line, is how many steps are left out because the controller heard them already. It's less
	// than what the controller asked for when the agent was restarted and had to begin again.
	From *int `json:"from,omitempty"`
}

// NotInstalledHere is the agent's answer to a removal of an app it doesn't have (never installed there, or removed
// already): nothing to do, which is success.
const NotInstalledHere = "not installed on this machine (removed already)"

// RemoveRequest asks the agent to take one app it installed off its machine (hemb remove for an app there): its
// remove steps, then its containers and network. Its data, secrets and compose folder stay, as on any machine.
type RemoveRequest struct {
	Version string `json:"version"`
	ID      string `json:"id"`
	DryRun  bool   `json:"dry_run,omitempty"`
	Job     string `json:"job,omitempty"` // as in InstallRequest
	History string `json:"history,omitempty"`
}

type stopRequest struct {
	Job string `json:"job"`
}
