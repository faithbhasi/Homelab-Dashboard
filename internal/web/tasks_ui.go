package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Scheduled tasks. Creating one (or arming a Proxmox one) asks for the signed-in person's password and
// a fresh authenticator code, because it authorises Lighthouse to act later without being asked.
// Docker tasks need no stored credential. Proxmox tasks hold a typed token in memory only, for a number
// of days chosen when arming; a restart of Lighthouse or its expiry pauses them until they are armed again.

func (s *Server) registerTaskRoutes() {
	s.mux.HandleFunc("GET /automation", s.protected(s.tasksPage))
	s.mux.HandleFunc("POST /schedules", s.protected(s.taskCreate))
	s.mux.HandleFunc("POST /schedules/storage", s.protected(s.taskStorage))
	s.mux.HandleFunc("POST /schedules/{id}/arm", s.protected(s.taskArm))
	s.mux.HandleFunc("POST /schedules/{id}/pause", s.protected(s.taskPause))
	s.mux.HandleFunc("POST /schedules/{id}/resume", s.protected(s.taskResume))
	s.mux.HandleFunc("POST /schedules/{id}/delete", s.protected(s.taskDelete))
	s.mux.HandleFunc("POST /schedules/{id}/run", s.protected(s.taskRunNow))
}

type subjectOpt struct{ Value, Label, Kind string }

type taskRow struct {
	T      *store.Task
	System string
	Armed  bool
	Stored bool
	User   string // the SSH user typed last for its system
}

var dayNames = []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}

// renderAutomation draws the Automation page: Updates, Armed & schedules, Jobs, Scripts. The task and script
// handlers all answer here, so an error shows up wherever the form was posted.
func (s *Server) renderAutomation(w http.ResponseWriter, r *http.Request, ses *Sess, errMsg string, status int) {
	q := r.URL.Query()
	view := oneOf(q.Get("view"), []string{"updates", "schedules", "jobs", "scripts"}, "updates")
	f := oneOf(q.Get("f"), autoKeys(autoFilters[view]), "all")
	srt := oneOf(q.Get("sort"), autoKeys(autoSorts), "next")
	data := map[string]any{"Title": "Automation", "Flash": flashFrom(r), "Error": errMsg, "View": view, "F": f, "Sort": srt, "Filters": autoFilters[view], "AutoSorts": autoSorts,
		"HoldDays": s.holdDays(), "SSO": strings.HasPrefix(ses.User.Name, "oidc:")}
	switch view {
	case "updates":
		data["Upd"], data["Counts"] = s.updateRows(f)
	case "schedules":
		tasks, _ := s.Store.Tasks()
		names, stored := s.targetNames(), s.Store.TasksWithCred()
		var rows []taskRow
		for _, t := range tasks {
			row := taskRow{T: t, System: names[t.TargetID], Stored: stored[t.ID], User: s.lastUser(t.TargetID)}
			if t.Kind == "guest" || t.Kind == "script" {
				row.Armed = s.Vault.Has(sched.VaultKey(t.ID)) || t.Kind == "script" && s.storedUser(t.TargetID) != ""
			}
			rows = append(rows, row)
		}
		data["Rows"], data["Items"] = rows, filterAuto(append(s.armedItems(), s.autoItems(rows)...), f, srt)
	case "jobs":
		rows, live := s.jobTable(f)
		data["JobRows"] = rows
		if live {
			data["Refresh"] = true
		}
	case "scripts":
		data["Scripts"] = s.scriptRows()
	}
	s.render(w, r, ses, "automation", status, data)
}

func (s *Server) tasksPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.renderAutomation(w, r, ses, "", 200)
}

// confirm is guard, answering on the Automation page. On failure it has already answered the request.
func (s *Server) confirm(w http.ResponseWriter, r *http.Request, ses *Sess, what string, asks ...string) bool {
	if code, msg := s.guard(r, ses, what, asks...); code != 0 {
		s.renderAutomation(w, r, ses, msg, code)
		return false
	}
	return true
}

// taskAsks are the switches a scheduled task falls under: its own kind, plus any the caller names.
func taskAsks(t *store.Task, more ...string) []string {
	if t.Kind == "script" {
		return append(more, askScript)
	}
	return powerAsk(t.Action, more...)
}

func parseDays(r *http.Request) int {
	d := 0
	for _, v := range r.Form["day"] {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 6 {
			d |= 1 << uint(n)
		}
	}
	return d
}

