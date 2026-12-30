package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// The New menu of Automation: Update, Restart / start / stop, Run a script. GET shows the Where and When
// steps; posting them changes nothing and answers with the rest: Login (when no saved one fits), Review and
// Confirm. The last button posts to what does the work: /updates/{batch}/run or /schedules. newflow.js shows
// one step at a time in the popup and keeps everything that was typed.

var flowTitles = map[string]string{"update": "New update", "power": "Restart / start / stop", "script": "Run a script"}

func (s *Server) registerNewRoutes() {
	s.mux.HandleFunc("GET /automation/new", s.protected(s.newFlow))
	s.mux.HandleFunc("POST /automation/new", s.protected(s.newFlowReview))
	s.mux.HandleFunc("GET /automation/when", s.protected(s.newFlowWhen))
}

// flowPick is one line of the Where step.
type flowPick struct {
	Value, Name, Host, Note string
	Waiting, On             bool
	Logo                    int64
}

// updatePicks are the machines and containers Lighthouse can update, what waits first.
func (s *Server) updatePicks(picked []string) (out []flowPick) {
	cs, _ := s.cards()
	for _, g := range s.buildSystems(cs, nil) {
		if !g.Host.Patchable || g.Host.C.T.NotifyOnly() {
			continue
		}
		for _, r := range append([]sysRow{g.Host}, g.Children...) {
			if r.Gone || (r.Kind != "host" && (r.Kind != "container" || r.UpdKind == "local" || r.UpdKind == "off")) {
				continue
			}
			p := flowPick{Logo: r.Logo, Value: r.Sel, Name: orStr(r.Show, r.Name), Host: r.Host, On: slices.Contains(picked, r.Sel)}
			n := r.Pending
			if r.Kind == "host" {
				p.Host = "Operating system"
				if r.C.T.Kind == "docker" {
					n = r.OSWait // the rest waits for its containers
					if at, ok := s.osUpdatedAt(r.HostID); ok {
						p.Note = "Updated " + at.Format("2 Jan")
					}
				}
			}
			if n > 0 {
				p.Waiting, p.Note = true, strconv.Itoa(n)+" waiting"
			}
			out = append(out, p)
		}
	}
	slices.SortStableFunc(out, func(a, b flowPick) int {
		if a.Waiting != b.Waiting {
			return map[bool]int{true: -1, false: 1}[a.Waiting]
		}
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

func (s *Server) newFlow(w http.ResponseWriter, r *http.Request, ses *Sess) {
	r.ParseForm()
	what := oneOf(r.FormValue("what"), []string{"update", "power", "script"}, "update")
	d := map[string]any{"Title": flowTitles[what], "What": what, "Today": time.Now().Format("2006-01-02"), "Time": "03:00", "Days": dayNames, "TZ": zoneName()}
	switch what {
	case "update":
		d["Picks"] = s.updatePicks(r.Form["sel"])
	case "power":
		var picks []flowPick
		var errs []string
		for _, g := range s.scheduleGroups(r.Context()) {
			if g.Err != "" {
				errs = append(errs, g.System+": "+g.Err)
			}
			for _, o := range g.Opts {
				picks = append(picks, flowPick{Value: o.Value, Name: o.Label, Host: g.System, Note: o.Kind, On: o.Value == r.FormValue("subject")})
			}
		}
		d["Picks"], d["PickErrs"] = picks, errs
	case "script":
		sid, _ := strconv.ParseInt(r.FormValue("script"), 10, 64)
		scripts, _ := s.Store.Scripts()
		d["Scripts"], d["Script"] = scripts, sid
		var picks []flowPick
		for _, t := range s.scriptSystems() {
			picks = append(picks, flowPick{Value: itoa(t.ID), Name: t.Name, Note: specs[t.Kind].Title})
		}
		d["Picks"] = picks
	}
	s.render(w, r, ses, "automation_new", 200, d)
}

// formTiming reads the When step: repeat is now, once, daily, weekly or monthly.
func formTiming(r *http.Request, now time.Time) (jobs.When, error) {
	r.ParseForm()
	at := strings.TrimSpace(r.FormValue("time"))
	w := jobs.When{Mode: jobs.ModeWindow, Start: at}
	switch r.FormValue("repeat") {
	case "now":
		return jobs.When{Mode: jobs.ModeNow}, nil
	case "once":
		t, err := wallTime(strings.TrimSpace(r.FormValue("date"))+"T"+at, now)
		return jobs.When{Mode: jobs.ModeAt, At: t}, err
	case "daily":
		w.Days = 0x7f
	case "weekly":
		w.Days = parseDays(r)
	case "monthly":
		if w.MonthDay, _ = strconv.Atoi(r.FormValue("month_day")); w.MonthDay < 1 {
			return w, errors.New("choose a day of the month")
		}
	default:
		return w, errors.New("choose when: now, once, daily, weekly or monthly")
	}
	return w, w.Validate()
}

func sentence(v string) string {
	if v == "" {
		return ""
	}
	return strings.ToUpper(v[:1]) + v[1:]
}

func nextRuns(w jobs.When, now time.Time) string {
	var out []string
	for _, t := range w.Upcoming(now, 3) {
		out = append(out, t.Format("Mon 2 Jan"))
	}
	return strings.Join(out, ", ")
}

// newFlowWhen tells the When step in words what is picked, so the dates come from the same code that runs it.
func (s *Server) newFlowWhen(w http.ResponseWriter, r *http.Request, ses *Sess) {
	tm, err := formTiming(r, time.Now())
	out := map[string]string{"text": sentence(tm.Text())}
	if err != nil {
		out = map[string]string{"text": sentence(err.Error())}
	} else if tm.Recurring() {
		out["next"] = nextRuns(tm, time.Now())
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func listOf(v []string) string {
	switch n := len(v); {
	case n == 0:
		return ""
	case n == 1:
		return v[0]
	case n > 4:
		return strings.Join(v[:3], ", ") + " and " + strconv.Itoa(n-3) + " more"
	default:
		return strings.Join(v[:n-1], ", ") + " and " + v[n-1]
	}
}

// newFlowReview checks the first two steps and shows what is left. Nothing runs and nothing is saved here,
// except the previewed update the last button confirms.
func (s *Server) newFlowReview(w http.ResponseWriter, r *http.Request, ses *Sess) {
	bad := func(msg string) { s.fail(w, r, ses, 400, msg) }
	if code, msg := s.act(r, ses); code != 0 {
		s.fail(w, r, ses, code, msg)
		return
	}
	what := r.FormValue("what")
	tm, err := formTiming(r, time.Now())
	if err != nil {
		bad(sentence(err.Error()) + ".")
		return
	}
	later := tm.Mode != jobs.ModeNow
	d := map[string]any{"Title": flowTitles[what], "What": what, "Ready": true, "When": sentence(tm.Text()), "Next": "",
		"Go": map[bool]string{true: "Save", false: map[string]string{"update": "Update now", "power": "Do it now", "script": "Run now"}[what]}[later]}
	if tm.Recurring() {
		d["Next"] = nextRuns(tm, time.Now())
	}
	var asks []string
	carry := []string{"what", "repeat", "date", "time", "day", "month_day"}
	switch what {
	case "update":
		sel := s.selections(r)
		if len(sel) == 0 {
			bad("Tick what to update.")
			return
		}
		s.cancelPreview(r.FormValue("from"), s.actor(ses))
		ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
		batch, js, skipped := s.buildUpdates(ctx, sel, false, s.actor(ses), "")
		cancel()
		if len(js) == 0 {
			why := "Nothing you ticked can be updated."
			for _, k := range skipped {
				why += " " + k.What + ": " + k.Why + "."
			}
			bad(why)
			return
		}
		s.Store.Audit(s.actor(ses), "update-preview", strconv.Itoa(len(js))+" job(s) previewed")
		names := s.targetNames()
		var things, cmds, signs []string
		var needs []*loginNeed
		at := map[int64]*loginNeed{}
		for _, j := range js {
			if j.P("items") != "" { // Home Assistant
				things = append(things, names[j.TargetID])
			} else if j.Kind == jobs.KindOS {
				things = append(things, "the operating system of "+names[j.TargetID])
			} else {
				things = append(things, j.Subject+" on "+names[j.TargetID])
			}
			cmds = append(cmds, "# "+j.Label+"\n"+j.P("commands"))
			if at[j.TargetID] == nil {
				tg, err := s.Store.Target(j.TargetID)
				if err != nil {
					continue
				}
				at[j.TargetID] = s.loginNeed(tg)
				needs = append(needs, at[j.TargetID])
			}
			at[j.TargetID].HasOS = at[j.TargetID].HasOS || j.Kind == jobs.KindOS
		}
		asks = append(asks, map[jobs.Mode]string{jobs.ModeNow: askUpdate, jobs.ModeAt: askArm, jobs.ModeWindow: askSchedule}[tm.Mode])
		hours, _ := strconv.Atoi(s.Store.Setting("arm_hours", "24"))
		must := tm.Recurring() || (tm.Mode == jobs.ModeAt && time.Until(tm.At)+time.Hour > time.Duration(hours)*time.Hour)
		var ask []*loginNeed
		save := true
		for _, n := range needs {
			rootShell := n.HasOS && !n.Helper // a saved login may update an operating system only through the helper
			if n.Stored != "" && !n.NoAddr && !rootShell {
				signs = append(signs, n.Name+" as "+n.Stored+" (saved login)")
				continue
			}
			save = save && !rootShell
			n.Stop = rootShell && must
			ask = append(ask, n)
		}
		d["Post"], d["Batch"], d["Needs"], d["Skipped"], d["Signs"] = "/updates/"+batch+"/run", batch, ask, skipped, signs
		d["Must"], d["CanSave"] = must && save, save && len(ask) > 0
		d["Sentence"], d["Commands"] = "Update "+listOf(things)+" "+tm.Text()+".", strings.Join(cmds, "\n\n")
	case "power", "script":
		t, tg, msg, code := s.taskFromForm(r)
		if msg != "" {
			s.fail(w, r, ses, code, msg)
			return
		}
		d["Post"], d["Sentence"] = "/schedules", t.Label+" "+tm.Text()+"."
		carry = append(carry, "subject", "action", "script", "system")
		asks = taskAsks(t)
		if later {
			asks = append(asks, askSchedule)
		}
		d["HoldDays"] = s.holdDays()
		switch t.Kind {
		case "docker":
			d["Commands"] = "docker " + t.Action + " " + t.Subject
		case "guest":
			d["Commands"] = "POST /nodes/" + t.Node + "/" + t.CType + "/" + t.Subject + "/status/" + t.Action
			d["Token"], d["TokenID"], d["CanSave"] = tg.Name, s.Store.Setting("token_id:"+itoa(tg.ID), ""), later
		case "script":
			sid, _ := strconv.ParseInt(t.Subject, 10, 64)
			if sc, err := s.Store.Script(sid); err == nil {
				d["Commands"] = sc.Body
			}
			n := s.loginNeed(tg)
			if n.Stored == "" {
				d["SSH"], d["CanSave"] = n, true
			} else {
				d["Signs"] = []string{n.Name + " as " + n.Stored + " (saved login)"}
			}
		}
	}
	if d["Must"] == true {
		asks = append(asks, askSaveLogin)
	}
	data := map[string]any{"User": ses.User.Name}
	d["Code"] = s.needCode(data, asks...)
	if canSave, _ := d["CanSave"].(bool); canSave && !s.asksAny(asks...) && s.asks(askSaveLogin) {
		d["SaveCode"] = s.maybeCode(data, askSaveLogin) // asked only when the box is ticked
	}
	d["Later"] = later
	d["Carry"] = carryFields(r, carry...)
	s.render(w, r, ses, "automation_new", 200, d)
}

// carryFields keeps the first two steps as hidden fields, for a browser without JavaScript.
func carryFields(r *http.Request, keys ...string) [][2]string {
	var out [][2]string
	for _, k := range keys {
		for _, v := range r.Form[k] {
			out = append(out, [2]string{k, v})
		}
	}
	return out
}

// taskFromForm reads what a schedule or an immediate run acts on, and checks that it may. msg is empty when it may.
func (s *Server) taskFromForm(r *http.Request) (t *store.Task, tg *store.Target, msg string, code int) {
	action, parts := r.FormValue("action"), strings.Split(r.FormValue("subject"), "|")
	if sc := r.FormValue("script"); sc != "" {
		parts, action = []string{"s", sc, r.FormValue("system")}, "run"
	}
	id := func(v string) int64 { n, _ := strconv.ParseInt(v, 10, 64); return n }
	t = &store.Task{Action: action}
	switch {
	case len(parts) == 3 && parts[0] == "d":
		t.Kind, t.TargetID, t.Subject = "docker", id(parts[1]), parts[2]
		if !sched.DockerActions[action] {
			return nil, nil, "Containers can be restarted, started or stopped.", 400
		}
	case len(parts) == 5 && parts[0] == "g" && (parts[3] == "qemu" || parts[3] == "lxc") && id(parts[4]) > 0:
		t.Kind, t.TargetID, t.Node, t.CType, t.Subject = "guest", id(parts[1]), parts[2], parts[3], parts[4]
		t.Action = orStr(map[string]string{"restart": "reboot", "stop": "shutdown"}[action], action)
		if !sched.GuestActions[t.Action] {
			return nil, nil, "VMs and LXCs can be restarted, started or stopped.", 400
		}
	case len(parts) == 3 && parts[0] == "s" && action == "run":
		t.Kind, t.Subject, t.TargetID = "script", parts[1], id(parts[2])
	default:
		return nil, nil, "Choose where to run it.", 400
	}
	tg, err := s.Store.Target(t.TargetID)
	verb := map[string]string{"start": "Start ", "stop": "Stop ", "restart": "Restart ", "shutdown": "Shut down ", "reboot": "Restart "}[t.Action]
	switch {
	case t.Kind == "script":
		sc, serr := s.Store.Script(id(t.Subject))
		if err != nil || serr != nil {
			return nil, nil, "Choose a script and a system to run it on.", 404
		}
		if _, _, e := sched.ScriptEndpoint(tg); e != nil {
			return nil, nil, e.Error(), 403
		}
		t.Label = "Run " + sc.Name + " on " + tg.Name
	case err != nil || tg.Kind != map[string]string{"docker": "docker", "guest": "proxmox"}[t.Kind] || tg.Config["control"] != "1":
		return nil, nil, "That system does not have its power or start-and-stop option switched on.", 403
	case t.Kind == "docker":
		t.Label = verb + clean(t.Subject, 80) + " on " + tg.Name
	default:
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		gs, err := s.guestList(ctx, tg)
		i := slices.IndexFunc(gs, func(g checks.Guest) bool {
			return strconv.Itoa(g.VMID) == t.Subject && g.Type == t.CType && (t.Node == "" || g.Node == t.Node)
		})
		if err != nil {
			return nil, nil, noAnswer(tg.Name, err), 502
		}
		if i < 0 {
			return nil, nil, "That VM or LXC was not found on " + tg.Name + ". Nothing was changed.", 404
		}
		t.Node, t.Label = gs[i].Node, verb+clean(gs[i].Name, 80)+" on "+tg.Name
	}
	return t, tg, "", 0
}
