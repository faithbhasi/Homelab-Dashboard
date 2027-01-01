package web

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
	"github.com/faithbhasi/lighthouse/internal/jobs"
	"github.com/faithbhasi/lighthouse/internal/patch"
	"github.com/faithbhasi/lighthouse/internal/sched"
	"github.com/faithbhasi/lighthouse/internal/secrets"
	"github.com/faithbhasi/lighthouse/internal/store"
)

// previewRun confirms the update dialog. The person ticked what to update and chose when: now, at a set
// time, or on a schedule. Each of those, and saving the login, has its own switch in Settings >
// Security. Before anything starts, Lighthouse pins the host key if it is not pinned yet (showing the
// fingerprint), signs in once to check the login, and shows any preflight warnings with a confirm box.
func (s *Server) previewRun(w http.ResponseWriter, r *http.Request, ses *Sess) {
	batch := r.PathValue("batch")
	all := s.batchJobs(batch, jobs.Preview)
	if len(all) == 0 {
		s.fail(w, r, ses, 404, "That update is gone or was already started.")
		return
	}
	for _, j := range all {
		s.rememberUser(j.TargetID, r.FormValue("ssh_user_"+itoa(j.TargetID)))
	}
	// what is ticked: a job that is not ticked is left out
	var js []*jobs.Job
	unticked := map[int64]bool{}
	for _, j := range all {
		// the dialog always sends the marker "incs"; a post without it is a plain "run what was previewed"
		if r.FormValue("incs") != "1" || r.FormValue("inc_"+strconv.FormatInt(j.ID, 10)) == "1" {
			js = append(js, j)
		} else {
			unticked[j.ID] = true
		}
	}
	show := func(code int, msg string, extra map[string]any) {
		if extra == nil {
			extra = map[string]any{}
		}
		extra["Unticked"] = unticked
		s.renderPreview(w, r, ses, batch, all, nil, msg, code, extra)
	}
	if len(js) == 0 {
		show(400, "Tick at least one thing to update.", nil)
		return
	}
	when, pressAgain := r.FormValue("when"), false
	remember := r.FormValue("remember") == "1"
	var tm jobs.When // the timing is validated before anything is touched
	switch {
	case r.FormValue("repeat") != "": // the New popup
		var err error
		if tm, err = formTiming(r, time.Now().Add(time.Minute)); err != nil {
			show(400, sentence(err.Error())+".", nil)
			return
		}
		when = map[jobs.Mode]string{jobs.ModeNow: "now", jobs.ModeAt: "at", jobs.ModeWindow: "window"}[tm.Mode]
	case when == "", when == "now":
		when = "now"
	case when == "at":
		at, err := formWhen(r, "at", time.Now().Add(time.Minute))
		if err != nil {
			show(400, "Choose a date and time in the future: "+err.Error()+".", nil)
			return
		}
		tm = jobs.When{Mode: jobs.ModeAt, At: at}
	default:
		show(400, "Choose when to update: now, at a set time, or on a schedule.", nil)
		return
	}
	asks := []string{map[string]string{"now": askUpdate, "at": askArm, "window": askSchedule}[when]}
	if remember {
		asks = append(asks, askSaveLogin)
	}
	for _, j := range js {
		if rb := j.P("reboot"); rb != "" && rb != string(patch.RebootNever) {
			asks = append(asks, askPower)
		}
	}
	// a code works once, so when the host key or a warning needs a second press, the first one still counts:
	// same session, same update, same kind of action, for five minutes
	proof, proofKey := strings.Join(asks, " "), "proof:"+batch+":"+ses.S.ID
	proven := s.Vault.With(proofKey, func(b []byte) error {
		if string(b) != proof {
			return errors.New("another action")
		}
		return nil
	}) == nil
	if s.asksAny(asks...) && !proven {
		defer func() {
			if pressAgain {
				s.Vault.Put(proofKey, []byte(proof), 5*time.Minute)
			}
		}()
	} else {
		asks = nil
	}
	if code, msg := s.guard(r, ses, "update-"+when, asks...); code != 0 {
		show(code, msg, nil)
		return
	}
	if when == "now" && s.Sched.Engine.Current() != 0 {
		show(http.StatusConflict, sched.ErrBusyText, nil)
		return
	}
	var horizon time.Duration
	if when == "at" {
		horizon = time.Until(tm.At) + time.Hour
	}
	seen := map[int64]bool{}
	var order []int64
	byTarget := map[int64][]*jobs.Job{}
	for _, j := range js {
		if !seen[j.TargetID] {
			seen[j.TargetID] = true
			order = append(order, j.TargetID)
		}
		byTarget[j.TargetID] = append(byTarget[j.TargetID], j)
	}
	typed := map[int64]*patch.Cred{} // logins typed in this form, to store when "remember" is ticked
	defer func() {
		for _, c := range typed {
			zeroCred(c)
		}
	}()
	var autoPolicy []policyItem
	for _, tid := range order {
		tg, err := s.Store.Target(tid)
		if err != nil || tg.NotifyOnly() {
			name := "A system"
			if tg != nil {
				name = tg.Name
			}
			show(http.StatusForbidden, name+" is locked to Notify only (or was removed) since the preview. Nothing was started. Unlock it in its update settings.", nil)
			return
		}
		suffix := "_" + strconv.FormatInt(tid, 10)
		hasOS := false
		for _, j := range byTarget[tid] {
			hasOS = hasOS || j.Kind == jobs.KindOS
		}
		if when == "window" {
			for _, j := range byTarget[tid] {
				if j.Kind != jobs.KindContainer {
					continue
				}
				switch s.Store.ContainerPolicy(tid, j.Subject, j.P("image")) {
				case jobs.PolicyNever:
					show(400, j.Subject+" has updates switched off, so it cannot be scheduled. Untick it, or allow updates for it first.", nil)
					return
				case jobs.PolicyManual:
					autoPolicy = append(autoPolicy, policyItem{tid, j.Subject}) // scheduling is the opt-in: the step-up above covers it
				}
			}
		}
		// the login: typed now (kept in memory for this batch) or stored
		haveTyped := r.FormValue("ssh_password"+suffix) != "" || r.FormValue("ssh_key"+suffix) != ""
		storedUser := s.storedUser(tid)
		if haveTyped {
			c, err := sshCredFrom(r, suffix)
			if err != nil {
				show(400, tg.Name+": "+err.Error()+" Nothing was started.", nil)
				return
			}
			ttl := 2 * time.Hour
			if horizon > ttl {
				ttl = horizon
			}
			if max, _ := strconv.Atoi(s.Store.Setting("arm_hours", "24")); when == "at" && !remember && storedUser == "" && horizon > time.Duration(max)*time.Hour {
				show(400, fmt.Sprintf("A login typed for a later run is held in memory, so it can wait at most %d hours (Settings). Choose an earlier time, or tick Save this login.", max), nil)
				zeroCred(&c)
				return
			}
			blob := sched.EncodeCred(c)
			for _, j := range byTarget[tid] {
				s.Vault.Put(sched.JobKey(j.ID), blob, ttl)
			}
			secrets.Zero(blob)
			typed[tid] = &c
		}
		if !haveTyped { // a login typed on an earlier press of this dialog is still held in memory
			held := true
			for _, j := range byTarget[tid] {
				held = held && s.Vault.Has(sched.JobKey(j.ID))
			}
			if held {
				s.Vault.With(sched.JobKey(byTarget[tid][0].ID), func(b []byte) error {
					c, e := sched.DecodeCred(b)
					if e == nil {
						typed[tid] = &c
					}
					return e
				})
				haveTyped = typed[tid] != nil
			}
		}
		switch {
		case remember && !haveTyped && storedUser == "":
			show(400, tg.Name+": type the SSH login to save. Nothing was started.", nil)
			return
		case when == "window" && !remember && storedUser == "":
			show(400, tg.Name+": a schedule runs by itself, so it needs a stored login. Type the login and tick Save this login. Nothing was started.", nil)
			return
		case !haveTyped && storedUser == "":
			show(400, tg.Name+": type the SSH login for this update. Nothing was started.", nil)
			return
		}
		// a stored login may run OS updates only through the helper script: without it the login is a root shell
		if hasOS && (remember || (!haveTyped && storedUser != "")) && !helperOK(tg) {
			show(400, tg.Name+": a saved login may not update the machine itself until saved updates are set up for it, under Credentials. For now, type the password below and leave Save this login unticked. Nothing was started.", nil)
			return
		}
		// the host key: scan and pin it when it is not pinned yet, showing the fingerprint
		if err := sched.Endpoint(tg); err != nil {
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
				pressAgain = true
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
	// a window job on a system with only a stored login must be able to read it
	for _, tid := range order {
		if when != "window" && !remember {
			break
		}
		if tg, err := s.Store.Target(tid); err == nil && !tg.Mode().AtLeast(jobs.TrustArmed) && typed[tid] == nil {
			show(400, tg.Name+": no stored login to use. Type the login and tick Save this login.", nil)
			return
		}
	}
	// preflight: sign in once and check what the update needs, so a wrong login or a missing piece is
	// found now and not half way through
	var warns []string
	for _, tid := range order {
		tg, _ := s.Store.Target(tid)
		if err := sched.Endpoint(tg); err != nil {
			show(400, err.Error(), nil)
			return
		}
		j0 := byTarget[tid][0]
		cred, err := s.loginFor(j0, tg, typed[tid])
		if err != nil {
			show(400, tg.Name+": "+err.Error(), nil)
			return
		}
		typedNote := fmt.Sprintf("You typed user %q and a password of %d characters (a browser may have filled it in for you: check it is the SSH password, not your Lighthouse one).", cred.User, len(cred.Password))
		if len(cred.Password) == 0 {
			typedNote = fmt.Sprintf("You gave user %q and a private key.", cred.User)
		}
		if tg.Kind == "homeassistant" || typed[tid] == nil {
			typedNote = ""
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		ex, err := s.Sched.Connect(ctx, tg, cred)
		zeroCred(&cred)
		if err != nil {
			cancel()
			if pw := (patch.ErrPassword{}); errors.As(err, &pw) {
				msg := fmt.Sprintf("%s refused the saved password of user %s. Type the right one below and tick Save this login.", tg.Name, pw.User)
				if c := typed[tid]; c != nil {
					msg = fmt.Sprintf("%s refused the password you typed for user %s (%d characters). Type the one you use to sign in to that machine, not the one for Lighthouse. Your browser may have filled in the wrong one.", tg.Name, pw.User, len(c.Password))
				}
				show(502, msg+" Nothing was started.", nil)
				return
			}
			show(502, "Could not sign in to "+tg.Name+": "+sched.Plain(err)+" "+typedNote+" Nothing was started.", nil)
			return
		}
		for _, j := range byTarget[tid] {
			if j.Kind != jobs.KindOS || tg.Kind == "homeassistant" {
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
				show(502, tg.Name+": "+sched.Plain(werr)+" Nothing was started.", nil)
				return
			}
			for _, x := range ws {
				warns = append(warns, tg.Name+": "+x)
			}
		}
		ex.Close()
		cancel()
	}
	if len(warns) > 0 && r.FormValue("confirm_warn") != "1" {
		pressAgain = true
		show(200, "", map[string]any{"Warns": warns})
		return
	}
	s.Vault.Wipe(proofKey)
	actor := s.actor(ses)
	// everything checked out: now change things. Unticked jobs are closed, a remembered login is stored
	for _, j := range all {
		if unticked[j.ID] {
			s.Sched.Engine.Cancel(j, actor, "Left out of this update.")
			s.Vault.Wipe(sched.JobKey(j.ID))
		}
	}
	if remember {
		for _, tid := range order {
			c := typed[tid]
			if c == nil {
				continue
			}
			tg, err := s.Store.Target(tid)
			if err == nil {
				err = s.saveLogin(actor, tg, *c)
			}
			if err != nil {
				show(500, err.Error(), nil)
				return
			}
			to := jobs.TrustArmed
			if when == "window" {
				to = jobs.TrustScheduled
			}
			if tg, err := s.Store.Target(tid); err == nil && !tg.Mode().AtLeast(to) {
				s.Store.SetMode(tid, to)
			}
		}
	} else if when == "window" {
		for _, tid := range order {
			if tg, err := s.Store.Target(tid); err == nil && !tg.Mode().AtLeast(jobs.TrustScheduled) {
				s.Store.SetMode(tid, jobs.TrustScheduled)
			}
		}
	}
	for _, it := range autoPolicy {
		s.Store.SetContainerPolicy(it.TID, it.Name, jobs.PolicyAuto)
		s.Store.Audit(actor, "policy-change", fmt.Sprintf("%s on %s: auto (scheduled from the update dialog)", it.Name, s.targetNames()[it.TID]))
	}
	switch when {
	case "now":
		if n := s.startNow(js, actor); n > 0 {
			s.Store.Audit(actor, "update-now", fmt.Sprintf("%d job(s) confirmed", n))
		}
		redirect(w, r, "/updates/"+batch)
	default:
		var names []string
		for _, j := range js {
			names = append(names, j.Name)
			tg, _ := s.Store.Target(j.TargetID)
			j.When, j.Trust = tm, tg.Mode()
			if when == "at" && !remember && typed[tg.ID] != nil {
				j.Trust = jobs.TrustManual // its login waits in memory
			}
			j.Guard = jobs.Guardrails{DiskCheck: true, HealthCheck: true, AutoRollback: true}
			if when == "window" {
				j.Params["by"] = "schedule"
				if tg.Kind == "homeassistant" { // each run takes what waits then, not today's list
					all, _ := sched.PlanSystem(tg, patch.RebootNever, "", nil)
					maps.Copy(j.Params, all)
				}
			}
			if when == "window" || remember {
				s.Vault.Wipe(sched.JobKey(j.ID)) // the login is stored, sealed: nothing typed stays in memory
			}
			if err := s.Sched.Engine.Arm(j, actor); errors.Is(err, jobs.ErrChanged) {
				continue // a second press: the first one did it
			} else if err != nil {
				show(400, j.Name+": "+err.Error(), nil)
				return
			}
		}
		s.Store.SetSetting("preview_skips:"+batch, "")
		s.Store.Audit(actor, "update-"+when, clipRunes(strings.Join(names, ", "), 300)+": "+whenText(tm))
		redirect(w, r, "/updates/"+batch)
	}
}

// loginFor is the login to try for a job in the preflight: the one just typed, or the stored one.
func (s *Server) loginFor(j *jobs.Job, tg *store.Target, typed *patch.Cred) (patch.Cred, error) {
	if typed != nil {
		return copyCred(*typed), nil
	}
	return s.Sched.Login(j, tg)
}

type scanNote struct {
	TID         int64
	Name, Addr  string
	Fingerprint string
}

var _ = store.CredAAD
var _ http.Handler