func clean(v string, n int) string {
	v = strings.TrimSpace(v)
	if len(v) > n {
		v = v[:n]
	}
	return v
}

// armCredential reads the typed token and the validity in days. ok is false when it answered the request.
func (s *Server) armCredential(w http.ResponseWriter, r *http.Request, ses *Sess, kind string) (cred string, ttl time.Duration, ok bool) {
	if kind == "script" {
		c, err := sshCredFromForm(r)
		if err != nil {
			s.renderAutomation(w, r, ses, err.Error()+" Nothing was changed.", 400)
			return "", 0, false
		}
		days, _ := strconv.Atoi(r.FormValue("valid_days"))
		if days < 1 || days > 30 {
			days = s.holdDays()
		}
		b := sched.EncodeCred(c)
		zeroCred(&c)
		return string(b), time.Duration(days) * 24 * time.Hour, true
	}
	id, sec := strings.TrimSpace(r.FormValue("token_id")), strings.TrimSpace(r.FormValue("token_secret"))
	days, _ := strconv.Atoi(r.FormValue("valid_days"))
	if id == "" || sec == "" || strings.ContainsAny(id+sec, "\n\r") {
		s.renderAutomation(w, r, ses, "Type the Proxmox API token ID and secret this task will use. Nothing was changed.", 400)
		return "", 0, false
	}
	if days < 1 || days > 30 {
		days = s.holdDays()
	}
	return id + "\n" + sec, time.Duration(days) * 24 * time.Hour, true
}

// taskCreate starts a restart, stop, start or script now, or puts it on the schedule.
func (s *Server) taskCreate(w http.ResponseWriter, r *http.Request, ses *Sess) {
	bad := func(code int, msg string) { s.renderAutomation(w, r, ses, msg, code) }
	t, tg, msg, code := s.taskFromForm(r)
	if msg != "" {
		bad(code, msg)
		return
	}
	var err error
	if t.When, err = formTiming(r, time.Now()); err != nil {
		bad(400, sentence(err.Error())+". Nothing was changed.")
		return
	}
	now := t.When.Mode == jobs.ModeNow
	t.Name = orStr(clean(r.FormValue("name"), 60), t.Label)
	asks, what := taskAsks(t), "task-run"
	if !now {
		asks, what = append(asks, askSchedule), "task-create"
	}
	s.rememberUser(tg.ID, r.FormValue("ssh_user"))
	saved := t.Kind == "script" && s.storedUser(tg.ID) != "" && r.FormValue("ssh_password") == "" && r.FormValue("ssh_key") == ""
	if saved {
		r.Form.Del("remember") // nothing was typed, so there is nothing to save
	}
	asks = saveAsk(r, asks...)
	if !s.confirm(w, r, ses, what, asks...) {
		return
	}
	var cred string
	var ttl time.Duration
	if t.Kind == "guest" || t.Kind == "script" && !saved {
		var ok bool
		if cred, ttl, ok = s.armCredential(w, r, ses, t.Kind); !ok {
			return
		}
	}
	if t.Kind == "script" && cred != "" && r.FormValue("remember") == "1" { // saved for the system, not for this one schedule
		c, err := sched.DecodeCred([]byte(cred))
		if err == nil {
			err = s.saveLogin(s.actor(ses), tg, c)
		}
		if err != nil {
			bad(400, err.Error())
			return
		}
		cred = ""
	}
	if t.Kind == "guest" {
		s.Store.SetSetting("token_id:"+itoa(tg.ID), strings.TrimSpace(r.FormValue("token_id"))) // filled in next time; not a secret
	}
	actor := s.actor(ses)
	if now {
		j := &jobs.Job{Name: t.Name, Kind: jobs.Kind(t.Kind), TargetID: t.TargetID, Action: t.Action, Subject: t.Subject, Node: t.Node, CType: t.CType, Label: t.Label,
			Trust: jobs.TrustNotify, State: jobs.Preview, Actor: actor, Batch: newBatch(), When: t.When, Params: map[string]string{}}
		if err := s.Store.SaveJob(j); err != nil {
			bad(500, err.Error())
			return
		}
		if cred != "" {
			s.Vault.Put(sched.VaultKey(j.ID), []byte(cred), 2*time.Hour)
		}
		s.Store.Audit(actor, "task-run", t.Label)
		go s.runBatch([]int64{j.ID}, actor)
		redirect(w, r, "/updates/"+j.Batch)
		return
	}
	t.Next = t.When.Next(time.Now())
	id, err := s.Store.CreateTask(t)
	if err != nil {
		bad(400, err.Error())
		return
	}
	s.Store.ProveTask(id, actor, s.asksAny(asks...)) // confirm above let it through
	if cred != "" {
		if t.When.Mode == jobs.ModeAt {
			ttl = max(ttl, time.Until(t.When.At)+time.Hour)
		}
		s.Vault.Put(sched.VaultKey(id), []byte(cred), ttl)
		s.keepCred(r, id, cred)
	}
	s.Store.Audit(actor, "task-create", t.Label+" "+t.When.Text())
	redirect(w, r, "/automation?view=schedules&m="+flashCode("task-created"))
}

