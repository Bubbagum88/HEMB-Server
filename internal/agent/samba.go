package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Bubbagum88/hemb-server/internal/atomicfile"
)

// Sharing a node's drive on the network (docs/proxmox.md, "Sharing a node's drive"): Samba on the node shares the
// folder the drive is mounted at, to the node's own network only, with one login the person chose. A share that is
// already there (made by hand) is found and kept as it is: HEMB never changes or removes a share it didn't make.

// SMBShare is one share Samba on the machine has.
type SMBShare struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	ReadOnly   bool   `json:"read_only,omitempty"`
	ValidUsers string `json:"valid_users,omitempty"`
	HEMB       bool   `json:"hemb,omitempty"` // HEMB made it (it is in HEMB's own file)
}

// SMBState is Samba on the machine: whether it is installed, its shares and its users.
type SMBState struct {
	Installed bool       `json:"installed"`
	Shares    []SMBShare `json:"shares"`
	Users     []string   `json:"users"`
}

// SMBShareRequest shares a mounted folder. Password is only needed for a user Samba doesn't have yet; an existing
// user keeps theirs. Addr is the machine's address the share is reached at: its network is the only one let in.
type SMBShareRequest struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	User     string `json:"user"`
	Password string `json:"password,omitempty"`
	GID      int    `json:"gid"` // the group that owns the files (the apps' group as the node sees it)
	ReadOnly bool   `json:"read_only,omitempty"`
	Addr     string `json:"addr"`
	Note     string `json:"note,omitempty"` // a comment for the share (the drive's name)
}

