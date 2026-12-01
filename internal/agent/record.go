package agent

import (
	"context"
	"net"
	"os"
	"strconv"

	"github.com/Bubbagum88/hemb-server/internal/config"
)

// PairFunc pairs with the agent at addr (Pair; tests pass a fake).
type PairFunc func(ctx context.Context, addr, code, controllerName string) (fp, token string, facts Facts, err error)

// PairInto pairs with the agent at host:port and records it in cfg.Machines[key]: the certificate fingerprint and
// port in the entry, the key beside the config, and what the agent read about its machine. The caller saves cfg.
func PairInto(ctx context.Context, cfg *config.Config, key, host string, port int, code string, pair PairFunc) (config.Machine, Facts, error) {
	if pair == nil {
		pair = Pair
	}
	name := cfg.ServerName
	if name == "" {
		name, _ = os.Hostname()
	}
	fp, token, facts, err := pair(ctx, net.JoinHostPort(host, strconv.Itoa(port)), code, name)
	if err != nil {
		return config.Machine{}, facts, err
	}
	if err := cfg.SetAgentToken(key, token); err != nil {
		return config.Machine{}, facts, err
	}
	m := cfg.Machines[key]
	facts.Fill(&m)
	m.Agent = &config.AgentLink{Port: port, Fingerprint: fp}
	if cfg.Machines == nil {
		cfg.Machines = map[string]config.Machine{}
	}
	cfg.Machines[key] = m
	return m, facts, nil
}
