package catalog

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Mount is one folder a component's containers use, read from its compose files.
type Mount struct {
	Host     string // as written in the compose file, {vars} and all
	ReadOnly bool
	When     string // set when only an option's overlay mounts it this way ("allow_uploads=true")
}

// Mounts lists the host folders a component's compose files mount: the base files' mounts (writable first), then
// any an option's overlay adds or makes writable, with that option named. The compose files are the one place
// mounts are written, so the resource table reads them rather than repeating them. Helper files (login scripts,
// /etc/localtime) are left out.
func (c Component) Mounts() []Mount {
	read := func(f string) []Mount {
		if !strings.HasSuffix(f, ".yaml") {
			return nil
		}
		b, err := c.File(f)
		if err != nil {
			return nil
		}
		return composeMounts(string(b))
	}
	base, seen := map[string]bool{}, map[string]bool{}
	var out []Mount
	for _, s := range c.Install {
		if seen[s.File] {
			continue
		}
		seen[s.File] = true
		for _, m := range read(s.File) {
			if rw, ok := base[m.Host]; ok {
				base[m.Host] = rw || !m.ReadOnly
				continue
			}
			base[m.Host] = !m.ReadOnly
			out = append(out, m)
		}
	}
	for i := range out {
		out[i].ReadOnly = !base[out[i].Host]
	}
	sort.SliceStable(out, func(i, j int) bool { return !out[i].ReadOnly && out[j].ReadOnly })
	for _, o := range c.Options {
		vals := make([]string, 0, len(o.Overlay))
		for v := range o.Overlay {
			vals = append(vals, v)
		}
		sort.Strings(vals)
		for _, v := range vals {
			for _, m := range read(o.Overlay[v]) {
				if rw, ok := base[m.Host]; ok && (rw || m.ReadOnly) {
					continue // the same as without the option
				}
				m.When = o.Name + "=" + v
				out = append(out, m)
			}
		}
	}
	return out
}

