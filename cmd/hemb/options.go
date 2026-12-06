package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/config"
	"github.com/Bubbagum88/hemb-server/internal/engine"
	"github.com/Bubbagum88/hemb-server/internal/ops"
	"github.com/Bubbagum88/hemb-server/internal/probe"
	"github.com/Bubbagum88/hemb-server/internal/sysinfo"
)

// canInstall: the component has an install step HEMB can run.
func canInstall(c catalog.Component) bool {
	for _, s := range c.Install {
		if s.Verb == "install" {
			return true
		}
	}
	return false
}

// optionDefault is an option's default with {vars} filled in from this config.
func optionDefault(cfg config.Config, cat *catalog.Catalog, in config.Instance, o catalog.Option) string {
	p := engine.Build(config.Config{}, cat, sysinfo.Info{})
	p.Cfg = cfg
	c, _ := cat.Get(in.ID)
	v := p.Vars(&engine.Node{Instance: config.Instance{ID: in.ID}, Component: c}, nil, nil)
	return engine.Expand(o.Default, v)
}

// askOptions asks a component's install questions (advanced ones only when all is set) and records the
// answers: secrets in their files, everything else in the instance's vars (only when it differs from the default).
func askOptions(in *bufio.Reader, cfg config.Config, cat *catalog.Catalog, inst *config.Instance, all bool) error {
	c, ok := cat.Get(inst.ID)
	if !ok {
		return fmt.Errorf("%s isn't in the catalog", inst.ID)
	}
	for _, o := range c.Options {
		if o.Advanced && !all {
			continue
		}
		if on, want, ok := strings.Cut(o.When, "="); ok {
			got, has := inst.Vars[on]
			if !has {
				for _, other := range c.Options {
					if other.Name == on {
						got = optionDefault(cfg, cat, *inst, other)
					}
				}
			}
			if got != want {
				continue
			}
		}
		if o.Type == "secret" && o.Generate {
			continue // HEMB makes it when installing
		}
		def := optionDefault(cfg, cat, *inst, o)
		cur, has := inst.Vars[o.Name]
		if !has {
			cur = def
		}
		fmt.Printf("\n%s: %s\n", c.Name, o.Label)
		if o.Help != "" {
			fmt.Printf("  %s\n", o.Help)
		}
		var answer string
		switch o.Type {
		case "bool":
			hint := "y/N"
			if cur == "true" {
				hint = "Y/n"
			}
			switch ask(in, "  ["+hint+"] ", "", "y", "n", "yes", "no") {
			case "":
				answer = cur
			case "y", "yes":
				answer = "true"
			default:
				answer = "false"
			}
		case "choice":
			var nums []string
			for i, ch := range o.Choices {
				mark := " "
				if ch == cur {
					mark = "*"
				}
				fmt.Printf("  %s %d) %s\n", mark, i+1, ch)
				nums = append(nums, strconv.Itoa(i+1))
			}
			a := ask(in, "  (Enter keeps *) ", append([]string{""}, nums...)...)
			answer = cur
			if a != "" {
				n, _ := strconv.Atoi(a)
				answer = o.Choices[n-1]
			}
		case "secret":
			_, set := cfg.Secret(c.ID, o.Name)
			hint := "not set"
			if set {
				hint = "already set; Enter keeps it"
			}
			fmt.Printf("  (%s; what you type is visible, and it's saved only in %s)\n", hint, cfg.SecretPath(c.ID, o.Name))
			if v := prompt(in, "  > "); v != "" {
				if err := cfg.SetSecret(c.ID, o.Name, v); err != nil {
					return err
				}
			}
			continue
		default:
			answer = prompt(in, fmt.Sprintf("  [%s] ", cur))
			if answer == "" {
				answer = cur
			}
			if o.Type == "number" {
				if _, err := strconv.Atoi(answer); err != nil {
					fmt.Println("  not a number; kept", cur)
					answer = cur
				}
			}
		}
		setVar(inst, o.Name, answer, def)
	}
	return nil
}

