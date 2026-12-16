package sysinfo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeMachine writes the files Read looks at under a temp root, from what real machines show.
func fakeMachine(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, body := range files {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func cpuinfo(n int, model, flags string) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("processor\t: " + string(rune('0'+i)) + "\nvendor_id\t: GenuineIntel\nmodel name\t: " + model + "\nflags\t\t: " + flags + "\n\n")
	}
	return b.String()
}

const meminfo4G = "MemTotal:        4027848 kB\nMemFree:          212340 kB\nMemAvailable:    2871520 kB\nSwapTotal:       2097148 kB\n"

// Flags as each machine's /proc/cpuinfo lists them (trimmed to the ones that matter plus a few others).
const (
	// Dell Latitude D830, Core 2 Duo T7250 (isaac's pve1): SSSE3 but no SSE4.2 or POPCNT.
	core2Flags = "fpu vme de pse tsc msr pae mce cx8 apic sep mtrr pge mca cmov pat pse36 clflush dts acpi mmx fxsr sse sse2 ss ht tm pbe nx lm constant_tsc pni monitor ds_cpl vmx est tm2 ssse3 cx16 xtpr lahf_lm"
	// QEMU's default kvm64 CPU (a Proxmox VM on pve1 must use it): not even SSSE3.
	kvm64Flags = "fpu de pse tsc msr pae mce cx8 apic sep mtrr pge mca cmov pat pse36 clflush mmx fxsr sse sse2 ht syscall nx lm constant_tsc nopl xtopology cpuid pni cx16 x2apic hypervisor lahf_lm"
	// Celeron N5050 (pve2): x86-64-v2.
	n5050Flags = "fpu vme de pse tsc msr pae mce cx8 apic sep mtrr pge mca cmov pat pse36 clflush mmx fxsr sse sse2 ss ht nx lm pni pclmulqdq ssse3 cx16 sse4_1 sse4_2 movbe popcnt aes xsave rdrand lahf_lm"
)

func TestReadRealMachines(t *testing.T) {
	for _, tc := range []struct {
		name         string
		files        map[string]string
		model        string
		cores, ramMB int
		swapMB       int
		v2           bool
		laptop, apt  bool
		os           string
		kernel       string
	}{
		{
			name: "Core 2 laptop running Proxmox",
			files: map[string]string{
				"proc/cpuinfo":                     cpuinfo(2, "Intel(R) Core(TM)2 Duo CPU     T7250  @ 2.00GHz", core2Flags),
				"proc/meminfo":                     meminfo4G,
				"proc/sys/kernel/osrelease":        "6.8.12-4-pve\n",
				"etc/os-release":                   "PRETTY_NAME=\"Debian GNU/Linux 12 (bookworm)\"\nNAME=\"Debian GNU/Linux\"\n",
				"sys/class/power_supply/AC/type":   "Mains\n",
				"sys/class/power_supply/BAT0/type": "Battery\n",
				"usr/bin/apt-get":                  "",
			},
			model: "Intel(R) Core(TM)2 Duo CPU     T7250  @ 2.00GHz", cores: 2, ramMB: 3933, swapMB: 2047,
			v2: false, laptop: true, apt: true, os: "Debian GNU/Linux 12 (bookworm)", kernel: "6.8.12-4-pve",
		},
		{
			name: "kvm64 guest",
			files: map[string]string{
				"proc/cpuinfo":    cpuinfo(1, "Common KVM processor", kvm64Flags),
				"proc/meminfo":    "MemTotal:         524288 kB\nSwapTotal:             0 kB\n",
				"etc/os-release":  "PRETTY_NAME=\"Ubuntu 24.04.1 LTS\"\n",
				"usr/bin/apt-get": "",
			},
			model: "Common KVM processor", cores: 1, ramMB: 512, v2: false, apt: true, os: "Ubuntu 24.04.1 LTS",
		},
		{
			name: "Celeron mini PC",
			files: map[string]string{
				"proc/cpuinfo":   cpuinfo(2, "Intel(R) Celeron(R) N5050 @ 1.10GHz", n5050Flags),
				"proc/meminfo":   meminfo4G,
				"etc/os-release": "PRETTY_NAME=Fedora Linux 41\n", // unquoted, and no apt
			},
			model: "Intel(R) Celeron(R) N5050 @ 1.10GHz", cores: 2, ramMB: 3933, swapMB: 2047, v2: true, os: "Fedora Linux 41",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := readFrom(fakeMachine(t, tc.files))
			i.Arch = "amd64"
			if i.CPUModel != tc.model || i.Cores != tc.cores || i.RAMMB != tc.ramMB || i.SwapMB != tc.swapMB {
				t.Errorf("cpu %q x%d, %d MB RAM, %d MB swap; want %q x%d, %d, %d", i.CPUModel, i.Cores, i.RAMMB, i.SwapMB, tc.model, tc.cores, tc.ramMB, tc.swapMB)
			}
			if i.X86V2() != tc.v2 {
				t.Errorf("x86-64-v2 = %v, want %v (flags %d)", i.X86V2(), tc.v2, len(i.Flags))
			}
			if i.Laptop != tc.laptop || i.Debian != tc.apt {
				t.Errorf("laptop %v apt %v, want %v %v", i.Laptop, i.Debian, tc.laptop, tc.apt)
			}
			if i.OS != tc.os || i.Kernel != tc.kernel {
				t.Errorf("os %q kernel %q", i.OS, i.Kernel)
			}
			if !i.Probed {
				t.Error("a read machine is Probed")
			}
		})
	}
}

