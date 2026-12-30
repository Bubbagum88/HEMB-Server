package main

import (
	"slices"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/changelock"
)

// changeOf says whether a command changes this machine or the config, and so needs the change lock
// (internal/changelock): "" for commands that only read. A --dry-run never changes anything. `hemb serve` and
// `hemb agent` take the lock per job instead, for as long as each one runs.
func changeOf(cmd string, args []string) string {
	if slices.ContainsFunc(args, isDryRun) {
		return ""
	}
	sub := ""
	if len(args) > 0 {
		sub = args[0]
	}
	switch cmd {
	case "setup", "init", "add", "options", "login", "apply", "remove", "migrate", "resume", "password", "update":
		return "hemb " + cmd + " in a terminal"
	case "move":
		return "hemb move in a terminal"
	case "service":
		if sub == "install" || sub == "remove" {
			return "hemb service " + sub + " in a terminal"
		}
	case "voice":
		if sub == "adopt" {
			return "hemb voice adopt in a terminal"
		}
		if sub == "phrases" && len(args) > 1 {
			return "hemb voice phrases in a terminal"
		}
	case "scan":
		if slices.ContainsFunc(args, func(a string) bool { return flagName(a) == "write" }) {
			return "hemb scan --write in a terminal"
		}
	case "stacks":
		if sub == "--adopt" || sub == "-adopt" {
			return "hemb stacks --adopt in a terminal"
		}
	case "share":
		if slices.Contains([]string{"add", "remove", "login"}, sub) {
			return "hemb share " + sub + " in a terminal"
		}
	case "proxmox":
		if slices.Contains([]string{"connect", "node", "set", "apply", "grouping", "packing", "undo"}, sub) ||
			sub == "usb" && len(args) > 1 || // alone it only lists
			sub == "backup" && !slices.Contains(args, "now") { // Proxmox makes those, for hours: HEMB can go on meanwhile
			return "hemb proxmox " + sub + " in a terminal"
		}
	case "logins":
		if sub == "set" || sub == "tell" {
			return "hemb logins " + sub + " in a terminal"
		}
	case "machine":
		if slices.Contains([]string{"set", "pair", "find"}, sub) {
			return "hemb machine " + sub + " in a terminal"
		}
	}
	return ""
}

// flagName is a flag's name without its dashes and value: --dry-run=true is dry-run.
func flagName(a string) string {
	if !strings.HasPrefix(a, "-") {
		return ""
	}
	name, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
	return name
}

func isDryRun(a string) bool {
	if flagName(a) != "dry-run" {
		return false
	}
	_, v, has := strings.Cut(a, "=")
	return !has || v == "true" || v == "1"
}

// takeChangeLock holds the change lock for the rest of the command (the process ending lets go of it).
func takeChangeLock(state, cmd string, args []string) (*changelock.Lock, error) {
	what := changeOf(cmd, args)
	if what == "" {
		return nil, nil
	}
	l, err := changelock.Acquire(changelock.For(state), what)
	if err != nil && !changelock.IsBusy(err) {
		// the state folder can't be written (not root, a read-only disk): the command itself will say so where it
		// tries to change something, in its own words
		return nil, nil
	}
	return l, err
}