func setVar(inst *config.Instance, name, value, def string) {
	if value == def {
		delete(inst.Vars, name)
		return
	}
	if inst.Vars == nil {
		inst.Vars = map[string]string{}
	}
	inst.Vars[name] = value
}

// hemb options <id> [name=value ...]: show or change a component's install options.
func cmdOptions(path string, args []string) error {
	if len(args) == 0 {
		return errors.New("which component? hemb options <id> (hemb catalog lists them)")
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	c, ok := cat.Get(args[0])
	if !ok {
		return fmt.Errorf("%s isn't in the catalog", args[0])
	}
	idx := -1
	for i, in := range cfg.Components {
		if in.ID == c.ID {
			idx = i
		}
	}
	if idx < 0 {
		return fmt.Errorf("%s isn't in this home yet: hemb add %s", c.ID, c.ID)
	}
	inst := &cfg.Components[idx]
	if len(args) == 1 {
		if len(c.Options) == 0 {
			fmt.Printf("%s has no install options.\n", c.Name)
			return nil
		}
		fmt.Printf("%s options (change with: hemb options %s name=value):\n", c.Name, c.ID)
		for _, o := range c.Options {
			val := inst.Vars[o.Name]
			def := optionDefault(cfg, cat, *inst, o)
			switch {
			case o.Type == "secret":
				if _, set := cfg.Secret(c.ID, o.Name); set {
					val = "(set)"
				} else if o.Generate {
					val = "(made when installed)"
				} else {
					val = "(not set)"
				}
			case val == "":
				val = def + " (default)"
			}
			fmt.Printf("  %-18s %-40s %s\n", o.Name, val, o.Label)
		}
		return nil
	}
	for _, kv := range args[1:] {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			return fmt.Errorf("%q: write name=value", kv)
		}
		var opt *catalog.Option
		for i := range c.Options {
			if c.Options[i].Name == name {
				opt = &c.Options[i]
			}
		}
		if opt == nil {
			return fmt.Errorf("%s has no option %q", c.ID, name)
		}
		if opt.Type == "secret" {
			if err := cfg.SetSecret(c.ID, name, value); err != nil {
				return err
			}
			fmt.Printf("saved %s in %s\n", name, cfg.SecretPath(c.ID, name))
			continue
		}
		if opt.Type == "choice" && !containsStr(opt.Choices, value) {
			return fmt.Errorf("%s: choose one of %s", name, strings.Join(opt.Choices, ", "))
		}
		if opt.Type == "bool" && value != "true" && value != "false" {
			return fmt.Errorf("%s: true or false", name)
		}
		def := optionDefault(cfg, cat, *inst, *opt)
		current := inst.Vars[name]
		if current == "" {
			current = def
		}
		if err := ops.FixedChange(cfg, c, name, current, value); err != nil {
			return err
		}
		setVar(inst, name, value, def)
	}
	if err := cfg.Save(path); err != nil {
		return err
	}
	fmt.Println("Saved. sudo hemb apply puts it into effect.")
	return nil
}

