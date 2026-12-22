package web

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	jobspkg "github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// The Automation page's default view is one list of schedules and scripts. Its filter and sort are
// query parameters, so every view is a link and nothing needs a script.

type autoItem struct {
	Kind   string // schedule or script
	ID     int64
	Name   string
	Detail string
	Target string
	Next   time.Time
	Last   time.Time
	State  string // running, failed, ok, paused, never
	Armed  string // "", armed, not-armed
	When   string // for an armed update: "Armed for Mon 2 Jan 15:04 (in 2 h)" or "Every Mon at 03:00"
	Job    *jobRow
}

var (
	// the filters of each of the three views
	autoFilters = map[string][]struct{ Key, Label string }{
		"schedules": {{"all", "All"}, {"running", "Running"}, {"paused", "Paused"}, {"failed", "Failed"}},
		"scripts":   {{"all", "All"}, {"scripts", "Scripts"}, {"pending", "Pending updates"}, {"failed", "Failed"}},
		"jobs":      {{"all", "All"}, {"running", "Running"}, {"failed", "Failed"}, {"done", "Done"}},
	}
	autoSorts = []struct{ Key, Label string }{{"next", "Next run"}, {"last", "Last run"}, {"name", "Name"}}
)

func autoKeys(l []struct{ Key, Label string }) []string {
	var out []string
	for _, x := range l {
		out = append(out, x.Key)
	}
	return out
}

func (s *Server) autoItems(rows []taskRow, scripts []scriptRow) []autoItem {
	var out []autoItem
	for _, r := range rows {
		it := autoItem{Kind: "schedule", ID: r.T.ID, Name: r.T.Name, Detail: r.T.Label + " · " + r.DaysText + " at " + r.T.At, Target: r.System, Last: r.T.Last}
		if r.T.Enabled {
			it.Next = r.T.Next
		}
		switch {
		case !r.T.Enabled:
			it.State = "paused"
		case r.T.Last.IsZero():
			it.State = "never"
		case r.T.LastOK:
			it.State = "ok"
		default:
			it.State = "failed"
		}
		if r.T.Kind == "guest" || r.T.Kind == "script" {
			it.Armed = "not-armed"
			if r.Armed || r.Stored {
				it.Armed = "armed"
			}
		}
		out = append(out, it)
	}
	for _, r := range scripts {
		it := autoItem{Kind: "script", ID: r.S.ID, Name: r.S.Name, Detail: plural(len(r.S.Body), "byte", "bytes") + " of shell", State: "never"}
		if len(r.Runs) > 0 {
			x := r.Runs[0]
			it.Last, it.Target = x.Started, x.Target
			switch x.State {
			case "ok":
				it.State = "ok"
			case "running":
				it.State = "running"
			default:
				it.State = "failed"
			}
		}
		out = append(out, it)
	}
	return out
}

func filterAuto(items []autoItem, f, sortBy, q string) []autoItem {
	var out []autoItem
	for _, it := range items {
		switch {
		case f == "scripts" && it.Kind != "script", f == "schedules" && it.Kind != "schedule",
			f == "running" && it.State != "running", f == "failed" && it.State != "failed", f == "paused" && it.State != "paused":
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(it.Name+" "+it.Detail+" "+it.Target), strings.ToLower(q)) {
			continue
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch sortBy {
		case "name":
			return strings.ToLower(a.Name) < strings.ToLower(b.Name)
		case "last":
			return a.Last.After(b.Last)
		}
		if a.Next.IsZero() != b.Next.IsZero() {
			return !a.Next.IsZero()
		}
		return a.Next.Before(b.Next)
	})
	return out
}

type updRow struct {
	ID        int64
	System    string
	Kind      string
	Pending   int
	Status    string
	Checked   time.Time
	Mode      string
	ModeLabel string
	Next      time.Time
	Last      string
	Support   bool
	PatchOn   bool
	Items     []string
	Checking  bool       // being checked again after a change
	Children  []updChild // what can be updated inside this system: containers, linked guests, the operating system
	TopSel    []string   // what the system's own Update button opens a preview for
}

