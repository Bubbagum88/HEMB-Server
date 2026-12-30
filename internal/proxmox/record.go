package proxmox

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
)

// A guest being made is recorded in HEMB's state folder before anything is asked of Proxmox, and updated as it
// goes, together with its one-time SSH key. If HEMB stops half way (a power cut, a crash, the page restarted),
// the next run finds the container it made, knows it is HEMB's, and finishes it with the same key, instead of
// stopping at "it exists but isn't paired". The record and the key go once the guest is paired and saved.

// Phases of making a guest.
const (
	PhaseCreating = "creating" // the ID is chosen and the create request may have been sent
	PhaseCreated  = "created"  // Proxmox made and started it
	PhasePaired   = "paired"   // its agent is paired and the config is saved
)

// GuestRecord is state/proxmox-guests/<name>.json.
type GuestRecord struct {
	Name    string    `json:"name"`
	Node    string    `json:"node"`
	ID      int       `json:"id"`
	Phase   string    `json:"phase"`
	KeyFile string    `json:"key_file"`
	Public  string    `json:"public_key"`
	Started time.Time `json:"started"`
	// VMs only: the ready-made disk uploaded to the node, and whether its SHA-256 was checked.
	Kind    string `json:"kind,omitempty"` // vm; empty for a container
	Image   string `json:"image,omitempty"`
	Checked bool   `json:"checked,omitempty"`
}

func recordPath(state, guest string) string {
	return filepath.Join(state, "proxmox-guests", guest+".json")
}

func keyPath(state, guest string) string { return filepath.Join(state, "proxmox-setup-"+guest+".key") }

// ReadRecord reads the record of a guest HEMB is making or made and didn't finish.
func ReadRecord(state, guest string) (GuestRecord, bool) {
	var r GuestRecord
	b, err := os.ReadFile(recordPath(state, guest))
	if err != nil || json.Unmarshal(b, &r) != nil || r.Name != guest {
		return GuestRecord{}, false
	}
	return r, true
}

func writeRecord(state string, r GuestRecord) error {
	if err := os.MkdirAll(filepath.Join(state, "proxmox-guests"), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(r, "", "  ")
	return atomicfile.Write(recordPath(state, r.Name), b, 0o600)
}

// forget removes a finished guest's record and its one-time key.
func forget(state, guest string) {
	_ = os.Remove(keyPath(state, guest))
	_ = os.Remove(recordPath(state, guest))
}

// hasKey: the record's one-time key is still on the disk, so HEMB can still sign in to the guest.
func (r GuestRecord) hasKey() bool {
	_, err := os.Stat(r.KeyFile)
	return r.KeyFile != "" && r.Public != "" && err == nil
}
