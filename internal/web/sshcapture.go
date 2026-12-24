package web

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
	"github.com/faithbhasi/homelab-dashboard/internal/updater"
)

// captureSSH remembers where to connect for updates when a system is added, using addresses Lighthouse
// already knows, so the update dialog never has to ask. A Linux system already has its host key pinned
// (the person confirmed its fingerprint when adding it), so it is reused. For the others the address is
// guessed from the system's own address, its host key is read, and the key is only a candidate: the
// update dialog shows its fingerprint and pins it when the person confirms. A Docker system whose
// address is a bare container name (a socket proxy) has no machine address, so nothing is guessed.
func (s *Server) captureSSH(id int64) {
	t, err := s.Store.Target(id)
	if err != nil || !patchable[t.Kind] || t.Kind == "homeassistant" || t.Config["patch_addr"] != "" {
		return
	}
	cfg := map[string]string{}
	for k, v := range t.Config {
		cfg[k] = v
	}
	if t.Kind == "linux" && cfg["addr"] != "" && cfg["host_key"] != "" {
		cfg["patch_addr"], cfg["patch_host_key"] = cfg["addr"], cfg["host_key"]
		s.Store.UpdateTargetIf(t, t.Name, cfg) // not if the system was deleted and its id reused while this ran
		return
	}
	addr := guessAddr(t)
	if addr == "" || strings.ContainsAny(addr, " \t/'\"") {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	pk, err := checks.ScanHostKey(ctx, hostPort(addr))
	if err != nil {
		return // the dialog asks for the address when it is needed
	}
	line, _ := checks.HostKeyLine(pk)
	cfg["patch_addr"], cfg["ssh_cand_key"] = addr, line
	s.Store.UpdateTargetIf(t, t.Name, cfg) // not if the system was deleted and its id reused while this ran
}

// previewTest is the dialog's Test connection button. For each system it checks, one at a time and
// stopping at the first failure: that there is an address, that the machine's host key is the pinned one,
// that the login is accepted, and that it can run a command as root (sudo).
func (s *Server) previewTest(w http.ResponseWriter, r *http.Request, ses *Sess) {
	batch := r.PathValue("batch")
	all := s.batchJobs(batch, jobs.Preview)
	if len(all) == 0 {
		s.fail(w, r, ses, 404, "That update is gone or was already started.")
		return
	}
	if code, msg := s.act(r, ses); code != 0 {
		s.renderPreview(w, r, ses, batch, all, nil, msg, code)
		return
	}
	var lines []string
	seen := map[int64]bool{}
	for _, j := range all {
		if seen[j.TargetID] {
			continue
		}
		seen[j.TargetID] = true
		s.rememberUser(j.TargetID, r.FormValue("ssh_user_"+itoa(j.TargetID)))
		tg, err := s.Store.Target(j.TargetID)
		if err != nil {
			continue
		}
		lines = append(lines, s.testConnection(r, j, tg)...)
	}
	s.renderPreview(w, r, ses, batch, all, nil, "", 200, map[string]any{"TestLines": lines})
}

// testConnection runs the four checks for one system and returns what it found.
func (s *Server) testConnection(r *http.Request, j *jobs.Job, tg *store.Target) []string {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	return s.tryLogin(ctx, tg, func() (patch.Cred, error) {
		suffix := "_" + itoa(tg.ID)
		if r.FormValue("ssh_password"+suffix) != "" || r.FormValue("ssh_key"+suffix) != "" {
			return sshCredFrom(r, suffix)
		}
		c, err := s.loginFor(j, tg, nil)
		if err != nil {
			err = errString("no login to try: type the SSH user and password above, or store a login.")
		}
		return c, err
	})
}

// tryLogin runs the four checks with the login that login returns, which it zeroes.
func (s *Server) tryLogin(ctx context.Context, tg *store.Target, login func() (patch.Cred, error)) []string {
	name := tg.Name + ": "
	if tg.Kind == "homeassistant" {
		cred, err := login()
		if err == nil {
			_, err = s.Sched.Connect(ctx, tg, cred)
			zeroCred(&cred)
		}
		if err != nil {
			return []string{"✗ " + name + err.Error()}
		}
		return []string{"✓ " + name + "Home Assistant accepts the update token"}
	}
	addr, hk, err := sched.SSHEndpoint(tg)
	if err != nil {
		// no pinned key yet: say whether an address exists and what to do
		a := strings.TrimSpace(tg.Config["patch_addr"])
		if a == "" {
			return []string{"✗ " + name + "no address yet. Enter the IP address of the machine itself in the box above."}
		}
		return []string{"✓ " + name + "address " + a, "✗ " + name + "its host key is not pinned yet. Press Confirm and approve the fingerprint, or scan it in the update settings."}
	}
	out := []string{"✓ " + name + "address " + addr}
	pk, err := checks.ScanHostKey(ctx, addr)
	if err != nil {
		return append(out, "✗ "+name+"could not reach the machine: "+sched.Plain(err))
	}
	if string(pk.Marshal()) != string(hk.Marshal()) {
		return append(out, "✗ "+name+sched.Plain(errString("ssh: host key mismatch")))
	}
	_, fpr := checks.HostKeyLine(pk)
	out = append(out, "✓ "+name+"host key matches the pinned one ("+fpr+")")
	cred, err := login()
	if err != nil {
		return append(out, "✗ "+name+err.Error())
	}
	root := cred.User == "root"
	ex, err := s.Sched.Dial(ctx, addr, hk, cred)
	zeroCred(&cred)
	if err != nil {
		return append(out, "✗ "+name+"login: "+sched.Plain(err))
	}
	defer ex.Close()
	out = append(out, "✓ "+name+"login accepted")
	if tg.Config["helper"] == "1" && !root { // its sudo rule allows the helper and nothing like a shell
		if _, err := patch.Run(ctx, ex, false, "sudo", "-n", "-l", updater.HelperPath, "x"); err == nil {
			return append(out, "✓ "+name+"may run the helper")
		}
	}
	if got, err := ex.Root(ctx, "id -u"); err != nil {
		return append(out, "✗ "+name+"sudo: "+sched.Plain(err))
	} else if strings.TrimSpace(got) != "0" {
		return append(out, "✗ "+name+"sudo did not give root (it answered "+strings.TrimSpace(got)+"). Add the sudoers rule shown in the system's update settings.")
	}
	return append(out, "✓ "+name+"sudo works")
}
