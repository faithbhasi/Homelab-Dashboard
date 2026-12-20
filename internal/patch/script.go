// Package patch arms one-shot update jobs on the machine being updated.
//
// The dashboard never does the risky part itself. It connects once with an admin
// credential you type for that job, writes a small script into the target's
// /run (a memory filesystem), arms a transient systemd timer that will run the
// script locally as root, and disconnects. The credential is wiped from memory
// straight afterwards. The timer, and everything it does (including the final
// reboot or the recreation of this very dashboard), carries on without the
// dashboard and without any credential.
package patch

import (
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type Mode string

const (
	Debian  Mode = "debian"  // a Debian or Ubuntu VM or LXC, optionally with a compose project
	Proxmox Mode = "proxmox" // a Proxmox VE host: dist-upgrade, then a later reboot
)

// Reboot says what to do once packages are upgraded.
type Reboot string

const (
	RebootNever    Reboot = "never"
	RebootIfNeeded Reboot = "if-needed" // only when /run/reboot-required exists
	RebootAlways   Reboot = "always"
)

type Job struct {
	ID        string // 8 lower-case hex characters
	Mode      Mode
	Delay     time.Duration // from arming until the packages job starts
	Compose   string        // optional absolute directory of a compose project to pull and recreate
	Reboot    Reboot
	RebootGap time.Duration // Proxmox: reboot this long after the packages job starts
	// Now is Update now: the timer starts within seconds instead of at least a minute away.
	Now bool
}

var (
	idRe      = regexp.MustCompile(`^[0-9a-f]{8}$`)
	composeRe = regexp.MustCompile(`^/[A-Za-z0-9._/-]{1,200}$`)
	userRe    = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
)

// Validate is strict on purpose: every value is later placed in a shell script.
func (j Job) Validate(maxArm time.Duration) error {
	switch {
	case !idRe.MatchString(j.ID):
		return errors.New("bad job id")
	case j.Mode != Debian && j.Mode != Proxmox:
		return errors.New("unknown job type")
	case j.Now && j.Delay < 3*time.Second:
		return errors.New("start the job at least three seconds from now")
	case !j.Now && j.Delay < time.Minute:
		return errors.New("start the job at least one minute from now")
	case maxArm > 0 && j.Delay > maxArm:
		return fmt.Errorf("the start is further away than the unlock window (%s)", maxArm)
	case j.Reboot != RebootNever && j.Reboot != RebootIfNeeded && j.Reboot != RebootAlways:
		return errors.New("bad reboot choice")
	case j.Compose != "" && (!composeRe.MatchString(j.Compose) || strings.Contains(j.Compose, "..")):
		return errors.New("the compose folder must be an absolute path made of letters, digits and . _ - /")
	case j.Mode == Proxmox && j.Compose != "":
		return errors.New("a Proxmox host job has no compose folder")
	case j.Mode == Proxmox && j.Reboot != RebootNever && j.RebootGap < 10*time.Minute:
		return errors.New("reboot the Proxmox host at least 10 minutes after the upgrade starts")
	}
	return nil
}

// ValidUser reports whether name is a plain login name.
func ValidUser(name string) bool { return userRe.MatchString(name) }

func (j Job) Unit() string       { return "updmon-" + j.ID }
func (j Job) ScriptPath() string { return "/run/updmon/" + j.ID + ".sh" }
func (j Job) LogPath() string    { return "/var/log/updmon-" + j.ID + ".log" }

// Script is the exact text that will run on the target. It is shown in full before anything is armed.
func (j Job) Script() string {
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	w("#!/bin/sh")
	w("# updmon hand-off job %s. Runs locally as root from a one-shot systemd timer.", j.ID)
	w("# It holds no credentials and does not need the dashboard to be running.")
	w("exec >>%s 2>&1", j.LogPath())
	w("echo \"== start $(date -Is)\"")
	w("set -e")
	w("export DEBIAN_FRONTEND=noninteractive")
	w("apt-get update")
	if j.Mode == Proxmox {
		w("apt-get -y -o Dpkg::Options::=--force-confold dist-upgrade")
	} else {
		w("apt-get -y -o Dpkg::Options::=--force-confold upgrade")
	}
	if j.Compose != "" {
		w("cd '%s'", j.Compose)
		w("docker compose pull")
		w("docker compose up -d")
	}
	if j.Mode == Debian {
		switch j.Reboot {
		case RebootAlways:
			w("echo \"== rebooting\"")
			w("systemctl reboot")
		case RebootIfNeeded:
			w("if [ -f /run/reboot-required ]; then echo \"== rebooting\"; systemctl reboot; fi")
		}
	}
	w("echo \"== done $(date -Is)\"")
	return b.String()
}

// RebootScript is the second, later timer of a Proxmox job.
func (j Job) RebootScript() string {
	cond := "true"
	if j.Reboot == RebootIfNeeded {
		cond = "[ -f /run/reboot-required ]"
	}
	return fmt.Sprintf("#!/bin/sh\n# updmon hand-off job %s: scheduled host reboot.\nexec >>%s 2>&1\nif %s; then echo \"== rebooting host $(date -Is)\"; systemctl reboot; fi\n",
		j.ID, j.LogPath(), cond)
}

func (j Job) rebootScriptPath() string { return "/run/updmon/" + j.ID + "-reboot.sh" }

// ArmCommand is the single root command that installs the script(s) and starts the timer(s).
// The script is embedded as base64 (no shell metacharacters); everything else is validated above.
func (j Job) ArmCommand() string {
	enc := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	var b strings.Builder
	fmt.Fprintf(&b, "umask 077; mkdir -p /run/updmon; ")
	fmt.Fprintf(&b, "echo %s | base64 -d > %s; chmod 700 %s; ", enc(j.Script()), j.ScriptPath(), j.ScriptPath())
	fmt.Fprintf(&b, "systemd-run --quiet --unit=%s --on-active=%ds --collect /bin/sh %s", j.Unit(), int(j.Delay.Seconds()), j.ScriptPath())
	if j.Mode == Proxmox && j.Reboot != RebootNever {
		rp := j.rebootScriptPath()
		fmt.Fprintf(&b, "; echo %s | base64 -d > %s; chmod 700 %s; ", enc(j.RebootScript()), rp, rp)
		fmt.Fprintf(&b, "systemd-run --quiet --unit=%s-reboot --on-active=%ds --collect /bin/sh %s", j.Unit(), int((j.Delay + j.RebootGap).Seconds()), rp)
	}
	return b.String()
}

// CancelCommand stops the armed timer(s) of this job.
func (j Job) CancelCommand() string {
	return fmt.Sprintf("systemctl stop %s.timer %s-reboot.timer 2>/dev/null; rm -f %s %s; true", j.Unit(), j.Unit(), j.ScriptPath(), j.rebootScriptPath())
}

// VerifyCommand lists the armed timers so the dashboard can confirm they exist before it lets go.
func (j Job) VerifyCommand() string {
	return fmt.Sprintf("systemctl list-timers --all --no-legend '%s*'", j.Unit())
}
