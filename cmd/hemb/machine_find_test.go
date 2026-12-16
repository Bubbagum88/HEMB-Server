package main

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

func TestMachineFind(t *testing.T) {
	oldFind, oldFacts := findAgent, agentFacts
	t.Cleanup(func() { findAgent, agentFacts = oldFind, oldFacts })

	setup := func(t *testing.T, networks ...string) string {
		path := filepath.Join(t.TempDir(), "hemb.json")
		cfg := config.Default().WithPath(path)
		cfg.Home = &config.Home{Networks: networks}
		cfg.Machines = map[string]config.Machine{
			"192.168.1.30": {Name: "NAS", Agent: &config.AgentLink{Port: 8781, Fingerprint: "sha256:aa"}},
			"tv.lan":       {Name: "TV"}, // not paired
		}
		cfg.Components = []config.Instance{{ID: "immich", Host: "192.168.1.30", Install: true}}
		if err := cfg.SetAgentToken("192.168.1.30", "k"); err != nil {
			t.Fatal(err)
		}
		if err := cfg.Save(path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	var looked []netip.Addr
	findAgent = func(_ context.Context, addrs []netip.Addr, port int, fp string) string {
		looked = addrs
		if port != 8781 || fp != "sha256:aa" {
			t.Errorf("looked for port %d fp %s", port, fp)
		}
		for _, a := range addrs {
			if a.String() == "192.168.1.77" {
				return "192.168.1.77"
			}
		}
		return ""
	}
	off := func(context.Context, config.Config, string) error { return errors.New("connection refused") }

	t.Run("still there", func(t *testing.T) {
		agentFacts = func(context.Context, config.Config, string) error { return nil }
		var out bytes.Buffer
		if err := machineFind(setup(t, "192.168.1.0/24"), "192.168.1.30", nil, &out); err != nil || !strings.Contains(out.String(), "still answers") {
			t.Errorf("err %v out %s", err, out.String())
		}
	})
	t.Run("moved", func(t *testing.T) {
		agentFacts = off
		path := setup(t, "192.168.1.0/24")
		var out bytes.Buffer
		if err := machineFind(path, "192.168.1.30", nil, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "Found it at 192.168.1.77") || !strings.Contains(out.String(), "1 app(s)") {
			t.Errorf("out %s", out.String())
		}
		cfg, _ := config.Load(path)
		if _, ok := cfg.Machines["192.168.1.77"]; !ok || cfg.Components[0].Host != "192.168.1.77" || cfg.AgentToken("192.168.1.77") != "k" {
			t.Errorf("config not moved: %+v %+v", cfg.Machines, cfg.Components)
		}
		for _, a := range looked {
			if !netip.MustParsePrefix("192.168.1.0/24").Contains(a) {
				t.Errorf("looked at %s, outside the listed network", a)
			}
		}
	})
	t.Run("not on the listed networks", func(t *testing.T) {
		agentFacts = off
		var out bytes.Buffer
		err := machineFind(setup(t, "192.168.5.0/24"), "192.168.1.30", nil, &out)
		if err == nil || !strings.Contains(err.Error(), "didn't answer anywhere on 192.168.5.0/24") {
			t.Errorf("err %v", err)
		}
	})
	t.Run("a network named on the command line", func(t *testing.T) {
		agentFacts = off
		var out bytes.Buffer
		if err := machineFind(setup(t), "192.168.1.30", []string{"192.168.1.0/24"}, &out); err != nil {
			t.Errorf("err %v", err)
		}
	})
	t.Run("refusals", func(t *testing.T) {
		agentFacts = off
		var out bytes.Buffer
		for _, tc := range []struct {
			host  string
			extra []string
			nets  []string
			want  string
		}{
			{"tv.lan", nil, []string{"192.168.1.0/24"}, "isn't a paired machine"},
			{"nowhere", nil, []string{"192.168.1.0/24"}, "isn't a paired machine"},
			{"192.168.1.30", nil, nil, "which network should I look on"},
			{"192.168.1.30", []string{"10.0.0.0/8"}, nil, "/22 or smaller"},
		} {
			if err := machineFind(setup(t, tc.nets...), tc.host, tc.extra, &out); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s %v: err %v, want %q", tc.host, tc.extra, err, tc.want)
			}
		}
	})
}
