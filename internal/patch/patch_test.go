package patch

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func job(mod func(*Job)) Job {
	j := Job{ID: "ab12cd34", Mode: Debian, Delay: 30 * time.Minute, Reboot: RebootIfNeeded}
	if mod != nil {
		mod(&j)
	}
	return j
}

func TestValidateRejectsInjection(t *testing.T) {
	bad := []Job{
		job(func(j *Job) { j.ID = "ab12cd34; rm -rf /" }),
		job(func(j *Job) { j.ID = "AB12CD34" }),
		job(func(j *Job) { j.Compose = "/srv/x'; reboot; '" }),
		job(func(j *Job) { j.Compose = "/srv/$(id)" }),
		job(func(j *Job) { j.Compose = "/srv/../etc" }),
		job(func(j *Job) { j.Compose = "relative/dir" }),
		job(func(j *Job) { j.Compose = "/srv/a b" }),
		job(func(j *Job) { j.Reboot = "always; reboot" }),
		job(func(j *Job) { j.Mode = "other" }),
		job(func(j *Job) { j.Delay = 10 * time.Second }),
		job(func(j *Job) { j.Delay = 48 * time.Hour }),
		job(func(j *Job) { j.Mode, j.RebootGap = Proxmox, time.Minute }),
		job(func(j *Job) { j.Mode, j.Compose, j.RebootGap = Proxmox, "/srv/x", time.Hour }),
	}
	for i, j := range bad {
		if err := j.Validate(24 * time.Hour); err == nil {
			t.Errorf("case %d should be rejected: %+v", i, j)
		}
	}
	ok := []Job{
		job(nil),
		job(func(j *Job) { j.Compose = "/opt/stacks/dashboard-1.x" }),
		job(func(j *Job) { j.Mode, j.RebootGap = Proxmox, 20*time.Minute }),
		job(func(j *Job) { j.Mode, j.Reboot = Proxmox, RebootNever }),
	}
	for i, j := range ok {
		if err := j.Validate(24 * time.Hour); err != nil {
			t.Errorf("ok case %d: %v", i, err)
		}
	}
	for _, u := range []string{"root", "admin", "pat_1", "a-b"} {
		if !ValidUser(u) {
			t.Errorf("user %q should be valid", u)
		}
	}
	for _, u := range []string{"", "Admin", "a b", "a;b", "$(id)", "-oProxy"} {
		if ValidUser(u) {
			t.Errorf("user %q should be invalid", u)
		}
	}
}