// updChild is one line inside a system's row: a container with a pending update, a linked VM or LXC,
// or the operating system. Each has its own checkbox and its own Update button, so a click never means
// something other than what the row says.
type updChild struct {
	Name, Detail, Policy, Sel string
	Pending                   int
	OS                        bool
	// Current is true when the operating system is known to be up to date, so there is nothing to
	// update and the row shows no button or checkbox.
	Current bool
}

type jobRow struct {
	ID       int64
	Target   string
	State    string
	Mode     string
	Starts   time.Time
	When     string // in words: "Armed for Mon 2 Jan 15:04 (in 2 h)" or "Every Mon and Thu at 03:00"
	Duration time.Duration
	Logs     []string
	Live     bool
	Addr     string
	JobID    string
	Machine  bool // an OS hand-off job: cancelling it removes the timer on the machine
	Next     time.Time
	Result   string
}

// updatesData is the "Patching & updates" view: every system's update status, then the recent jobs.
func (s *Server) updatesData(r *http.Request, f, query string) map[string]any {
	q := r.URL.Query()
	fu0 := lastValue(q, "updates")
	if fu0 == "" && (f == "pending" || f == "failed") {
		fu0 = f
	}
	fq, fu, fm, fs := query, oneOf(fu0, sysUpdates, ""), oneOf(lastValue(q, "mode"), sysModes, ""), oneOf(lastValue(q, "sort"), []string{"attention", "name", "checked"}, "attention")
	cs, _ := s.cards()
	tasks, _ := s.Store.Tasks()
	next := map[int64]time.Time{}
	for _, t := range tasks {
		if t.Enabled && !t.Next.IsZero() && (next[t.TargetID].IsZero() || t.Next.Before(next[t.TargetID])) {
			next[t.TargetID] = t.Next
		}
	}
	names := s.targetNames()
	var jobs []jobRow
	last := map[string]string{}
	list, _ := s.Store.Jobs(80)
	for _, x := range list {
		if x.Kind != jobspkg.KindOS && x.Kind != jobspkg.KindContainer {
			continue
		}
		sp := planOf(x)
		state := string(x.State)
		machine := x.Kind == jobspkg.KindOS && x.P("job_id") != "" && x.When.Mode != jobspkg.ModeWindow
		if machine {
			state = runState(x)
		}
		var logs []string
		ls, _ := s.Store.JobLog(x.ID, 0)
		if len(ls) > 40 {
			ls = ls[len(ls)-40:]
		}
		for _, l := range ls {
			logs = append(logs, l.Line)
		}
		j := jobRow{ID: x.ID, Target: names[x.TargetID], State: state, Mode: x.Label, Starts: x.Next, When: whenSummary(x, time.Now()), Logs: logs, Live: x.State == jobspkg.Armed || x.State == jobspkg.Running,
			Addr: sp.Addr, JobID: sp.JobID, Machine: machine, Next: x.Next, Result: x.LastMsg}
		if !x.Finished.IsZero() && !x.LastRun.IsZero() {
			j.Duration = x.Finished.Sub(x.LastRun).Round(time.Second)
		}
		jobs = append(jobs, j)
		if _, ok := last[j.Target]; !ok {
			last[j.Target] = state
		}
	}
	var rows []updRow
	linked := s.linkedGuests()
	for _, c := range cs {
		mode := s.modeOf(c.T)
		u := updRow{ID: c.T.ID, System: c.T.Name, Kind: c.Spec.Title, Pending: c.Pending, Status: c.Status, Mode: mode, ModeLabel: modeLabels[mode],
			Next: next[c.T.ID], Last: last[c.T.Name], Support: patchable[c.T.Kind], PatchOn: c.T.PatchEnabled, Checking: c.Checking}
		if c.R != nil {
			u.Checked = c.R.Checked
			u.Items = c.R.Pending
		}
		u.Children, u.TopSel = s.updChildren(c, linked)
		upd := map[string]string{"ok": "current", "updates": "pending", "failed": "failed"}[c.Status]
		if (fu != "" && fu != upd) || (fm != "" && fm != mode) ||
			(fq != "" && !strings.Contains(strings.ToLower(c.T.Name), strings.ToLower(fq))) {
			continue
		}
		rows = append(rows, u)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		switch fs {
		case "name":
			return strings.ToLower(a.System) < strings.ToLower(b.System)
		case "checked":
			return a.Checked.After(b.Checked)
		}
		return a.Pending > b.Pending
	})
	var armed []jobRow
	for _, j := range jobs {
		if j.Live {
			armed = append(armed, j)
		}
	}
	if len(jobs) > 15 {
		jobs = jobs[:15]
	}
	return map[string]any{"UpdRows": rows, "Jobs": jobs, "ArmedJobs": armed, "UQ": fq, "UUpdates": fu, "UMode": fm, "USort": fs,
		"UpdatesOpts": sysUpdates, "Modes": sysModes, "ModeLabels": modeLabels}
}

