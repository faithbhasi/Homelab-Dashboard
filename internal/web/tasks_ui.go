package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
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
	T        *store.Task
	System   string
	Armed    bool
	Until    time.Time
	Stored   bool
	DaysText string
}

var dayNames = []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}

// renderAutomation draws the one Automation page: scheduled tasks and saved scripts together.
// The task and script handlers all answer here, so an error shows up wherever the form was posted.
func (s *Server) renderAutomation(w http.ResponseWriter, r *http.Request, ses *Sess, errMsg string, status int) {
	tasks, _ := s.Store.Tasks()
	names := map[int64]string{}
	ts, _ := s.Store.Targets()
	for _, t := range ts {
		names[t.ID] = t.Name
	}
	stored := s.Store.TasksWithCred()
	var rows []taskRow
	for _, t := range tasks {
		row := taskRow{T: t, System: names[t.TargetID], DaysText: daysText(t.Days), Stored: stored[t.ID]}
		if t.Kind == "guest" || t.Kind == "script" {
			row.Armed = s.Vault.Has(sched.VaultKey(t.ID))
			row.Until = s.Vault.Expires(sched.VaultKey(t.ID))
		}
		rows = append(rows, row)
	}
	groups := s.scheduleGroups(r.Context())
	data := s.scriptData()
	// three views: Schedules, Scripts & patching, Jobs. The old names still work as links.
	q := r.URL.Query()
	view := "scripts" // Scripts & patching is where /automation lands
	switch q.Get("view") {
	case "schedules":
		view = "schedules"
	case "jobs":
		view = "jobs"
	}
	filters := autoFilters[view]
	f := oneOf(q.Get("f"), autoKeys(filters), "all")
	srt := oneOf(q.Get("sort"), autoKeys(autoSorts), "next")
	aq := strings.TrimSpace(q.Get("q"))
	sr, _ := data["ScriptRows"].([]scriptRow)
	all := s.autoItems(rows, sr)
	switch view {
	case "schedules":
		all = append(s.armedItems(), keepKind(all, "schedule")...)
		data["Items"] = filterAuto(all, f, srt, aq)
	case "scripts":
		for k, v := range s.updatesData(r, f, aq) {
			data[k] = v
		}
		data["Items"] = filterAuto(keepKind(all, "script"), "all", "name", aq)
		data["ShowScripts"] = f == "all" || f == "scripts" || f == "failed"
		data["ShowPatching"] = f != "scripts"
		if f == "failed" {
			data["Items"] = filterAuto(keepKind(all, "script"), "failed", "name", aq)
		}
	case "jobs":
		data["JobRows"], data["Refresh"] = s.jobTable(f)
	}
	data["F"], data["Sort"], data["AQ"], data["Filters"], data["AutoSorts"] = f, srt, aq, filters, autoSorts
	data["View"] = view
	data["HoldDays"] = s.holdDays()
	data["SV"] = map[string]any{"Views": s.viewsFor("/automation"), "CurQ": r.URL.RawQuery, "ViewPath": "/automation"}
	for k, v := range map[string]any{
		"Title": "Automation", "Rows": rows, "Groups": groups, "Flash": flashFrom(r), "Error": errMsg,
		"Local": !strings.HasPrefix(ses.User.Name, "oidc:"), "Days": dayNames, "Max": store.MaxTasks, "StoreCred": s.Store.Setting(sched.SettingStoreCred, "0") == "1",
	} {
		data[k] = v
	}
	if running, _ := data["Refresh"].(bool); !running {
		delete(data, "Refresh")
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

func validHHMM(v string) bool {
	t, err := time.Parse("15:04", v)
	return err == nil && t.Format("15:04") == v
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

func (s *Server) taskCreate(w http.ResponseWriter, r *http.Request, ses *Sess) {
	r.ParseForm()
	name, at, days := clean(r.FormValue("name"), 60), r.FormValue("at"), parseDays(r)
	parts := strings.Split(r.FormValue("subject"), "|")
	action := r.FormValue("action")
	t := &store.Task{Name: name, At: at, Days: days, Action: action}
	var tg *store.Target
	switch {
	case len(parts) == 3 && parts[0] == "d":
		t.Kind, t.Subject = "docker", parts[2]
		t.TargetID, _ = strconv.ParseInt(parts[1], 10, 64)
		if !sched.DockerActions[action] {
			s.renderAutomation(w, r, ses, "Containers can be restarted, started or stopped on a schedule.", 400)
			return
		}
	case len(parts) == 5 && parts[0] == "g" && (parts[3] == "qemu" || parts[3] == "lxc"):
		t.Kind, t.Node, t.CType, t.Subject = "guest", parts[2], parts[3], parts[4]
		t.TargetID, _ = strconv.ParseInt(parts[1], 10, 64)
		if n, _ := strconv.Atoi(parts[4]); n <= 0 || !sched.GuestActions[action] {
			s.renderAutomation(w, r, ses, "VMs and LXCs can be started, shut down or rebooted on a schedule.", 400)
			return
		}
	case len(parts) == 3 && parts[0] == "s" && action == "run":
		t.Kind, t.Subject, t.Action = "script", parts[1], "run"
		t.TargetID, _ = strconv.ParseInt(parts[2], 10, 64)
	default:
		s.renderAutomation(w, r, ses, "Choose what to act on.", 400)
		return
	}
	tg, err := s.Store.Target(t.TargetID)
	if t.Kind == "script" {
		sid, _ := strconv.ParseInt(t.Subject, 10, 64)
		sc, serr := s.Store.Script(sid)
		if err != nil || serr != nil {
			s.renderAutomation(w, r, ses, "That script or system no longer exists.", 404)
			return
		}
		if _, _, e := sched.ScriptEndpoint(tg); e != nil {
			s.renderAutomation(w, r, ses, e.Error(), 403)
			return
		}
		t.Label = sc.Name + " on " + tg.Name
	} else if want := map[string]string{"docker": "docker", "guest": "proxmox"}[t.Kind]; err != nil || tg.Kind != want || tg.Config["control"] != "1" {
		s.renderAutomation(w, r, ses, "That system does not have its power or start-and-stop option switched on.", 403)
		return
	}
	if name == "" || days == 0 || !validHHMM(at) {
		s.renderAutomation(w, r, ses, "Give the task a name, at least one day and a time like 03:00. Nothing was changed.", 400)
		return
	}
	if !s.confirm(w, r, ses, "task-create", taskAsks(t, askSchedule)...) {
		return
	}
	var cred string
	var ttl time.Duration
	if t.Kind == "guest" || t.Kind == "script" {
		var ok bool
		if cred, ttl, ok = s.armCredential(w, r, ses, t.Kind); !ok {
			return
		}
	}
	subjName := t.Subject
	if t.Kind == "guest" {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		items, err := s.guestList(ctx, tg)
		cancel()
		found := false
		for _, g := range items {
			if strconv.Itoa(g.VMID) == t.Subject && g.Node == t.Node && g.Type == t.CType {
				subjName, found = g.Name, true
			}
		}
		if err != nil || !found {
			s.renderAutomation(w, r, ses, "That guest was not found on "+tg.Name+". Nothing was changed.", 404)
			return
		}
	}
	if t.Kind != "script" {
		t.Label = tg.Name + "/" + clean(subjName, 80) + " " + action
	}
	t.Next = sched.NextDue(time.Now(), days, at)
	id, err := s.Store.CreateTask(t)
	if err != nil {
		s.renderAutomation(w, r, ses, err.Error(), 400)
		return
	}
	s.Store.ProveTask(id, s.actor(ses), s.asksAny(taskAsks(t, askSchedule)...)) // confirm above let it through
	if t.Kind == "guest" || t.Kind == "script" {
		s.Vault.Put(sched.VaultKey(id), []byte(cred), ttl)
		s.keepCred(id, cred)
	}
	s.Store.Audit(s.actor(ses), "task-create", t.Name+": "+t.Label+" at "+at)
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

func (s *Server) taskArm(w http.ResponseWriter, r *http.Request, ses *Sess) {
	t := s.loadTask(w, r, ses)
	if t == nil {
		return
	}
	if t.Kind != "guest" && t.Kind != "script" {
		s.fail(w, r, ses, 400, "Only Proxmox and script tasks need a credential.")
		return
	}
	if !s.confirm(w, r, ses, "task-arm", taskAsks(t, askSchedule)...) {
		return
	}
	cred, ttl, ok := s.armCredential(w, r, ses, t.Kind)
	if !ok {
		return
	}
	s.Vault.Put(sched.VaultKey(t.ID), []byte(cred), ttl)
	s.keepCred(t.ID, cred)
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
		s.Store.SetTaskEnabled(t.ID, true, sched.NextDue(time.Now(), t.Days, t.At))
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

func daysText(d int) string {
	if d&0x7f == 0x7f {
		return "Every day"
	}
	var out []string
	for i, n := range dayNames {
		if d&(1<<uint(i)) != 0 {
			out = append(out, n)
		}
	}
	return strings.Join(out, " ")
}

// keepCred stores an encrypted copy of a task's Proxmox credential, but only when the user has switched
// that on. The default is memory only.
func (s *Server) keepCred(id int64, cred string) {
	if s.Store.Setting(sched.SettingStoreCred, "0") != "1" {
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