func (s *Server) loadTask(w http.ResponseWriter, r *http.Request, ses *Sess) *store.Task {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	t, err := s.Store.Task(id)
	if err != nil {
		s.fail(w, r, ses, 404, "No such scheduled task.")
		return nil
	}
	return t
}

// saveAsk adds the switch for saving a login when the person ticked that box.
func saveAsk(r *http.Request, asks ...string) []string {
	if r.FormValue("remember") == "1" {
		asks = append(asks, askSaveLogin)
	}
	return asks
}

func (s *Server) taskArm(w http.ResponseWriter, r *http.Request, ses *Sess) {
	t := s.loadTask(w, r, ses)
	if t == nil {
		return
	}
	if t.Kind != "guest" && t.Kind != "script" {
		s.fail(w, r, ses, 400, "Only Proxmox and script tasks need a credential.")
		return
	}
	s.rememberUser(t.TargetID, r.FormValue("ssh_user"))
	if !s.confirm(w, r, ses, "task-arm", saveAsk(r, taskAsks(t, askSchedule)...)...) {
		return
	}
	cred, ttl, ok := s.armCredential(w, r, ses, t.Kind)
	if !ok {
		return
	}
	s.Vault.Put(sched.VaultKey(t.ID), []byte(cred), ttl)
	s.keepCred(r, t.ID, cred)
	s.Store.Audit(s.actor(ses), "task-arm", t.Name)
	redirect(w, r, "/automation?view=schedules&m="+flashCode("task-armed"))
}

func (s *Server) taskPause(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if t := s.loadTask(w, r, ses); t != nil && s.confirm(w, r, ses, "task-pause") {
		s.Store.SetTaskEnabled(t.ID, false, time.Time{})
		s.Store.Audit(s.actor(ses), "task-pause", t.Name)
		redirect(w, r, "/automation?view=schedules&m="+flashCode("task-paused"))
	}
}

func (s *Server) taskResume(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if t := s.loadTask(w, r, ses); t != nil && s.confirm(w, r, ses, "task-resume", taskAsks(t, askSchedule)...) {
		if t.When.Mode == jobs.ModeAt && !t.When.At.After(time.Now()) {
			s.renderAutomation(w, r, ses, "Its time has passed. Remove it and set it up again.", 400)
			return
		}
		s.Store.SetTaskEnabled(t.ID, true, t.When.Next(time.Now()))
		s.Store.Audit(s.actor(ses), "task-resume", t.Name)
		redirect(w, r, "/automation?view=schedules&m="+flashCode("task-resumed"))
	}
}

func (s *Server) taskDelete(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if t := s.loadTask(w, r, ses); t != nil && s.confirm(w, r, ses, "task-delete") {
		s.Vault.Wipe(sched.VaultKey(t.ID))
		s.Store.DeleteTask(t.ID)
		s.Store.Audit(s.actor(ses), "task-delete", t.Name)
		redirect(w, r, "/automation?view=schedules&m="+flashCode("task-deleted"))
	}
}