func TestScriptContent(t *testing.T) {
	s := job(func(j *Job) { j.Compose = "/opt/stacks/updmon" }).Script()
	for _, want := range []string{"apt-get update", " upgrade", "cd '/opt/stacks/updmon'", "docker compose pull", "docker compose up -d", "reboot-required", "set -e"} {
		if !strings.Contains(s, want) {
			t.Errorf("script missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "dist-upgrade") {
		t.Error("a Debian guest job must not dist-upgrade")
	}
	p := job(func(j *Job) { j.Mode, j.RebootGap = Proxmox, 20*time.Minute }).Script()
	if !strings.Contains(p, "dist-upgrade") || strings.Contains(p, "systemctl reboot") {
		t.Errorf("Proxmox script must dist-upgrade and leave the reboot to its own timer:\n%s", p)
	}
	if strings.Contains(strings.ToLower(s), "password") || strings.Contains(strings.ToLower(s), "secret") {
		t.Error("a script must never mention credentials")
	}
}

// Run the generated command for real against stubbed systemd-run, and syntax-check every script.
func TestArmCommandRunsAndScriptsParse(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to write /run")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	stub := "#!/bin/sh\necho \"$@\" >> " + log + "\n"
	os.WriteFile(filepath.Join(dir, "systemd-run"), []byte(stub), 0o755)
	for _, j := range []Job{
		job(func(j *Job) { j.Compose = "/opt/x" }),
		job(func(j *Job) { j.Mode, j.RebootGap = Proxmox, 20*time.Minute }),
	} {
		j.ID = map[Mode]string{Debian: "d1d1d1d1", Proxmox: "e2e2e2e2"}[j.Mode]
		cmd := exec.Command("sh", "-c", j.ArmCommand())
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("arm command failed: %v %s", err, out)
		}
		for _, p := range []string{j.ScriptPath(), j.rebootScriptPath()} {
			if _, err := os.Stat(p); err != nil {
				if p == j.rebootScriptPath() && j.Mode == Debian {
					continue
				}
				t.Fatalf("script not written: %v", err)
			}
			if out, err := exec.Command("sh", "-n", p).CombinedOutput(); err != nil {
				t.Fatalf("%s has a syntax error: %s", p, out)
			}
			if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o700 {
				t.Errorf("%s mode %v, want 0700", p, fi.Mode().Perm())
			}
			defer os.Remove(p)
		}
		if out, err := exec.Command("sh", "-c", j.CancelCommand()).CombinedOutput(); err != nil {
			t.Fatalf("cancel: %v %s", err, out)
		}
	}
	b, _ := os.ReadFile(log)
	calls := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(calls) != 3 { // guest: 1, proxmox: 2
		t.Fatalf("expected 3 timers armed, got %d: %q", len(calls), calls)
	}
	if !strings.Contains(calls[0], "--on-active=1800s") || !strings.Contains(calls[2], "--on-active=3000s") {
		t.Errorf("unexpected delays: %q", calls)
	}
}

type fake struct {
	cmds []string
	out  map[string]string
	fail string
}

func (f *fake) Root(_ context.Context, cmd string) (string, error) {
	f.cmds = append(f.cmds, cmd)
	if f.fail != "" && strings.Contains(cmd, f.fail) {
		return "", errors.New("boom")
	}
	for k, v := range f.out {
		if strings.Contains(cmd, k) {
			return v, nil
		}
	}
	return "", nil
}
func (f *fake) Close() error { return nil }

func TestArmVerifiesTimerExists(t *testing.T) {
	j := job(nil)
	ok := &fake{out: map[string]string{"list-timers": "Sun 2026-12-07 01:00:00 UTC 29min - - updmon-ab12cd34.timer updmon-ab12cd34.service"}}
	if err := Arm(context.Background(), ok, j); err != nil {
		t.Fatal(err)
	}
	gone := &fake{} // arming "succeeds" but nothing is listed: must not report success
	if err := Arm(context.Background(), gone, j); err == nil {
		t.Fatal("Arm must fail when the timer is not listed afterwards")
	}
	if err := Arm(context.Background(), &fake{fail: "systemd-run"}, j); err == nil {
		t.Fatal("Arm must surface a failing command")
	}
}

func TestPreflight(t *testing.T) {
	ctx := context.Background()
	px := job(func(j *Job) { j.Mode, j.RebootGap = Proxmox, 20*time.Minute })
	f := &fake{out: map[string]string{"systemd-run >/dev/null": "ok\n", "grep -L": "/etc/pve/qemu-server/101.conf\n/etc/pve/lxc/204.conf\n"}}
	w, err := Preflight(ctx, f, px)
	if err != nil || len(w) != 1 || !strings.Contains(w[0], "101") || !strings.Contains(w[0], "204") {
		t.Fatalf("want a warning naming the guests without onboot, got %v %v", w, err)
	}
	if _, err := Preflight(ctx, &fake{}, px); err == nil {
		t.Fatal("no systemd-run must be an error")
	}
	dk := job(func(j *Job) { j.Compose = "/opt/x" })
	f = &fake{out: map[string]string{"systemd-run >/dev/null": "ok\n", "LiveRestoreEnabled": "false\n"}}
	if _, err := Preflight(ctx, f, dk); err == nil {
		t.Fatal("a missing compose folder must be an error")
	}
	f.out["[ -d"] = "yes\n"
	w, err = Preflight(ctx, f, dk)
	if err != nil || len(w) != 1 || !strings.Contains(w[0], "live-restore") {
		t.Fatalf("want live-restore warning, got %v %v", w, err)
	}
}

func TestPreflightBlamesSudoNotSystemdWhenProbeFails(t *testing.T) {
	_, err := Preflight(context.Background(), &fake{fail: "systemd-run"}, job(nil))
	if err == nil || !strings.Contains(err.Error(), "sudo") || strings.Contains(err.Error(), "no systemd-run") {
		t.Fatalf("a failing probe is a login or sudo problem, got %v", err)
	}
}