var safeShareName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,30}$`)
var safeUser = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
var reservedShare = map[string]bool{"global": true, "homes": true, "printers": true, "print$": true, "ipc$": true}

// hembSMBFile is HEMB's own part of the Samba config, included from smb.conf.
const hembSMBFile = "hemb.conf"

func (y System) sambaDir() string {
	if y.SambaDir != "" {
		return y.SambaDir
	}
	return "/etc/samba"
}

// ParseTestparm reads the shares out of `testparm -s`.
func ParseTestparm(b []byte) []SMBShare {
	var out []SMBShare
	var cur *SMBShare
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(l, "[") && strings.HasSuffix(l, "]") {
			name := l[1 : len(l)-1]
			if cur != nil {
				out = append(out, *cur)
				cur = nil
			}
			if !reservedShare[strings.ToLower(name)] {
				cur = &SMBShare{Name: name}
			}
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok || cur == nil {
			continue
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		switch k {
		case "path":
			cur.Path = v
		case "read only":
			cur.ReadOnly = strings.EqualFold(v, "yes") || strings.EqualFold(v, "true")
		case "writeable", "writable", "write ok":
			cur.ReadOnly = !(strings.EqualFold(v, "yes") || strings.EqualFold(v, "true"))
		case "valid users":
			cur.ValidUsers = v
		}
	}
	if cur != nil {
		out = append(out, *cur)
	}
	return out
}

// SMB reports Samba on the machine (changing nothing).
func (y System) SMB(ctx context.Context) (SMBState, error) {
	st := SMBState{Shares: []SMBShare{}, Users: []string{}}
	if _, err := y.Exec(ctx, "smbd", "-V"); err != nil {
		return st, nil // not installed
	}
	st.Installed = true
	out, err := y.Exec(ctx, "testparm", "-s")
	if err != nil {
		return st, fmt.Errorf("testparm: %v: %s", err, strings.TrimSpace(string(out)))
	}
	st.Shares = ParseTestparm(out)
	mine, _ := os.ReadFile(filepath.Join(y.sambaDir(), hembSMBFile))
	for i, s := range st.Shares {
		st.Shares[i].HEMB = bytes.Contains(mine, []byte("["+s.Name+"]"))
	}
	if out, err := y.Exec(ctx, "pdbedit", "-L"); err == nil {
		for _, l := range strings.Split(string(out), "\n") {
			if u, _, ok := strings.Cut(strings.TrimSpace(l), ":"); ok && u != "" {
				st.Users = append(st.Users, u)
			}
		}
	}
	return st, nil
}

// LANOf is the network (address/netmask, as Samba's hosts allow takes it) of the interface that has addr.
func LANOf(ipAddr []byte, addr string) (string, error) {
	want := net.ParseIP(addr)
	if want == nil {
		return "", fmt.Errorf("%q isn't an IP address", addr)
	}
	for _, f := range strings.Fields(string(ipAddr)) {
		ip, n, err := net.ParseCIDR(f)
		if err != nil || !ip.Equal(want) || ip.To4() == nil {
			continue
		}
		ones, _ := n.Mask.Size()
		if ones < 8 {
			return "", fmt.Errorf("%s is on a /%d network: too wide to let in", addr, ones)
		}
		return n.IP.String() + "/" + net.IP(n.Mask).String(), nil
	}
	return "", fmt.Errorf("no interface here has the address %s", addr)
}

// ShareSection is HEMB's smb.conf section for a share.
func ShareSection(req SMBShareRequest, group, lan string) string {
	ro := "no"
	if req.ReadOnly {
		ro = "yes"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[%s]\n", req.Name)
	if req.Note != "" {
		fmt.Fprintf(&b, "   comment = %s\n", strings.Map(func(r rune) rune {
			if r < ' ' || r == '[' || r == ']' {
				return -1
			}
			return r
		}, req.Note))
	}
	fmt.Fprintf(&b, "   path = %s\n   valid users = %s\n   force group = %s\n   read only = %s\n", req.Path, req.User, group, ro)
	b.WriteString("   create mask = 0664\n   directory mask = 0775\n   browseable = yes\n")
	fmt.Fprintf(&b, "   hosts allow = %s 127.0.0.1\n", lan)
	return b.String()
}

// replaceSection puts sec in conf in place of the section of that name, or at the end.
func replaceSection(conf, name, sec string) string {
	var out []string
	skip, done := false, false
	for _, l := range strings.Split(conf, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			skip = strings.EqualFold(t[1:len(t)-1], name)
			if skip && !done {
				out = append(out, strings.TrimRight(sec, "\n"))
				done = true
			}
		}
		if !skip {
			out = append(out, l)
		}
	}
	s := strings.TrimRight(strings.Join(out, "\n"), "\n")
	if !done {
		if s != "" {
			s += "\n\n"
		}
		s += strings.TrimRight(sec, "\n")
	}
	return s + "\n"
}

// ShareFolder shares a mounted folder on the network: Samba installed if missing, the user made if new (with the
// password given), HEMB's section written, smb.conf told to include it once, the config checked, Samba reloaded.
// A share of that folder that is already there is kept as it is.
func (y System) ShareFolder(ctx context.Context, req SMBShareRequest) (string, error) {
	switch {
	case !safeShareName.MatchString(req.Name) || reservedShare[strings.ToLower(req.Name)]:
		return "", errors.New("a share name is letters, digits, - and _ (up to 31)")
	case !safeSource.MatchString(req.Path):
		return "", errors.New("only a mounted folder under /mnt or /media can be shared")
	case !safeUser.MatchString(req.User):
		return "", errors.New("a login name is lowercase letters, digits, - and _")
	case req.GID < 1000:
		return "", errors.New("bad group")
	case strings.ContainsAny(req.Password, "\r\n"):
		return "", errors.New("a password can't contain line breaks")
	}
	if out, err := y.Exec(ctx, "findmnt", "-n", "-o", "TARGET", req.Path); err != nil || strings.TrimSpace(string(out)) != req.Path {
		return "", fmt.Errorf("nothing is mounted at %s on this node, so the share would be an empty folder on its system disk", req.Path)
	}
	ipOut, err := y.Exec(ctx, "ip", "-o", "-4", "addr", "show")
	if err != nil {
		return "", fmt.Errorf("ip addr: %v", err)
	}
	lan, err := LANOf(ipOut, req.Addr)
	if err != nil {
		return "", err
	}

	st, err := y.SMB(ctx)
	if err != nil {
		return "", err
	}
	if !st.Installed {
		if err := y.installSamba(ctx); err != nil {
			return "", err
		}
		if st, err = y.SMB(ctx); err != nil {
			return "", err
		}
	}
	for _, s := range st.Shares {
		same := strings.TrimRight(s.Path, "/") == req.Path
		switch {
		case strings.EqualFold(s.Name, req.Name) && !s.HEMB && same:
			return fmt.Sprintf("%s is already shared as \\\\%s\\%s; HEMB keeps that share as it is", req.Path, req.Addr, s.Name), nil
		case strings.EqualFold(s.Name, req.Name) && !s.HEMB:
			return "", fmt.Errorf("Samba here already has a share %s (of %s): pick another share name", s.Name, s.Path)
		case same && !s.HEMB:
			return fmt.Sprintf("%s is already shared as \\\\%s\\%s; HEMB keeps that share as it is", req.Path, req.Addr, s.Name), nil
		}
	}

	var did []string
	if !containsStr(st.Users, req.User) {
		if req.Password == "" {
			return "", fmt.Errorf("Samba has no user %s yet: set a password for it", req.User)
		}
		if _, err := y.Exec(ctx, "id", "-u", req.User); err != nil {
			if out, err := y.Exec(ctx, "useradd", "--system", "--no-create-home", "--shell", "/usr/sbin/nologin", req.User); err != nil {
				return "", fmt.Errorf("useradd: %v: %s", err, strings.TrimSpace(string(out)))
			}
		}
		// the password goes in on stdin, never on a command line other users could see
		if out, err := y.ExecIn(ctx, []byte(req.Password+"\n"+req.Password+"\n"), "smbpasswd", "-a", "-s", req.User); err != nil {
			return "", fmt.Errorf("smbpasswd: %v: %s", err, strings.TrimSpace(string(out)))
		}
		did = append(did, "made the login "+req.User)
	}
	group := ""
	if out, err := y.Exec(ctx, "getent", "group", strconv.Itoa(req.GID)); err == nil {
		group, _, _ = strings.Cut(strings.TrimSpace(string(out)), ":")
	}
	if group == "" {
		group = "hemb-media"
		if out, err := y.Exec(ctx, "groupadd", "-g", strconv.Itoa(req.GID), group); err != nil {
			return "", fmt.Errorf("groupadd: %v: %s", err, strings.TrimSpace(string(out)))
		}
	}

	dir := y.sambaDir()
	mineFile := filepath.Join(dir, hembSMBFile)
	mine, _ := os.ReadFile(mineFile)
	old := string(mine)
	if old == "" {
		old = "# Shares HEMB made (docs/proxmox.md, \"Sharing a node's drive\"). smb.conf includes this file.\n"
	}
	next := replaceSection(old, req.Name, ShareSection(req, group, lan))
	if next != string(mine) {
		if err := atomicfile.Write(mineFile, []byte(next), 0o644); err != nil {
			return "", err
		}
	}
	mainFile := filepath.Join(dir, "smb.conf")
	main, err := os.ReadFile(mainFile)
	if err != nil {
		return "", err
	}
	inc := "include = " + mineFile
	if !bytes.Contains(main, []byte(inc)) {
		add := strings.TrimRight(string(main), "\n") + "\n\n# HEMB's shares (remove this line to turn them off)\n" + inc + "\n"
		if err := atomicfile.Write(mainFile, []byte(add), 0o644); err != nil {
			return "", err
		}
	}
	if out, err := y.Exec(ctx, "testparm", "-s"); err != nil {
		// put both files back as they were: a config Samba can't read must not stay
		_ = atomicfile.Write(mainFile, main, 0o644)
		if len(mine) > 0 {
			_ = atomicfile.Write(mineFile, mine, 0o644)
		} else {
			_ = os.Remove(mineFile)
		}
		return "", fmt.Errorf("Samba doesn't accept the share: %s", strings.TrimSpace(string(out)))
	}
	for _, c := range [][]string{{"enable", "--now", "smbd"}, {"reload", "smbd"}} {
		if out, err := y.Exec(ctx, "systemctl", c...); err != nil {
			return "", fmt.Errorf("systemctl %s: %v: %s", strings.Join(c, " "), err, strings.TrimSpace(string(out)))
		}
	}
	ro := ""
	if req.ReadOnly {
		ro = ", read-only"
	}
	did = append(did, fmt.Sprintf("shared %s as \\\\%s\\%s (login %s%s; only %s can reach it)", req.Path, req.Addr, req.Name, req.User, ro, lan))
	return strings.Join(did, "; "), nil
}

func (y System) installSamba(ctx context.Context) error {
	install := []string{"DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", "--no-install-recommends", "samba"}
	if _, err := y.Exec(ctx, "env", install...); err == nil {
		return nil
	}
	// the package lists may be old; a repository that needs a subscription fails the update but not the install
	_, _ = y.Exec(ctx, "apt-get", "update")
	if out, err := y.Exec(ctx, "env", install...); err != nil {
		return fmt.Errorf("installing Samba: %v: %s", err, lastLines(out, 3))
	}
	return nil
}

func lastLines(b []byte, n int) string {
	l := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, " / ")
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func (s *Server) smb(w http.ResponseWriter, r *http.Request) {
	st, err := s.sys().SMB(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, st)
}

func (s *Server) smbShare(w http.ResponseWriter, r *http.Request) {
	postJSON(w, r, func(req SMBShareRequest) (string, error) { return s.sys().ShareFolder(r.Context(), req) })
}

// SMB reports Samba on the agent's machine.
func (c *Client) SMB(ctx context.Context) (SMBState, error) {
	resp, err := c.do(ctx, http.MethodGet, "/v1/smb", nil)
	if err != nil {
		return SMBState{}, err
	}
	defer resp.Body.Close()
	var st SMBState
	return st, json.NewDecoder(resp.Body).Decode(&st)
}

// ShareFolder has the agent share a mounted folder on its network.
func (c *Client) ShareFolder(ctx context.Context, req SMBShareRequest) (string, error) {
	return c.post(ctx, "/v1/smb/share", req)
}