// linkedGuests maps a Proxmox system to the Linux systems that stand for its VMs and LXCs.
func (s *Server) linkedGuests() map[int64][]*store.Target {
	out := map[int64][]*store.Target{}
	all, _ := s.Store.Targets()
	for _, t := range all {
		if g := t.Config["pve_guest"]; g != "" {
			if tid, err := strconv.ParseInt(strings.SplitN(g, ":", 2)[0], 10, 64); err == nil {
				out[tid] = append(out[tid], t)
			}
		}
	}
	return out
}

// updChildren lists what can be updated inside one system, and the rows its own Update button opens.
// A Docker system's button covers its containers that have a pending update, never its operating
// system: that has its own row.
func (s *Server) updChildren(c card, linked map[int64][]*store.Target) (kids []updChild, top []string) {
	id := strconv.FormatInt(c.T.ID, 10)
	if !patchable[c.T.Kind] {
		return nil, nil
	}
	if c.T.Kind == "docker" && c.R != nil {
		image := map[string]string{}
		for _, r := range c.R.Resources {
			image[r.Name] = r.Detail
		}
		var names []string
		for n := range pendingContainers(c.R) {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			line := ""
			for _, p := range c.R.Pending {
				if strings.HasPrefix(p, n+": ") {
					line = strings.TrimPrefix(p, n+": ")
				}
			}
			sel := id + ":c:" + n
			kids = append(kids, updChild{Name: n, Detail: line, Policy: s.containerPolicy(c.T.ID, n, image[n]), Sel: sel, Pending: 1})
			top = append(top, sel)
		}
	}
	os := updChild{Name: "Operating system", Sel: id, OS: true}
	if c.T.Kind != "docker" {
		os.Pending = c.Pending
		os.Detail = "packages"
		if c.Status == "ok" && c.Pending == 0 {
			os.Current, os.Detail = true, "up to date"
		} else {
			top = append(top, id)
		}
	} else if sc, ok := s.osScanOf(c.T.ID); ok && sc.Err == "" {
		os.Pending = len(sc.Items)
		switch {
		case len(sc.Items) > 0:
			os.Detail = "packages, read over SSH " + fmtAgo(sc.At)
			top = append(top, id)
		case sc.Reboot:
			os.Current, os.Detail = true, "up to date, a reboot is waiting (read "+fmtAgo(sc.At)+")"
		default:
			os.Current, os.Detail = true, "up to date (read over SSH "+fmtAgo(sc.At)+")"
		}
	} else if ok {
		os.Detail = "could not read the packages: " + sc.Err
		top = append(top, id)
	} else if at, ok := s.osUpdatedAt(c.T.ID); ok {
		// Lighthouse does not read a Docker host's packages, but it knows its own update finished
		os.Current, os.Detail = true, "up to date since the update "+fmtAgo(at)
	} else {
		os.Detail = "not checked: store an SSH login in the system's update settings to read its packages, or update it on request"
	}
	for _, g := range linked[c.T.ID] {
		kids = append(kids, updChild{Name: g.Name, Detail: "VM or LXC, updated as its own Linux system", Sel: strconv.FormatInt(g.ID, 10)})
	}
	return append(kids, os), top
}
