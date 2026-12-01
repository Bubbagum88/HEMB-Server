package proxmox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Runner runs the ssh client with these arguments, the remote command last, and stdin fed to it.
type Runner func(ctx context.Context, stdin io.Reader, args ...string) (string, error)

// SSH is the real ssh client. HEMB uses the system's OpenSSH instead of a Go SSH library: one fewer module, and the
// person's own tool, which they can run by hand with the same arguments.
func SSH(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
	if _, err := exec.LookPath("ssh"); err != nil {
		return "", errors.New("the ssh client isn't installed on this machine (apt install openssh-client)")
	}
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Stdin = stdin
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("ssh: %w: %s", err, lastLines(string(out), 3))
	}
	return string(out), nil
}

// Bootstrap puts HEMB's agent into a new guest over SSH with the one-time key, and returns a pairing code. It runs
// once per guest, right after it is created; everything later goes through the agent.
type Bootstrap struct {
	Addr       string // the guest's address
	KeyFile    string // the one-time private key (0600)
	KnownHosts string // HEMB's own known_hosts file for its guests
	Binary     string // this HEMB's executable, copied in so both run the same version
	Run        Runner
	Log        func(string)
	// Wait is how long to wait for the guest's SSH server after it starts (tests make it short).
	Wait time.Duration
	Port string // SSH port; empty = 22
	// Node: it is a Proxmox node, not a guest. Only the agent goes on (no Docker: apps never run on the node
	// itself); HEMB uses it for the node's drives and to pass folders into containers.
	Node bool
}

func (b Bootstrap) port() string {
	if b.Port == "" {
		return "22"
	}
	return b.Port
}

// agentUnit keeps the agent running across restarts (same as docs/machines.md).
const agentUnit = `[Unit]
Description=HEMB agent (installs apps for the HEMB that manages this home)
Wants=network-online.target
After=network-online.target docker.service

[Service]
ExecStart=/usr/local/bin/hemb agent
Restart=on-failure

[Install]
WantedBy=multi-user.target
`

// setupScript installs Docker with Compose v2 from the distribution's packages (only when missing), then the agent's
// service. Each step checks first, so running it again changes nothing.
var setupScript = `set -e
export DEBIAN_FRONTEND=noninteractive
if ! docker compose version >/dev/null 2>&1; then
  echo "installing Docker"
  # a power cut during an earlier try can leave packages half set up: finish them first
  dpkg --configure -a >/dev/null 2>&1 || true
  apt-get -o DPkg::Lock::Timeout=300 update -q >/dev/null
  apt-get -o DPkg::Lock::Timeout=300 install -y -q docker.io >/dev/null
  docker compose version >/dev/null 2>&1 || apt-get install -y -q docker-compose >/dev/null 2>&1 || true
  docker compose version >/dev/null 2>&1 || apt-get install -y -q docker-compose-v2 >/dev/null 2>&1 || true
  if ! docker compose version >/dev/null 2>&1; then
    echo "Docker is installed, but Compose v2 isn't packaged for this release: see https://docs.docker.com/engine/install/debian/" >&2
    exit 3
  fi
fi
systemctl enable --now docker >/dev/null 2>&1
mkdir -p /etc/hemb
cat > /etc/systemd/system/hemb-agent.service <<'UNIT'
` + agentUnit + `UNIT
systemctl daemon-reload
systemctl enable hemb-agent >/dev/null 2>&1
systemctl restart hemb-agent
# the agent writes its own pairing code before it listens: wait for it, so the new code below is the one that counts
i=0
while [ $i -lt 30 ] && ! ss -ltn 2>/dev/null | grep -q ':8781 '; do sleep 1; i=$((i+1)); done
/usr/local/bin/hemb agent code
`

// nodeScript starts the agent on a Proxmox node: the same service, nothing else installed.
var nodeScript = `set -e
mkdir -p /etc/hemb
cat > /etc/systemd/system/hemb-agent.service <<'UNIT'
` + agentUnit + `UNIT
systemctl daemon-reload
systemctl enable hemb-agent >/dev/null 2>&1
systemctl restart hemb-agent
i=0
while [ $i -lt 30 ] && ! ss -ltn 2>/dev/null | grep -q ':8781 '; do sleep 1; i=$((i+1)); done
/usr/local/bin/hemb agent code
`

var codeLine = regexp.MustCompile(`Pairing code: ([A-Z0-9-]+)`)

func (b Bootstrap) ssh(ctx context.Context, stdin io.Reader, command string) (string, error) {
	args := []string{"-i", b.KeyFile, "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=accept-new", "-o", "UserKnownHostsFile=" + b.KnownHosts,
		"-p", b.port(), "root@" + b.Addr, command}
	return b.Run(ctx, stdin, args...)
}

func (b Bootstrap) log(s string) {
	if b.Log != nil {
		b.Log(s)
	}
}

// Do runs it and returns the pairing code the agent made.
func (b Bootstrap) Do(ctx context.Context) (string, error) {
	wait := b.Wait
	if wait == 0 {
		wait = 3 * time.Minute
	}
	b.log("waiting for " + b.Addr + " to answer")
	deadline := time.Now().Add(wait)
	for {
		// the SSH server makes its host keys on first boot, so the port can be open before it answers
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(b.Addr, b.port()), 5*time.Second); err == nil {
			c.Close()
			if _, err := b.ssh(ctx, nil, "true"); err == nil {
				break
			} else if time.Now().After(deadline) {
				return "", fmt.Errorf("can't sign in to %s with the one-time key: %w", b.Addr, err)
			}
		} else if time.Now().After(deadline) {
			return "", fmt.Errorf("%s doesn't answer on SSH (port %s): %w", b.Addr, b.port(), err)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(PollEvery):
		}
	}

	b.log("copying HEMB's agent")
	f, err := os.Open(b.Binary)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := b.ssh(ctx, f, "cat > /usr/local/bin/hemb.new && chmod 0755 /usr/local/bin/hemb.new && mv -f /usr/local/bin/hemb.new /usr/local/bin/hemb"); err != nil {
		return "", fmt.Errorf("copying the agent: %w", err)
	}

	script := setupScript
	if b.Node {
		script = nodeScript
		b.log("starting the agent")
	} else {
		b.log("installing Docker and starting the agent (a few minutes on a slow disk)")
	}
	out, err := b.ssh(ctx, strings.NewReader(script), "sh -s")
	if err != nil {
		return "", fmt.Errorf("setting up the guest: %w", err)
	}
	m := codeLine.FindStringSubmatch(out)
	if m == nil {
		return "", fmt.Errorf("the agent made no pairing code: %s", lastLines(out, 3))
	}
	return m[1], nil
}

// RemoveKey takes the one-time key out of the guest once the agent is paired.
func (b Bootstrap) RemoveKey(ctx context.Context, public string) error {
	fields := strings.Fields(public)
	if len(fields) < 2 {
		return errors.New("not a public key")
	}
	// The key's base64 has only letters, digits, + / =, so it is safe inside the grep pattern. The file is
	// rewritten in place, not replaced: on a Proxmox node it is a link into the cluster's shared /etc/pve.
	_, err := b.ssh(ctx, nil, "f=/root/.ssh/authorized_keys; t=$(mktemp); grep -v -F '"+fields[1]+"' $f > $t || true; cat $t > $f; rm -f $t")
	return err
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " / ")
}
