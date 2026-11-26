package main

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
)

const machineUsage = `hemb machine                      what this machine is
hemb machine list                 every machine apps run on, what HEMB knows about it, and its apps
hemb machine set <host> key=value ...
    tell HEMB about another machine, by the host written in its components (docs/machines.md). Keys:
    name, power_on, platform (` + "linux, haos, proxmox, truenas, unraid, synology, omv, windows, macos" + `),
    arch (amd64, arm64, arm), cores, ram_mb, gpu (none, intel-amd, nvidia), data_dir, media_dir, puid, pgid,
    network (like 192.168.20.0/24). An empty value removes it: hemb machine set nas.lan network=`

// placeFacts is one line about a machine: read from this one, from the machines entry for the others.
func placeFacts(p *engine.Plan, pl engine.Place) string {
	var f []string
	if pl.Local && p.Sys.Probed {
		f = append(f, fmt.Sprintf("%s, %d cores, %d MB", p.Sys.Arch, p.Sys.Cores, p.Sys.RAMMB))
	} else if s := pl.Machine.Facts(); s != "" {
		f = append(f, s)
	}
	if pl.Network != "" && pl.Machine.Network == "" {
		f = append(f, "on "+pl.Network)
	}
	return strings.Join(f, ", ")
}

// cmdMachines is hemb machine with words after it.
func cmdMachines(path string, args []string) error {
	switch args[0] {
	case "list":
		return machineList(path)
	case "set":
		if len(args) < 3 {
			return errors.New("usage:\n" + machineUsage)
		}
		return machineSet(path, args[1], args[2:])
	case "help", "-h", "--help":
		fmt.Println(machineUsage)
		return nil
	}
	return errors.New("usage:\n" + machineUsage)
}

func machineList(path string) error {
	_, _, p, _, err := load(path)
	if err != nil {
		return err
	}
	for i, pl := range p.Places() {
		if i > 0 {
			fmt.Println()
		}
		fmt.Println(pl.Label())
		if f := placeFacts(p, pl); f != "" {
			fmt.Println("  " + f)
		} else if !pl.Local {
			fmt.Printf("  nothing known yet: hemb machine set %s platform=linux arch=amd64 ...\n", pl.Host)
		}
		if pl.Machine.PowerOn != "" {
			fmt.Println("  after a power cut: " + pl.Machine.PowerOn)
		}
		var apps []string
		for _, n := range pl.Nodes {
			apps = append(apps, n.Component.Name)
		}
		if len(apps) == 0 {
			apps = []string{"(none)"}
		}
		fmt.Println("  apps: " + strings.Join(apps, ", "))
	}
	used := map[string]bool{}
	for _, pl := range p.Places() {
		used[strings.ToLower(pl.Host)] = true
	}
	var extra []string
	for k := range p.Cfg.Machines {
		if !used[strings.ToLower(k)] {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	for _, k := range extra {
		m := p.Cfg.Machines[k]
		fmt.Printf("\n%s\n", m.Label(k))
		if f := m.Facts(); f != "" {
			fmt.Println("  " + f)
		}
		if m.MediaDir == "" {
			fmt.Println("  apps: (none): is a component's host spelled differently?")
		} else {
			fmt.Println("  apps: (none)")
		}
	}
	return nil
}

func machineSet(path, host string, pairs []string) error {
	cfg, err := config.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no config at %s yet: run hemb setup", path)
	} else if err != nil {
		return err
	}
	if host == "local" || host == cfg.ServerIP {
		return errors.New("HEMB reads this machine itself (hemb machine); machines entries are for the other ones")
	}
	key := host
	for k := range cfg.Machines {
		if strings.EqualFold(k, host) {
			key = k
		}
	}
	m := cfg.Machines[key]
	for _, kv := range pairs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return fmt.Errorf("%q: write key=value", kv)
		}
		if err := setMachineField(&m, k, v); err != nil {
			return err
		}
	}
	if cfg.Machines == nil {
		cfg.Machines = map[string]config.Machine{}
	}
	if m == (config.Machine{}) {
		delete(cfg.Machines, key)
	} else {
		cfg.Machines[key] = m
	}
	if err := cfg.Save(path); err != nil {
		return err
	}
	if f := m.Facts(); f != "" {
		fmt.Printf("%s: %s\n", m.Label(key), f)
	} else {
		fmt.Printf("%s saved\n", m.Label(key))
	}
	return nil
}

func setMachineField(m *config.Machine, k, v string) error {
	num := func(dst *int) error {
		if v == "" {
			*dst = 0
			return nil
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("%s must be a whole number", k)
		}
		*dst = n
		return nil
	}
	str := map[string]*string{
		"name": &m.Name, "power_on": &m.PowerOn, "platform": &m.Platform, "arch": &m.Arch, "gpu": &m.GPU,
		"data_dir": &m.DataDir, "media_dir": &m.MediaDir, "network": &m.Network,
	}
	if p, ok := str[k]; ok {
		*p = v
		return nil
	}
	switch k {
	case "cores":
		return num(&m.Cores)
	case "ram_mb":
		return num(&m.RAMMB)
	case "puid":
		return num(&m.PUID)
	case "pgid":
		return num(&m.PGID)
	}
	return fmt.Errorf("unknown key %q:\n%s", k, machineUsage)
}