// hemb add <id> [host]: put a component in this home (installed here when HEMB can install it, otherwise
// at the given address) and ask its options.
func cmdAdd(path string, args []string) error {
	if len(args) == 0 {
		return errors.New("which component? hemb add <id> [address] (hemb catalog lists them)")
	}
	cfg, err := config.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg = config.Default().WithPath(path)
	} else if err != nil {
		return err
	}
	cat, err := catalog.Load()
	if err != nil {
		return err
	}
	c, ok := cat.Get(args[0])
	if !ok {
		return fmt.Errorf("%s isn't in the catalog (hemb catalog lists them)", args[0])
	}
	for _, in := range cfg.Components {
		if in.ID == c.ID {
			return fmt.Errorf("%s is already in this home: hemb options %s", c.ID, c.ID)
		}
	}
	inst := config.Instance{ID: c.ID}
	switch {
	case len(args) > 2 && args[1] == "--on":
		// install it on a paired machine, through its agent
		m, ok := cfg.MachineFor(args[2])
		if !ok || !m.Paired() {
			return fmt.Errorf("%s isn't paired yet: run sudo hemb agent there, then hemb machine pair %s <code>", args[2], args[2])
		}
		if !canInstall(c) {
			return fmt.Errorf("HEMB doesn't install %s; give its address: hemb add %s <address>", c.Name, c.ID)
		}
		inst.Host, inst.Install = args[2], true
	case len(args) > 1 && strings.Contains(args[1], "://"):
		inst.URL = args[1] // https, another port or a base path: the program's full address
	case len(args) > 1:
		inst.Host = args[1]
	case canInstall(c):
		inst.Install = true
	default:
		return fmt.Errorf("HEMB doesn't install %s; give its address: hemb add %s <address>", c.Name, c.ID)
	}
	in := bufio.NewReader(os.Stdin)
	if inst.Install {
		if err := askOptions(in, cfg, cat, &inst, false); err != nil {
			return err
		}
	}
	cfg.Components = append(cfg.Components, inst)
	if err := cfg.Save(path); err != nil {
		return err
	}
	if inst.Install && inst.Host != "" {
		fmt.Printf("\nAdded %s on %s. hemb apply installs it there through its agent; hemb options %s shows every option.\n", c.Name, inst.Host, c.ID)
	} else if inst.Install {
		fmt.Printf("\nAdded %s. sudo hemb apply installs it (on the Linux server); hemb options %s shows every option.\n", c.Name, c.ID)
	} else {
		where := inst.Host
		if inst.URL != "" {
			where = inst.URL
		}
		fmt.Printf("\nAdded %s at %s. hemb check tests it.\n", c.Name, where)
		if c.Login != nil {
			fmt.Printf("With its API key HEMB can also set it up and check it through its API: hemb login %s\n", c.ID)
		}
	}
	return nil
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// cmdLogin saves the API key HEMB uses for a program (however it was installed), then tests it.
//
//	hemb login <id>            asks for the key
//	hemb login <id> --forget   deletes the saved key
func cmdLogin(path string, args []string) error {
	if len(args) == 0 {
		return errors.New("which program? hemb login <id>")
	}
	cfg, cat, p, r, err := load(path)
	if err != nil {
		return err
	}
	c, ok := cat.Get(args[0])
	if !ok {
		return fmt.Errorf("%s isn't in the catalog", args[0])
	}
	if c.Login == nil {
		return fmt.Errorf("HEMB doesn't use %s's API yet, so there's no login to save", c.Name)
	}
	var node *engine.Node
	for _, n := range p.Nodes {
		if n.Component.ID == c.ID {
			node = n
		}
	}
	if node == nil {
		return fmt.Errorf("%s isn't in this home: hemb add %s first", c.Name, c.ID)
	}
	if len(args) > 1 && args[1] == "--forget" {
		if err := os.Remove(cfg.SecretPath(c.ID, ops.LoginSecret)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fmt.Printf("Forgot %s's API key.\n", c.Name)
		return nil
	}
	fmt.Printf("%s's API key. Find or make it in %s.\n", c.Name, c.Login.Where)
	fmt.Printf("(What you type is visible; it's saved only in %s)\n", cfg.SecretPath(c.ID, ops.LoginSecret))
	key := prompt(bufio.NewReader(os.Stdin), "> ")
	if key == "" {
		return errors.New("nothing typed; nothing saved")
	}
	if err := cfg.SetSecret(c.ID, ops.LoginSecret, key); err != nil {
		return err
	}
	t, _ := ops.LoginTarget(p, r, node)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res := probe.Run(ctx, t)
	fmt.Printf("%s %s\n", mark(res.OK), res.Detail)
	if !res.OK {
		return errors.New("saved, but it doesn't work yet")
	}
	return nil
}
