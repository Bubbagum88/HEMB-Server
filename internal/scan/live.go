package scan

import (
	"context"
	"net"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// discoveryPorts are knocked on to learn which addresses have a machine behind them. A refused connection
// counts as much as an open one: only silence means nobody's there. Then the ARP table (filled by these
// very knocks) adds machines that answer ARP but drop every port, like a firewalled Windows PC.
var discoveryPorts = []int{80, 443, 22, 445, 139, 135, 53, 8123, 8096, 32400, 8080, 6053, 26053, 1883, 5000, 9000, 10300, 548, 7000, 8009, 62078}

// liveHosts returns the addresses that have a machine behind them.
func liveHosts(ctx context.Context, hosts []string, progress func(done, total int)) []string {
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		alive = map[string]bool{}
		done  int
	)
	sem := make(chan struct{}, 400)
	for _, h := range hosts {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(h string) {
			defer wg.Done()
			defer func() { <-sem }()
			if knock(ctx, h) {
				mu.Lock()
				alive[h] = true
				mu.Unlock()
			}
			mu.Lock()
			done++
			if progress != nil && (done%16 == 0 || done == len(hosts)) {
				progress(done, len(hosts))
			}
			mu.Unlock()
		}(h)
	}
	wg.Wait()
	inRange := map[string]bool{}
	for _, h := range hosts {
		inRange[h] = true
	}
	for _, n := range readNeighbors() {
		if inRange[n] {
			alive[n] = true
		}
	}
	var out []string
	for _, h := range hosts { // keep address order
		if alive[h] {
			out = append(out, h)
		}
	}
	return out
}

// knock tries the discovery ports at once and reports whether anything answered (open or refused).
func knock(ctx context.Context, host string) bool {
	ctx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()
	answered := make(chan bool, len(discoveryPorts))
	for _, p := range discoveryPorts {
		go func(p int) {
			c, err := dial(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(p)))
			if err == nil {
				c.Close()
				answered <- true
				return
			}
			answered <- strings.Contains(strings.ToLower(err.Error()), "refused")
		}(p)
	}
	for range discoveryPorts {
		if <-answered {
			return true
		}
	}
	return false
}

// readNeighbors is neighbors, replaced in tests.
var readNeighbors = neighbors

var arpLine = regexp.MustCompile(`(\d{1,3}(?:\.\d{1,3}){3})\D+?([0-9a-fA-F]{1,2}(?:[:-][0-9a-fA-F]{1,2}){5})`)

// neighbors reads the machine's ARP table: addresses that answered on the local network.
func neighbors() []string {
	var text string
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile("/proc/net/arp")
		if err != nil {
			return nil
		}
		for _, line := range strings.Split(string(b), "\n")[1:] {
			f := strings.Fields(line)
			if len(f) >= 4 && f[2] != "0x0" { // flags 0x0: the ARP request went unanswered
				text += f[0] + " " + f[3] + "\n"
			}
		}
	} else {
		args := []string{"-a"}
		if runtime.GOOS != "windows" {
			args = []string{"-an"}
		}
		out, err := exec.Command("arp", args...).Output()
		if err != nil {
			return nil
		}
		text = string(out)
	}
	var ips []string
	for _, m := range arpLine.FindAllStringSubmatch(text, -1) {
		mac := strings.ToLower(strings.ReplaceAll(m[2], "-", ":"))
		if mac == "ff:ff:ff:ff:ff:ff" || mac == "00:00:00:00:00:00" || strings.HasPrefix(mac, "1:0:5e") || strings.HasPrefix(mac, "01:00:5e") {
			continue // broadcast, incomplete, multicast
		}
		ips = append(ips, m[1])
	}
	return ips
}
