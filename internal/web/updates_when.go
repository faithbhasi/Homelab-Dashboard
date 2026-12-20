package web

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// previewRun confirms a preview. The person chose when: now, at a time, or on a schedule. Running now
// needs only the session; arming for a time or scheduling needs the password and a fresh code. Before
// anything starts, Lighthouse pins the host key if it is not pinned yet (showing the fingerprint),
// signs in once to check the login, and shows any preflight warnings with a confirm box.
func (s *Server) previewRun(w http.ResponseWriter, r *http.Request, ses *Sess) {
	batch := r.PathValue("batch")
	js := s.batchJobs(batch, jobs.Preview)
	if len(js) == 0 {
		s.fail(w, r, ses, 404, "That preview is gone or was already started.")
		return
	}
	show := func(code int, msg string, extra map[string]any) {
		s.renderPreview(w, r, ses, batch, js, nil, msg, code, extra)
	}
	when := r.FormValue("when")
	switch when {
	case "", "now":
		when = "now"
		if code, msg := s.actUpdateNow(r, ses); code != 0 {
			show(code, msg, nil)
			return
		}
		if s.Sched.Engine.Current() != 0 {
			show(http.StatusConflict, sched.ErrBusyText, nil)
			return
		}
	case "at", "window":
		if code, msg := s.stepUp(r, ses, "update-"+when); code != 0 {
			show(code, msg, nil)
			return
		}
	default:
		show(400, "Choose when to update: now, at a time, or on a schedule.", nil)
		return
	}
	// the timing is validated before anything is touched
	var tm jobs.When
	var horizon time.Duration
	switch when {
	case "at":
		at, err := time.ParseInLocation("2006-01-02T15:04", strings.TrimSpace(r.FormValue("at")), time.Local)
		if err != nil || !at.After(time.Now().Add(time.Minute)) {
			show(400, "Choose a date and time in the future.", nil)
			return
		}
		tm = jobs.When{Mode: jobs.ModeAt, At: at}
		horizon = time.Until(at) + time.Hour
	case "window":
		w2, err := windowFromForm(r)
		if err != nil || w2.Days == 0 {
			show(400, "Choose at least one day, a start time and how late a run may start.", nil)
			return
		}
		tm = jobs.When{Mode: jobs.ModeWindow, Days: w2.Days, Start: w2.Start, Length: time.Duration(w2.Late) * time.Minute}
		if err := tm.Validate(); err != nil {
			show(400, err.Error(), nil)
			return
		}
	}
	creds := map[int64]bool{}
	seen := map[int64]bool{}
	var order []int64
	for _, j := range js {
		if !seen[j.TargetID] {
			seen[j.TargetID] = true
			order = append(order, j.TargetID)
		}
	}
	byTarget := map[int64][]*jobs.Job{}
	for _, j := range js {
		byTarget[j.TargetID] = append(byTarget[j.TargetID], j)
	}
	for _, tid := range order {
		tg, err := s.Store.Target(tid)
		if err != nil || !tg.Mode().AtLeast(jobs.TrustManual) {
			show(http.StatusForbidden, "Updates were switched off for a system since the preview. Nothing was started.", nil)
			return
		}
		if when == "window" && tg.Mode() != jobs.TrustScheduled {
			show(400, tg.Name+" is in "+tg.Mode().Label()+" mode. A schedule needs Scheduled mode (switch it in its update settings; that asks for your password and a code).", nil)
			return
		}
		if when == "window" {
			for _, j := range byTarget[tid] {
				if j.Kind == jobs.KindContainer && s.Store.ContainerPolicy(tid, j.Subject, j.P("image")) != jobs.PolicyAuto {
					show(400, j.Subject+" has the policy "+string(s.Store.ContainerPolicy(tid, j.Subject, j.P("image")))+". Only Auto containers are updated on a schedule: set it to Auto first (that asks for your password and a code).", nil)
					return
				}
			}
		}
		// the login: typed (kept in memory for this batch) or stored
		if tg.Mode() == jobs.TrustManual {
			suffix := "_" + strconv.FormatInt(tid, 10)
			if r.FormValue("ssh_user"+suffix) != "" {
				c, err := sshCredFrom(r, suffix)
				if err != nil {
					show(400, tg.Name+": "+err.Error()+" Nothing was started.", nil)
					return
				}
				ttl := 2 * time.Hour
				if horizon > ttl {
					ttl = horizon
				}
				if max, _ := strconv.Atoi(s.Store.Setting("arm_hours", "24")); when == "at" && horizon > time.Duration(max)*time.Hour {
					show(400, fmt.Sprintf("A login typed for a later run is held in memory, so it can wait at most %d hours (Settings). Choose an earlier time, or switch the system to Armed to store an encrypted login.", max), nil)
					secrets.Zero(c.Password)
					secrets.Zero(c.Key)
					secrets.Zero(c.Passphrase)
					return
				}
				blob := sched.EncodeCred(c)
				for _, j := range byTarget[tid] {
					s.Vault.Put(sched.JobKey(j.ID), blob, ttl)
				}
				secrets.Zero(blob)
				secrets.Zero(c.Password)
				secrets.Zero(c.Key)
				secrets.Zero(c.Passphrase)
			}
			for _, j := range byTarget[tid] {
				if !s.Vault.Has(sched.JobKey(j.ID)) {
					show(400, tg.Name+": type the SSH login for this update. Nothing was started.", nil)
					return
				}
			}
			creds[tid] = true
		} else if s.storedUser(tid) == "" {
			show(400, tg.Name+" is in "+tg.Mode().Label()+" mode but has no stored SSH login. Store one in its update settings. Nothing was started.", nil)
			return
		}
		// the host key: scan and pin it when it is not pinned yet, showing the fingerprint
		if _, _, err := sched.SSHEndpoint(tg); err != nil {
			addr := strings.TrimSpace(r.FormValue("addr_" + strconv.FormatInt(tid, 10)))
			if addr == "" {
				addr = strings.TrimSpace(tg.Config["patch_addr"])
			}
			if addr == "" || strings.ContainsAny(addr, " \t/'\"") {
				show(400, "Enter the IP address of "+tg.Name+" itself, for example 192.168.1.20. Nothing was started.", nil)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			pk, err := checks.ScanHostKey(ctx, hostPort(addr))
			cancel()
			if err != nil {
				show(400, scanErr(addr, err), nil)
				return
			}
			line, fpr := checks.HostKeyLine(pk)
			if r.FormValue("trust_"+strconv.FormatInt(tid, 10)) != fpr {
				show(200, "", map[string]any{"Scan": []scanNote{{TID: tid, Name: tg.Name, Addr: addr, Fingerprint: fpr}}})
				return
			}
			cfg := map[string]string{}
			for k, v := range tg.Config {
				cfg[k] = v
			}
			cfg["patch_addr"], cfg["patch_host_key"] = addr, line
			if cfg["patch_user"] == "" {
				cfg["patch_user"] = strings.TrimSpace(r.FormValue("ssh_user_" + strconv.FormatInt(tid, 10)))
			}
			if err := s.Store.UpdateTarget(tg.ID, tg.Name, cfg); err != nil {
				show(500, err.Error(), nil)
				return
			}
			s.Store.Audit(s.actor(ses), "access-saved", tg.Name+": "+addr+" host key pinned "+fpr)
		}
	}
	// preflight: sign in once and check what the update needs, so a wrong login or a missing piece is
	// found now and not half way through
	var warns []string
	for _, tid := range order {
		tg, _ := s.Store.Target(tid)
		addr, hk, err := sched.SSHEndpoint(tg)
		if err != nil {
			show(400, err.Error(), nil)
			return
		}
		j0 := byTarget[tid][0]
		cred, err := s.Sched.Login(j0, tg)
		if err != nil {
			show(400, tg.Name+": "+err.Error(), nil)
			return
		}
		typed := fmt.Sprintf("You typed user %q and a password of %d characters (a browser may have filled it in for you: check it is the SSH password, not your Lighthouse one).", cred.User, len(cred.Password))
		if len(cred.Password) == 0 {
			typed = fmt.Sprintf("You gave user %q and a private key.", cred.User)
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		ex, err := s.Sched.Dial(ctx, addr, hk, cred)
		secrets.Zero(cred.Password)
		secrets.Zero(cred.Key)
		secrets.Zero(cred.Passphrase)
		if err != nil {
			cancel()
			show(502, "Could not sign in to "+tg.Name+": "+err.Error()+" "+typed+" Nothing was started.", nil)
			return
		}
		for _, j := range byTarget[tid] {
			if j.Kind != jobs.KindOS {
				continue
			}
			p, perr := sched.PlanOS(tg, patch.Reboot(j.P("reboot")), j.P("job_id"))
			if perr != nil || p.Helper {
				continue
			}
			ws, werr := patch.Preflight(ctx, ex, p.Job)
			if werr != nil {
				ex.Close()
				cancel()
				show(502, tg.Name+": "+werr.Error()+" Nothing was started.", nil)
				return
			}
			for _, x := range ws {
				warns = append(warns, tg.Name+": "+x)
			}
		}
		ex.Close()
		cancel()
		if u := strings.TrimSpace(r.FormValue("ssh_user_" + strconv.FormatInt(tid, 10))); u != "" {
			s.Store.SetSetting("ssh_user:"+strconv.FormatInt(tid, 10), u) // prefilled next time; not a secret
		}
	}
	if len(warns) > 0 && r.FormValue("confirm_warn") != "1" {
		show(200, "", map[string]any{"Warns": warns})
		return
	}
	actor := s.actor(ses)
	switch when {
	case "now":
		var ids []int64
		for _, j := range js {
			ids = append(ids, j.ID)
		}
		s.Store.Audit(actor, "update-now", fmt.Sprintf("%d job(s) confirmed", len(ids)))
		go s.runBatch(ids, actor)
		redirect(w, r, "/jobs/"+strconv.FormatInt(ids[0], 10))
	default:
		for _, j := range js {
			tg, _ := s.Store.Target(j.TargetID)
			j.When, j.Trust = tm, tg.Mode()
			j.Guard = jobs.Guardrails{DiskCheck: true, HealthCheck: true, AutoRollback: true}
			if when == "window" {
				j.Params["by"] = "schedule"
			}
			if err := s.Sched.Engine.Arm(j, actor); err != nil {
				show(400, j.Name+": "+err.Error(), nil)
				return
			}
		}
		s.Store.SetSetting("preview_skips:"+batch, "")
		s.Store.Audit(actor, "update-"+when, fmt.Sprintf("%d job(s): %s", len(js), whenText(tm)))
		redirect(w, r, "/automation?view=updates")
	}
}

type scanNote struct {
	TID         int64
	Name, Addr  string
	Fingerprint string
}

var _ = store.CredAAD
var _ http.Handler
