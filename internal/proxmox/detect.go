package proxmox

import (
	"os"
	"path/filepath"
	"strings"
)

// Detect says what HEMB itself runs on, as a hint for the wizard's first question (it never decides on its own):
// "host" on a Proxmox VE node, "lxc" in a Linux container, "qemu" in a QEMU/KVM virtual machine (what Proxmox makes),
// "" otherwise. root is "/" except in tests.
func Detect(root string) string {
	at := func(p string) string { return filepath.Join(root, p) }
	if st, err := os.Stat(at("etc/pve")); err == nil && st.IsDir() {
		return "host"
	}
	if _, err := os.Stat(at("usr/bin/pveversion")); err == nil {
		return "host"
	}
	if b, err := os.ReadFile(at("run/systemd/container")); err == nil && strings.TrimSpace(string(b)) == "lxc" {
		return "lxc"
	}
	if b, err := os.ReadFile(at("proc/1/environ")); err == nil && strings.Contains(string(b), "container=lxc") {
		return "lxc"
	}
	if b, err := os.ReadFile(at("sys/class/dmi/id/sys_vendor")); err == nil && strings.Contains(string(b), "QEMU") {
		return "qemu"
	}
	return ""
}
