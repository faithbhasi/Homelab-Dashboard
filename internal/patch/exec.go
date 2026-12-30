package patch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

// Executor runs one command on the target as root and returns its output.
type Executor interface {
	Root(ctx context.Context, cmd string) (out string, err error)
	Close() error
}

// Cred is an admin credential typed for one job. Exactly one of Password or Key is set.
type Cred struct {
	User     string
	Password []byte
	Key      []byte // PEM private key; sudo must then be passwordless (or the user root)
	// Passphrase unlocks Key when it is encrypted.
	Passphrase []byte
}

type sshExec struct {
	cl   *ssh.Client
	cred Cred
}

// DialSSH connects with host-key pinning. The credential is used only to open the session.
func DialSSH(ctx context.Context, addr string, hostKey ssh.PublicKey, c Cred) (Executor, error) {
	if !ValidUser(c.User) {
		return nil, errors.New("bad user name")
	}
	var am []ssh.AuthMethod
	switch {
	case len(c.Key) > 0:
		var s ssh.Signer
		var err error
		if len(c.Passphrase) > 0 {
			s, err = ssh.ParsePrivateKeyWithPassphrase(c.Key, c.Passphrase)
		} else {
			s, err = ssh.ParsePrivateKey(c.Key)
		}
		if err != nil {
			return nil, fmt.Errorf("private key: %w", err)
		}
		am = []ssh.AuthMethod{ssh.PublicKeys(s)}
	case len(c.Password) > 0:
		pw := string(c.Password)
		// Many servers only offer keyboard-interactive for passwords, so answer it with the same one.
		am = []ssh.AuthMethod{
			ssh.Password(pw),
			ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
				a := make([]string, len(qs))
				for i := range a {
					a[i] = pw
				}
				return a, nil
			}),
		}
	default:
		return nil, errors.New("no credential")
	}
	cfg := &ssh.ClientConfig{User: c.User, Auth: am, HostKeyCallback: ssh.FixedHostKey(hostKey), Timeout: 15 * time.Second}
	cl, err := checks.DialSSH(ctx, addr, cfg)
	if err != nil {
		return nil, explainAuth(err, c)
	}
	// The executor keeps its own copy: callers zero the credential they passed in as soon as the
	// connection is open, and sudo still needs the password for every command that follows.
	own := Cred{User: c.User, Password: append([]byte(nil), c.Password...)}
	return &sshExec{cl: cl, cred: own}, nil
}

// explainAuth turns the ssh library's login failure into plain words.
func explainAuth(err error, c Cred) error {
	m := err.Error()
	if !strings.Contains(m, "unable to authenticate") {
		return err
	}
	if len(c.Password) > 0 && !strings.Contains(m, "password") && !strings.Contains(m, "keyboard-interactive") {
		return fmt.Errorf("that machine does not allow password logins over SSH (it offered no password method). Use a private key instead, or turn on PasswordAuthentication in its sshd_config")
	}
	if len(c.Key) > 0 {
		return fmt.Errorf("that machine refused the key for user %q. Check the user name and that the matching public key is in that user's authorized_keys (%s)", c.User, m)
	}
	if len(c.Password) > 0 {
		return fmt.Errorf("that machine accepts password logins but refused this password for user %q (Lighthouse sent exactly what you typed, nothing trimmed). Check it by running ssh %s@<the machine> from another computer. If that works, look at the machine's log for the reason: sudo journalctl -u ssh -n 20 (or -u sshd). Common causes are a wrong password, an account that is locked, or PAM or a Match block in sshd_config limiting that user or address (%s)", c.User, c.User, m)
	}
	return fmt.Errorf("that machine refused the login for user %q. Check the user name and password; if the password is right, the machine may only allow keys (%s)", c.User, m)
}

// ArgvRunner is an Executor that can run one program with arguments, without a shell in between.
// That is what a sudoers allowlist needs: it names programs and arguments, not "sh -c".
type ArgvRunner interface {
	Exec(ctx context.Context, sudo bool, argv ...string) (string, error)
}

// ShellLine quotes an argument list into one command line.
func ShellLine(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = shQuote(a)
	}
	return strings.Join(q, " ")
}

// Run runs a program with arguments on the target, through sudo when sudo is true. An executor that
// is not an ArgvRunner (a test double) gets the same command line through Root.
func Run(ctx context.Context, ex Executor, sudo bool, argv ...string) (string, error) {
	if r, ok := ex.(ArgvRunner); ok {
		return r.Exec(ctx, sudo, argv...)
	}
	return ex.Root(ctx, ShellLine(argv))
}

func (e *sshExec) Root(ctx context.Context, cmd string) (string, error) {
	return e.run(ctx, true, "sh -c "+shQuote(cmd))
}