// composeMounts reads the short-form bind mounts ("host:container[:ro]") under each service's volumes: key,
// written as a block list or a flow list (volumes: ["a:/b"]). The catalog's compose files use two-space indents
// (go test ./internal/verbs checks them with docker compose).
func composeMounts(compose string) []Mount {
	var out []Mount
	add := func(item string) {
		item = strings.Trim(strings.TrimSpace(item), `"'`)
		parts := strings.Split(item, ":")
		host := parts[0]
		if len(parts) < 2 || !(strings.HasPrefix(host, "/") || strings.HasPrefix(host, "{")) || host == "/etc/localtime" {
			return // a named volume, a helper file beside the compose file, or the time zone
		}
		ro := len(parts) > 2 && strings.Contains(parts[len(parts)-1], "ro")
		out = append(out, Mount{Host: host, ReadOnly: ro})
	}
	inVolumes, indent := false, 0
	for _, line := range strings.Split(compose, "\n") {
		if i := strings.Index(line, " #"); i >= 0 {
			line = line[:i]
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		lead := len(line) - len(strings.TrimLeft(line, " "))
		if rest, ok := strings.CutPrefix(trimmed, "volumes:"); ok && lead > 0 { // top-level volumes: names Docker volumes
			rest = strings.TrimSpace(rest)
			if strings.HasPrefix(rest, "[") {
				for _, item := range strings.Split(strings.Trim(rest, "[]"), ",") {
					add(item)
				}
				continue
			}
			inVolumes, indent = true, lead
			continue
		}
		if !inVolumes {
			continue
		}
		if lead <= indent {
			inVolumes = false // the next key of the service
			continue
		}
		if item, ok := strings.CutPrefix(trimmed, "- "); ok {
			add(item)
		}
	}
	return out
}

// mountName shortens a mount for the table: the app's own folder under {data_dir}, its subfolders by name.
func mountName(c Component, host string) string {
	own := "{data_dir}/" + c.ID
	switch {
	case host == own:
		return "own state"
	case strings.HasPrefix(host, own+"/"):
		return strings.TrimPrefix(host, own+"/")
	case host == "/var/run/docker.sock" || host == "/run/docker.sock":
		return "Docker socket"
	}
	return "`" + host + "`"
}

// ResourcesMarkdown is the generated part of docs/APP_RESOURCES.md: every app HEMB installs, by tier, with its
// resource figures, ports and folders, then the figures that change with an option.
func (cat *Catalog) ResourcesMarkdown() string {
	var b strings.Builder
	var whens []string
	for _, tier := range TierOrder {
		var rows []Component
		for _, c := range cat.List {
			if c.Tier == tier && installs(c) {
				rows = append(rows, c)
			}
		}
		if len(rows) == 0 {
			continue
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
		fmt.Fprintf(&b, "### %s\n\n", strings.ToUpper(tier[:1])+tier[1:])
		b.WriteString("| App | RAM typical / peak | Machine (upstream) | CPU | Disk at start / grows with | GPU | Profile | Ports | Writes | Reads only |\n")
		b.WriteString("|---|---|---|---|---|---|---|---|---|---|\n")
		for _, c := range rows {
			r := c.Requires
			machine := []string{}
			if r.MachineRAMMB > 0 {
				machine = append(machine, mb(r.MachineRAMMB)+" RAM")
			}
			if r.Cores > 0 {
				machine = append(machine, strconv.Itoa(r.Cores)+" cores")
			}
			if r.SwapMB > 0 {
				machine = append(machine, mb(r.SwapMB)+" swap")
			}
			if r.X86V2 {
				machine = append(machine, "x86-64-v2")
			}
			if r.RAMLimitMB != nil && *r.RAMLimitMB == 0 {
				machine = append(machine, "no hard memory limit")
			}
			var ports []string
			seen := map[int]bool{}
			for _, e := range c.Provides {
				if e.Port > 0 && !seen[e.Port] {
					seen[e.Port] = true
					ports = append(ports, strconv.Itoa(e.Port))
				}
			}
			if c.HostNetwork() {
				ports = append(ports, "(host network)")
			}
			var writes, reads []string
			for _, m := range c.Mounts() {
				name := mountName(c, m.Host)
				if m.When != "" {
					name += " (with `" + m.When + "`)"
				}
				if m.ReadOnly {
					reads = append(reads, name)
				} else {
					writes = append(writes, name)
				}
			}
			profile := c.Profile
			if profile == "" {
				profile = "normal"
			}
			fmt.Fprintf(&b, "| %s | %s / %s | %s | %s | %s / %s | %s | %s | %s | %s | %s |\n", c.Name, mb(r.RAMMB), mb(r.RAMPeakMB),
				dash(strings.Join(machine, ", ")), r.CPU, mb(r.DiskMB), cell(r.Grows), r.GPU, profile,
				dash(strings.Join(ports, ", ")), dash(strings.Join(writes, ", ")), dash(strings.Join(reads, ", ")))
			for _, w := range r.When {
				var f []string
				if w.RAMMB > 0 || w.RAMPeakMB > 0 {
					name, val, _ := strings.Cut(w.If, "=")
					eff := r.For(map[string]string{name: val})
					f = append(f, fmt.Sprintf("RAM %s / %s", mb(eff.RAMMB), mb(eff.RAMPeakMB)))
				}
				if w.MachineRAMMB > 0 {
					f = append(f, "machine "+mb(w.MachineRAMMB)+" RAM")
				}
				if w.DiskMB > 0 {
					f = append(f, "disk "+mb(w.DiskMB))
				}
				if w.Cores > 0 {
					f = append(f, strconv.Itoa(w.Cores)+" cores")
				}
				if w.CPU != "" {
					f = append(f, "cpu "+w.CPU)
				}
				if w.X86V2 {
					f = append(f, "needs x86-64-v2")
				}
				whens = append(whens, fmt.Sprintf("| %s | `%s` | %s |", c.Name, w.If, strings.Join(f, ", ")))
			}
		}
		b.WriteString("\n")
	}
	if len(whens) > 0 {
		b.WriteString("### Figures that change with an option\n\n| App | When | Figures |\n|---|---|---|\n")
		b.WriteString(strings.Join(whens, "\n") + "\n\n")
	}
	b.WriteString("### Where the figures come from\n\n")
	for _, c := range cat.List {
		if installs(c) && c.Requires.Source != "" && !strings.HasPrefix(c.Requires.Source, "estimate") {
			fmt.Fprintf(&b, "- **%s**: %s\n", c.Name, c.Requires.Source)
		}
	}
	b.WriteString("- Everything else: estimates from docs/container-practices.md section 5.2, to be replaced by measurements on the test machine.\n")
	return b.String()
}

func mb(n int) string {
	switch {
	case n <= 0:
		return "?"
	case n >= 1024 && n%512 == 0:
		return strings.TrimSuffix(strconv.FormatFloat(float64(n)/1024, 'f', 1, 64), ".0") + " GB"
	}
	return strconv.Itoa(n) + " MB"
}

func dash(s string) string {
	if s == "" {
		return "–"
	}
	return s
}

func cell(s string) string { return dash(strings.ReplaceAll(s, "|", "/")) }
