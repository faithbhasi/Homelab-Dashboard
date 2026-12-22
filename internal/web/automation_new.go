package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The "+ New" flow of Automation: What, Where, When, Review, then the password and code. Every step is a
// plain page that carries what was chosen so far in the address, so it works without JavaScript and the Back
// button does what it should. Nothing is created until the last step, which posts to the same handlers the
// older forms used (/schedules for power and scripts, /systems/{id}/window for recurring updates).

var newSteps = []string{"what", "where", "when", "review", "confirm"}

// newPick is one target in the run-on picker.
type newPick struct {
	Value, Label, Kind string // Kind is Host, VM, LXC or Container
}

type newPickGroup struct {
	System string
	Items  []newPick
	Err    string
}

var powerActions = map[string][]string{
	"Container": {"restart", "start", "stop"},
	"VM":        {"shutdown", "reboot", "start", "stop"},
	"LXC":       {"shutdown", "reboot", "start", "stop"},
}

func (s *Server) registerNewRoutes() {
	s.mux.HandleFunc("GET /automation/new", s.protected(s.newFlow))
}

// pickGroups is the run-on picker for what was chosen in step 1.
func (s *Server) pickGroups(r *http.Request, what string) []newPickGroup {
	var out []newPickGroup
	switch what {
	case "update":
		var g newPickGroup
		ts, _ := s.Store.Targets()
		for _, t := range ts {
			if t.Config["patch_addr"] != "" || t.Kind == "docker" || t.Kind == "proxmox" || t.Kind == "linux" {
				g.Items = append(g.Items, newPick{"h|" + strconv.FormatInt(t.ID, 10), t.Name, "Host"})
			}
		}
		if len(g.Items) > 0 {
			g.System = "Hosts"
			out = append(out, g)
		}
	case "power", "script":
		for _, og := range s.scheduleGroups(r.Context()) {
			g := newPickGroup{System: og.System, Err: og.Err}
			for _, o := range og.Opts {
				if (what == "script") == (o.Kind == "Script") {
					g.Items = append(g.Items, newPick{o.Value, o.Label, o.Kind})
				}
			}
			if len(g.Items) > 0 || g.Err != "" {
				out = append(out, g)
			}
		}
	}
	return out
}

func pickKind(v string) string {
	switch {
	case strings.HasPrefix(v, "d|"):
		return "Container"
	case strings.HasPrefix(v, "g|") && strings.Contains(v, "|lxc|"):
		return "LXC"
	case strings.HasPrefix(v, "g|"):
		return "VM"
	case strings.HasPrefix(v, "s|"):
		return "Script"
	}
	return "Host"
}

func (s *Server) newFlow(w http.ResponseWriter, r *http.Request, ses *Sess) {
	q := r.URL.Query()
	what := oneOf(q.Get("what"), []string{"update", "power", "script"}, "")
	where := s.withNode(r.Context(), q.Get("where"))
	if where != q.Get("where") {
		q.Set("where", where)
	}
	if q.Get("repeat") == "daily" {
		q["day"] = []string{"0", "1", "2", "3", "4", "5", "6"}
	}
	step := oneOf(q.Get("step"), newSteps, "what")
	data := map[string]any{"Title": "New automation", "What": what, "Where": where, "Name": clean(q.Get("name"), 60), "Action": q.Get("action"),
		"At": q.Get("at"), "Late": q.Get("late"), "Days": dayNames, "Local": !strings.HasPrefix(ses.User.Name, "oidc:")}
	if data["At"] == "" {
		data["At"] = "03:00"
	}
	if data["Late"] == "" {
		data["Late"] = "10"
	}
	picked := map[int]bool{}
	for _, d := range q["day"] {
		if n, err := strconv.Atoi(d); err == nil && n >= 0 && n <= 6 {
			picked[n] = true
		}
	}
	if len(q["day"]) == 0 && q.Get("step") != "confirm" && q.Get("step") != "review" {
		picked[0], picked[6] = true, true
	}
	data["Picked"] = picked
	// a later step needs the earlier ones
	need := map[string]bool{}
	switch step {
	case "where":
		need["what"] = what == ""
	case "when", "review", "confirm":
		need["what"] = what == ""
		need["where"] = what != "" && where == ""
	}
	switch {
	case need["what"]:
		step = "what"
	case need["where"]:
		step = "where"
	}
	if step == "review" || step == "confirm" {
		if len(picked) == 0 || !validHHMM(data["At"].(string)) {
			data["Error"] = "Choose at least one day and a time like 03:00."
			step = "when"
		}
	}
	kind := pickKind(where)
	data["Kind"] = kind
	data["Actions"] = powerActions[kind]
	if what == "power" && step != "what" && step != "where" && step != "when" || what == "power" && step == "when" {
		if data["Action"] == "" && len(powerActions[kind]) > 0 {
			data["Action"] = powerActions[kind][0]
		}
	}
	data["Step"], data["Steps"] = step, []string{"What", "Where", "When", "Review", "Confirm"}
	data["StepIdx"] = indexOf(newSteps, step)
	if step == "where" {
		data["Groups"] = s.pickGroups(r, what)
	}
	// the sentence and the commands for the review step
	days := make([]string, 0, 7)
	mask := 0
	for i := 0; i < 7; i++ {
		if picked[i] {
			days = append(days, dayNames[i])
			mask |= 1 << uint(i)
		}
	}
	data["DaysText"] = daysText(mask)
	data["PickedNames"] = days
	if step == "review" || step == "confirm" {
		data["Summary"], data["Commands"], data["Target"] = s.newSummary(what, where, q.Get("action"), data["At"].(string), mask)
		data["Carry"] = carryFields(q, "what", "where", "name", "action", "at", "late", "day")
		data["StoreCred"] = s.Store.Setting("store_cred", "0") == "1"
		data["HoldDays"] = s.holdDays()
		data["WindowDays"] = windowDayValues(mask)
		if what == "update" {
			if id := hostID(where); id != 0 {
				data["WinID"] = id
				data["NoLogin"] = s.storedUser(id) == ""
			}
		}
	}
	data["Flow"] = newURL(q, "")
	data["Flash"] = flashFrom(r)
	s.render(w, r, ses, "automation_new", 200, data)
}