func (e *sshExec) Exec(ctx context.Context, sudo bool, argv ...string) (string, error) {
	return e.run(ctx, sudo, ShellLine(argv))
}

func (e *sshExec) run(ctx context.Context, sudo bool, full string) (string, error) {
	stop := context.AfterFunc(ctx, func() { e.cl.Close() }) // opening a session has no time limit of its own
	s, err := e.cl.NewSession()
	if !stop() {
		return "", ctx.Err()
	}
	if err != nil {
		return "", err
	}
	defer s.Close()
	var out lockedBuf
	s.Stdout, s.Stderr = &out, &out
	switch {
	case !sudo || e.cred.User == "root":
	case len(e.cred.Password) > 0:
		full = "sudo -S -p '' -- " + full
		s.Stdin = bytes.NewReader(append(append([]byte{}, e.cred.Password...), '\n'))
	default:
		full = "sudo -n -- " + full
	}
	done := make(chan error, 1)
	go func() { done <- s.Run(full) }()
	select {
	case err = <-done:
	case <-ctx.Done():
		s.Close()
		return out.String(), ctx.Err()
	}
	if err != nil {
		return out.String(), fmt.Errorf("%w: %s", err, strings.TrimSpace(out.String()))
	}
	return out.String(), nil
}

// lockedBuf collects stdout and stderr into one buffer. The two streams are copied by separate
// goroutines, and io.Copy would call bytes.Buffer.ReadFrom on both at once, where the empty one
// can reset the length after the other filled it and silently drop output. Only Write is offered
// here, behind a lock, so that cannot happen.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (e *sshExec) Close() error {
	for i := range e.cred.Password {
		e.cred.Password[i] = 0
	}
	return e.cl.Close()
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Preflight runs read-only questions on the target and returns things worth knowing before arming.
func Preflight(ctx context.Context, ex Executor, j Job) (warnings []string, err error) {
	out, err := ex.Root(ctx, "if command -v systemd-run >/dev/null 2>&1 || [ -x /usr/bin/systemd-run ] || [ -x /bin/systemd-run ]; then echo ok; else echo no-systemd-run; fi")
	if err != nil {
		// The probe itself did not run: this is a login or sudo problem, not a missing systemd.
		return nil, fmt.Errorf("could not run a command as root on that machine, so nothing was checked. Check the password and that this user may use sudo (%s)", strings.TrimSpace(err.Error()))
	}
	if !strings.Contains(out, "ok") {
		return nil, errors.New("this machine has no systemd-run (it is not running systemd), so a hand-off timer cannot be armed here")
	}
	switch j.Mode {
	case Proxmox:
		out, _ := ex.Root(ctx, "grep -L '^onboot: 1' /etc/pve/qemu-server/*.conf /etc/pve/lxc/*.conf 2>/dev/null; true")
		var names []string
		for _, l := range strings.Split(out, "\n") {
			if l = strings.TrimSpace(l); strings.HasSuffix(l, ".conf") {
				n := l[strings.LastIndex(l, "/")+1:]
				names = append(names, strings.TrimSuffix(n, ".conf"))
			}
		}
		if len(names) > 0 && j.Reboot != RebootNever {
			warnings = append(warnings, "These guests do not start on boot and will stay off after the host reboots: "+strings.Join(names, ", ")+". Set Start at boot on them first.")
		}
	case Debian:
		if j.Compose != "" || j.Reboot != RebootNever {
			out, _ := ex.Root(ctx, "docker info --format '{{.LiveRestoreEnabled}}' 2>/dev/null; true")
			if strings.Contains(out, "false") {
				warnings = append(warnings, "Docker live-restore is off: upgrading Docker packages restarts every container.")
			}
		}
		if j.Compose != "" {
			if out, _ := ex.Root(ctx, fmt.Sprintf("[ -d '%s' ] && echo yes", j.Compose)); !strings.Contains(out, "yes") {
				return nil, fmt.Errorf("the folder %s does not exist on that machine", j.Compose)
			}
		}
	}
	return warnings, nil
}

// Arm installs and starts the timer(s), then checks they are really listed before it lets go.
func Arm(ctx context.Context, ex Executor, j Job) error {
	if _, err := ex.Root(ctx, j.ArmCommand()); err != nil {
		return fmt.Errorf("arming failed: %w", err)
	}
	out, err := ex.Root(ctx, j.VerifyCommand())
	if err != nil || !strings.Contains(out, j.Unit()) {
		return fmt.Errorf("the timer was not found after arming (output: %q)", strings.TrimSpace(out))
	}
	return nil
}

func Cancel(ctx context.Context, ex Executor, j Job) error {
	_, err := ex.Root(ctx, j.CancelCommand())
	return err
}