// taskRunNow runs a task once, now. What it does decides which switch it falls under.
func (s *Server) taskRunNow(w http.ResponseWriter, r *http.Request, ses *Sess) {
	t := s.loadTask(w, r, ses)
	if t == nil {
		return
	}
	if !s.confirm(w, r, ses, "task-run", taskAsks(t)...) {
		return
	}
	if err := s.Sched.Engine.Run(r.Context(), t.ID, s.actor(ses)); err != nil {
		s.renderAutomation(w, r, ses, "Could not run it: "+err.Error(), 409)
		return
	}
	j, err := s.Store.Job(t.ID)
	if err != nil || !j.LastOK {
		msg := "the job was not found"
		if err == nil {
			msg = j.LastMsg
		}
		s.Store.Audit(s.actor(ses), "task-run-failed", t.Label+": "+msg)
		s.renderAutomation(w, r, ses, "Could not run it: "+msg, 502)
		return
	}
	s.Store.Audit(s.actor(ses), "task-run", t.Label+": "+j.LastMsg)
	redirect(w, r, "/automation?view=schedules&m="+flashCode("task-ran"))
}

// keepCred stores an encrypted copy of what a task signs in with, but only when the person ticked "Save this
// login" or switched it on for every task. The default is memory only.
func (s *Server) keepCred(r *http.Request, id int64, cred string) {
	if r.FormValue("remember") != "1" && s.Store.Setting(sched.SettingStoreCred, "0") != "1" {
		return
	}
	s.Store.SetTaskCred(id, s.Box.Seal([]byte(cred), store.TaskCredAAD(id)))
}

// taskStorage switches "keep the Proxmox token encrypted so tasks survive a restart" on or off.
// Switching it off erases every stored token at once.
func (s *Server) taskStorage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if r.FormValue("store") == "on" {
		if !s.confirm(w, r, ses, "task-storage-on", askSaveLogin) {
			return
		}
		s.Store.SetSetting(sched.SettingStoreCred, "1")
		s.Store.Audit(s.actor(ses), "task-storage-on", "Proxmox task tokens will be kept encrypted when armed")
		redirect(w, r, "/automation?view=schedules&m="+flashCode("task-storage-on"))
		return
	}
	if !s.confirm(w, r, ses, "task-storage-off") {
		return
	}
	s.Store.SetSetting(sched.SettingStoreCred, "0")
	s.Store.ClearTaskCreds()
	s.Store.Audit(s.actor(ses), "task-storage-off", "stored task tokens erased")
	redirect(w, r, "/automation?view=schedules&m="+flashCode("task-storage-off"))
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

type optGroup struct {
	System string
	Opts   []subjectOpt
	Err    string
}

// scheduleGroups lists what can be scheduled: only systems whose opt-in is on, plus every saved script on
// every system that can run one.
func (s *Server) scheduleGroups(rctx context.Context) []optGroup {
	// what can be scheduled: only systems whose opt-in is on
	var groups []optGroup
	for _, t := range s.controlTargets() {
		g := optGroup{System: t.Name}
		ctx, cancel := context.WithTimeout(rctx, 15*time.Second)
		items, err := checks.DockerContainers(ctx, dockerClient(), t.Config["url"])
		cancel()
		if err != nil {
			g.Err = err.Error()
		}
		for _, c := range items {
			if !isSelf(c) && !isProxy(c) {
				g.Opts = append(g.Opts, subjectOpt{Value: "d|" + strconv.FormatInt(t.ID, 10) + "|" + c.Name, Label: c.Name, Kind: "Container"})
			}
		}
		groups = append(groups, g)
	}
	for _, t := range s.guestTargets() {
		g := optGroup{System: t.Name}
		ctx, cancel := context.WithTimeout(rctx, 15*time.Second)
		items, err := s.guestList(ctx, t)
		cancel()
		if err != nil {
			g.Err = err.Error()
		}
		for _, gu := range items {
			if gu.Template {
				continue
			}
			k := "VM"
			if gu.Type == "lxc" {
				k = "LXC"
			}
			g.Opts = append(g.Opts, subjectOpt{Value: "g|" + strconv.FormatInt(t.ID, 10) + "|" + gu.Node + "|" + gu.Type + "|" + strconv.Itoa(gu.VMID),
				Label: gu.Name + " (" + strconv.Itoa(gu.VMID) + ")", Kind: k})
		}
		groups = append(groups, g)
	}
	scripts, _ := s.Store.Scripts()
	if len(scripts) > 0 {
		for _, t := range s.scriptSystems() {
			g := optGroup{System: t.Name + " (scripts)"}
			for _, sc := range scripts {
				g.Opts = append(g.Opts, subjectOpt{Value: "s|" + strconv.FormatInt(sc.ID, 10) + "|" + strconv.FormatInt(t.ID, 10), Label: sc.Name, Kind: "Script"})
			}
			groups = append(groups, g)
		}
	}
	return groups
}
