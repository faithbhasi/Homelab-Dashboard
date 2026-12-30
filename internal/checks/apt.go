package checks

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

var upgradable = regexp.MustCompile(`^(\S+?)/(\S+) (\S+) (\S+) \[upgradable from: (\S+)\]`)

// ParseAptList parses `apt list --upgradable` output.
func ParseAptList(out string) []string {
	var p []string
	for _, l := range strings.Split(out, "\n") {
		if m := upgradable.FindStringSubmatch(l); m != nil {
			p = append(p, fmt.Sprintf("%s %s -> %s", m[1], m[5], m[3]))
		}
	}
	return p
}

// Apt runs read-only commands over SSH with a pinned host key. `apt list` needs no root.
func Apt(ctx context.Context, addr, user string, signer ssh.Signer, hostKey ssh.PublicKey) Result {
	return AptWith(ctx, addr, user, signer, hostKey, false)
}

// AptKey is Apt for a PEM private key and an authorized_keys-format host key line,
// the form they are stored in. refresh runs `sudo -n apt-get update` first, which
// needs a sudoers rule for exactly that command.
func AptKey(ctx context.Context, addr, user string, keyPEM []byte, hostKeyLine string, refresh bool) Result {
	r := Result{System: "apt:" + addr, Checked: time.Now()}
	signer, err := ssh.ParsePrivateKey(keyPEM)
	if err != nil {
		r.Err = fmt.Errorf("ssh key: %w", err)
		return r
	}
	hk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(hostKeyLine))
	if err != nil {
		r.Err = fmt.Errorf("host key: %w (use \"Scan host key\" when adding the system)", err)
		return r
	}
	return AptWith(ctx, addr, user, signer, hk, refresh)
}

// DialSSH connects and signs in. Unlike ssh.Dial it gives up when ctx ends or cfg.Timeout is over, also on a
// machine that takes the connection and then says nothing.
func DialSSH(ctx context.Context, addr string, cfg *ssh.ClientConfig) (*ssh.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if !stop() && err == nil { // it ended just now, so the connection is closed
		c.Close()
		err = ctx.Err()
	}
	if err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s took the connection but did not answer in time: %w", addr, ctx.Err())
		}
		return nil, err
	}
	return ssh.NewClient(c, chans, reqs), nil
}

// HostKeyLine returns the key in authorized_keys format plus its SHA256 fingerprint.
func HostKeyLine(k ssh.PublicKey) (line, fingerprint string) {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))), ssh.FingerprintSHA256(k)
}

// ScanHostKey connects only to learn the server's host key, for trust-on-first-use
// in the setup wizard. The person adding the system confirms the fingerprint.
func ScanHostKey(ctx context.Context, addr string) (ssh.PublicKey, error) {
	var got ssh.PublicKey
	cfg := &ssh.ClientConfig{
		User: "updmon-scan", Timeout: 10 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error { got = k; return errors.New("scan only") },
	}
	_, err := DialSSH(ctx, addr, cfg)
	if got != nil {
		return got, nil
	}
	return nil, fmt.Errorf("could not read a host key from %s: %v", addr, err)
}

// AptHistory prints when packages were last upgraded, in seconds. The log is new every month, so the one
// before it is read too. Both are readable without root.
const AptHistory = `d=$( { zcat -f /var/log/apt/history.log.1.gz; cat /var/log/apt/history.log; } 2>/dev/null | awk '/^Start-Date:/{s=$2" "$3} /^Upgrade:/{u=s} END{print u}'); [ -n "$d" ] && date -d "$d" +%s`

// HistoryTime reads what AptHistory printed. It is zero when that is no time.
func HistoryTime(out string) (t time.Time) {
	if n, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64); err == nil && n > 0 {
		t = time.Unix(n, 0)
	}
	return t
}

// cpuTwice prints the processor time spent busy and idle, twice, a second apart: the use is the difference.
const cpuTwice = `for i in 1 2; do awk '/^cpu /{printf "%.0f %.0f\n", $2+$3+$4+$7+$8+$9, $5+$6}' /proc/stat; [ $i = 2 ] || sleep 1; done`

// AptWith is the full check. Besides pending packages it reads reboot-required,
// root disk use, memory and processor use over the same connection.
func AptWith(ctx context.Context, addr, user string, signer ssh.Signer, hostKey ssh.PublicKey, refresh bool) (r Result) {
	r = Result{System: "apt:" + addr, Checked: time.Now()}
	cfg := &ssh.ClientConfig{
		User: user, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.FixedHostKey(hostKey), Timeout: 15 * time.Second,
	}
	cl, err := DialSSH(ctx, addr, cfg)
	if err != nil {
		r.Err = err
		return r
	}
	defer cl.Close()
	defer context.AfterFunc(ctx, func() { cl.Close() })() // a command on a machine that went silent ends with ctx
	run := func(cmd string) (string, error) {
		s, err := cl.NewSession()
		if err != nil {
			return "", err
		}
		defer s.Close()
		var b Buf
		s.Stdout = &b
		err = s.Run(cmd)
		if b.Cut() {
			return "", fmt.Errorf("%s sent too much output for a check, so nothing of it was used", addr)
		}
		return b.String(), err
	}
	defer func() {
		if ctx.Err() != nil { // cut off half way: what was read is not the whole answer
			r.Err = fmt.Errorf("%s stopped answering: %w", addr, ctx.Err())
		}
	}()
	if refresh {
		if _, err := run("sudo -n apt-get update -qq"); err != nil {
			r.Notes = append(r.Notes, "could not refresh package lists (no sudo rule for apt-get update); showing the cached list")
		}
	}
	out, err := run("LC_ALL=C apt list --upgradable 2>/dev/null")
	if err != nil {
		r.Err = err
		return r
	}
	r.Pending = ParseAptList(out)
	if _, err := run("test -f /var/run/reboot-required"); err == nil {
		r.Notes = append(r.Notes, "reboot required")
	}
	if out, err := run(AptHistory); err == nil {
		r.Patched = HistoryTime(out)
	}
	res := Resource{Name: addr, Type: "host", Status: "up"}
	if out, err := run("df -P -B1 / | tail -n 1"); err == nil {
		if f := strings.Fields(out); len(f) >= 3 {
			res.DiskMax, _ = strconv.ParseInt(f[1], 10, 64)
			res.DiskUsed, _ = strconv.ParseInt(f[2], 10, 64)
		}
	}
	if out, err := run("awk '/^MemTotal|^MemAvailable/ {print $2}' /proc/meminfo"); err == nil {
		if f := strings.Fields(out); len(f) >= 2 {
			total, _ := strconv.ParseInt(f[0], 10, 64)
			avail, _ := strconv.ParseInt(f[1], 10, 64)
			res.MemMax, res.MemUsed = total*1024, (total-avail)*1024
		}
	}
	if out, err := run(cpuTwice); err == nil {
		var busy0, idle0, busy1, idle1 float64
		if n, _ := fmt.Sscan(out, &busy0, &idle0, &busy1, &idle1); n == 4 && busy1+idle1 > busy0+idle0 {
			res.CPUPct = (busy1 - busy0) * 100 / (busy1 - busy0 + idle1 - idle0)
		}
	}
	if out, err := run("cut -d. -f1 /proc/uptime"); err == nil {
		res.Uptime, _ = strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	}
	r.Resources = []Resource{res}
	return r
}