func TestReadRaspberryPi(t *testing.T) {
	// ARM lists "Features" and no "model name"; the board name is in "Model" at the end.
	root := fakeMachine(t, map[string]string{
		"proc/cpuinfo": "processor\t: 0\nBogoMIPS\t: 108.00\nFeatures\t: fp asimd evtstrm crc32 cpuid\nCPU implementer\t: 0x41\n\n" +
			"processor\t: 1\nBogoMIPS\t: 108.00\nFeatures\t: fp asimd evtstrm crc32 cpuid\n\n" +
			"processor\t: 2\nFeatures\t: fp asimd\n\nprocessor\t: 3\nFeatures\t: fp asimd\n\n" +
			"Hardware\t: BCM2835\nModel\t\t: Raspberry Pi 4 Model B Rev 1.4\n",
		"proc/meminfo": "MemTotal:        7999840 kB\nSwapTotal:        102396 kB\n",
	})
	i := readFrom(root)
	i.Arch = "arm64"
	if i.CPUModel != "Raspberry Pi 4 Model B Rev 1.4" || i.Cores != 4 || !i.Flags["asimd"] || !i.X86V2() {
		t.Errorf("%+v", i)
	}
}

func TestReadEmptyMachine(t *testing.T) {
	// a machine (or container) that hides /proc: nothing is made up
	i := readFrom(t.TempDir())
	if i.Cores != 0 || i.RAMMB != 0 || i.CPUModel != "" || i.Laptop || i.Debian || i.Kernel != "" {
		t.Errorf("%+v", i)
	}
	if i.OS == "" {
		t.Error("without os-release the OS falls back to the Go OS name")
	}
}

func TestReadDocker(t *testing.T) {
	type call struct {
		out string
		err error
	}
	fake := func(t *testing.T, installed bool, answers map[string]call) {
		t.Helper()
		oldLook, oldCmd := lookDocker, dockerCmd
		t.Cleanup(func() { lookDocker, dockerCmd = oldLook, oldCmd })
		lookDocker = func() (string, error) {
			if !installed {
				return "", errors.New("not found")
			}
			return "/usr/bin/docker", nil
		}
		dockerCmd = func(_ context.Context, args ...string) ([]byte, error) {
			c, ok := answers[args[0]]
			if !ok {
				return nil, errors.New("unexpected docker " + strings.Join(args, " "))
			}
			return []byte(c.out), c.err
		}
	}
	exit1 := errors.New("exit status 1")

	t.Run("not installed", func(t *testing.T) {
		fake(t, false, nil)
		if d := ReadDocker(context.Background()); d.Installed || d.Reachable {
			t.Errorf("%+v", d)
		}
	})
	t.Run("daemon down", func(t *testing.T) {
		fake(t, true, map[string]call{
			"compose": {out: "v2.29.7\n"},
			"info":    {out: "Client: Docker Engine\n Version: 27.3.1\n\nCannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?\n", err: exit1},
		})
		d := ReadDocker(context.Background())
		if !d.Installed || d.Reachable || d.Compose != "2.29.7" || !strings.HasPrefix(d.Problem, "Cannot connect to the Docker daemon") {
			t.Errorf("%+v", d)
		}
	})
	t.Run("rootless without compose", func(t *testing.T) {
		fake(t, true, map[string]call{
			"compose": {out: "docker: 'compose' is not a docker command.", err: exit1},
			"info":    {out: `27.3.1|["name=seccomp,profile=builtin","name=rootless","name=cgroupns"]`},
		})
		d := ReadDocker(context.Background())
		if !d.Reachable || d.Version != "27.3.1" || !d.Rootless || d.Compose != "" {
			t.Errorf("%+v", d)
		}
	})
	t.Run("ready", func(t *testing.T) {
		fake(t, true, map[string]call{
			"compose": {out: "2.29.7"},
			"info":    {out: `27.3.1|["name=apparmor","name=seccomp,profile=builtin"]`},
		})
		d := ReadDocker(context.Background())
		if !d.Reachable || d.Rootless || d.Compose != "2.29.7" || d.Problem != "" {
			t.Errorf("%+v", d)
		}
	})
}

func TestExistingParentAndFreeSpace(t *testing.T) {
	dir := t.TempDir()
	if got := ExistingParent(filepath.Join(dir, "not", "made", "yet")); got != dir {
		t.Errorf("ExistingParent = %q, want %q", got, dir)
	}
	if got := ExistingParent(dir); got != dir {
		t.Errorf("an existing folder is its own parent: %q", got)
	}
	if FreeGB(filepath.Join(dir, "media")) < 0 && FreeGB("/") >= 0 {
		t.Error("free space of a folder not made yet should be its parent's")
	}
}