func hostID(where string) int64 {
	if p := strings.Split(where, "|"); len(p) == 2 && p[0] == "h" {
		n, _ := strconv.ParseInt(p[1], 10, 64)
		return n
	}
	return 0
}

func windowDayValues(mask int) []string {
	var out []string
	for i, n := range winDayNames {
		if mask&(1<<uint(i)) != 0 {
			out = append(out, n)
		}
	}
	return out
}

func indexOf(l []string, v string) int {
	for i, x := range l {
		if x == v {
			return i
		}
	}
	return 0
}

// carryFields keeps what was chosen so far as hidden form fields.
func carryFields(q url.Values, keys ...string) [][2]string {
	var out [][2]string
	for _, k := range keys {
		for _, v := range q[k] {
			out = append(out, [2]string{k, v})
		}
	}
	return out
}

// newURL is the address of a step with what was chosen so far.
func newURL(q url.Values, step string) string {
	v := url.Values{}
	for k, x := range q {
		if k != "step" {
			v[k] = x
		}
	}
	return "/automation/new?" + v.Encode()
}

// newSummary says in one sentence what will happen, and shows the commands that will run.
func (s *Server) newSummary(what, where, action, at string, mask int) (summary, commands, target string) {
	when := "every " + daysText(mask) + " at " + at
	p := strings.Split(where, "|")
	switch {
	case what == "update" && len(p) == 2:
		id, _ := strconv.ParseInt(p[1], 10, 64)
		if t, err := s.Store.Target(id); err == nil {
			target = t.Name
		}
		return "Update " + target + " " + when + ".", "# Lighthouse updates what you ticked in the update dialog of " + target + ", using its stored login:\n# - the operating system (apt, dnf or the helper script)\n# - containers whose policy is Auto", target
	case what == "power" && len(p) >= 3 && p[0] == "d":
		id, _ := strconv.ParseInt(p[1], 10, 64)
		if t, err := s.Store.Target(id); err == nil {
			target = t.Name
		}
		return strings.ToUpper(action[:1]) + action[1:] + " container " + p[2] + " on " + target + " " + when + ".", "docker " + action + " " + p[2], target
	case what == "power" && len(p) == 5 && p[0] == "g":
		id, _ := strconv.ParseInt(p[1], 10, 64)
		if t, err := s.Store.Target(id); err == nil {
			target = t.Name
		}
		kind := map[string]string{"qemu": "qm", "lxc": "pct"}[p[3]]
		return strings.ToUpper(action[:1]) + action[1:] + " " + pickKind(where) + " " + p[4] + " on " + target + " " + when + ".", "POST /nodes/" + p[2] + "/" + p[3] + "/" + p[4] + "/status/" + action + "   (same as: " + kind + " " + action + " " + p[4] + ")", target
	case what == "script" && len(p) == 3:
		sid, _ := strconv.ParseInt(p[1], 10, 64)
		tid, _ := strconv.ParseInt(p[2], 10, 64)
		var body, name string
		if sc, err := s.Store.Script(sid); err == nil {
			body, name = sc.Body, sc.Name
		}
		if t, err := s.Store.Target(tid); err == nil {
			target = t.Name
		}
		return "Run " + name + " on " + target + " " + when + ".", body, target
	}
	return "", "", ""
}

// withNode fills in the Proxmox node of a VM or LXC pick when it is missing, from the live guest list, so
// the preview never shows "/nodes//qemu/102".
func (s *Server) withNode(ctx context.Context, where string) string {
	p := strings.Split(where, "|")
	if len(p) != 5 || p[0] != "g" || p[2] != "" {
		return where
	}
	id, _ := strconv.ParseInt(p[1], 10, 64)
	vmid, _ := strconv.Atoi(p[4])
	t, err := s.Store.Target(id)
	if err != nil {
		return where
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	gs, err := s.guestList(cctx, t)
	if err != nil {
		return where
	}
	for _, g := range gs {
		if g.VMID == vmid && g.Type == p[3] && g.Node != "" {
			p[2] = g.Node
			return strings.Join(p, "|")
		}
	}
	return where
}
