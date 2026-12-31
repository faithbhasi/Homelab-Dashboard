package web

import (
	"cmp"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
	"github.com/faithbhasi/lighthouse/internal/store"
)

// The systems table filters and sorts on the server from query parameters, so nothing needs a script. The
// Systems page draws it as a tree, the Overview as a flat list with what needs attention first.

type sysView struct {
	Sort                       string // a column, or "" for what needs attention first
	Desc                       bool
	Type, State, Updates, Host string
	P                          string // prefix of the query parameters, so the Overview table does not clash with the page's own
}

var sysCols = []struct {
	Key, Label string
	Num, Desc  bool // Desc: the first click puts the highest or newest on top
}{{"name", "Name", false, false}, {"status", "Status", false, false}, {"host", "Host", false, false}, {"cpu", "CPU", true, true}, {"ram", "RAM", true, true},
	{"disk", "Disk", true, true}, {"uptime", "Uptime", true, true},
	{"updates", "Updates", false, true}, {"checked", "Last checked", false, true}, {"patched", "Last patched", false, true}}

var (
	sysTypes   = []string{"host", "vm", "lxc", "container"}
	sysStates  = []string{"running", "waiting", "stopped"}
	sysUpdates = []string{"pending", "current", "failed"}
	sysModes   = []string{"notify", "manual", "armed", "scheduled"}
)

func lastValue(q url.Values, k string) string {
	if v := q[k]; len(v) > 0 {
		return v[len(v)-1]
	}
	return ""
}

func sortCookie(p string) string { return "lh_sort" + strings.TrimSuffix("_"+p, "_") }

// parseSysView reads the view whose parameters start with p. Without a sort in the address the last one used
// in this browser counts.
func parseSysView(r *http.Request, p string) sysView {
	q := r.URL.Query()
	v := sysView{P: p}
	if p == "" { // the Overview only sorts
		v.Sort = "name"
		v.Type, v.State = oneOf(lastValue(q, "type"), sysTypes, ""), oneOf(lastValue(q, "state"), sysStates, "")
		v.Updates, v.Host = oneOf(lastValue(q, "updates"), sysUpdates, ""), clean(lastValue(q, "host"), 80)
	}
	key, dir := lastValue(q, p+"sort"), lastValue(q, p+"dir")
	if c, err := r.Cookie(sortCookie(p)); err == nil && !q.Has(p+"sort") {
		key, dir, _ = strings.Cut(c.Value, ".")
	}
	for _, c := range sysCols {
		if c.Key == key {
			v.Sort, v.Desc = key, dir == "desc"
		}
	}
	return v
}

func (v sysView) Active() bool { return v.Type+v.State+v.Updates+v.Host != "" }

// match reports whether a row passes every filter.
func (v sysView) match(r sysRow) bool {
	return (v.Type == "" || v.Type == r.Kind) && (v.State == "" || v.State == r.StateKind) &&
		(v.Updates == "" || v.Updates == r.UpdKind) && (v.Host == "" || v.Host == r.Host)
}

// compare orders two rows by the chosen column. A row without a value there comes last either way.
func (v sysView) compare(a, b sysRow) int {
	name := func(r sysRow) string { return strings.ToLower(orStr(r.Show, r.Name)) }
	val := func(r sysRow) (float64, bool) {
		switch v.Sort {
		case "cpu":
			return r.R.CPUPct, r.R.CPUPct > 0
		case "ram":
			return float64(r.R.MemUsed), r.R.MemMax > 0
		case "disk":
			return float64(r.R.DiskUsed), r.R.DiskUsed > 0
		case "uptime":
			return float64(r.R.Uptime), r.R.Uptime > 0
		case "updates":
			return float64(r.Pending) + map[string]float64{"failed": .5}[r.UpdKind], r.UpdKind != "" && r.UpdKind != "off"
		case "checked":
			return float64(r.Checked.Unix()), !r.Checked.IsZero()
		case "patched":
			return float64(r.Patched.Unix()), !r.Patched.IsZero()
		case "":
			return float64(r.Attn), true
		}
		return 0, true
	}
	x, okx := val(a)
	y, oky := val(b)
	switch {
	case okx != oky:
		return map[bool]int{true: -1, false: 1}[okx]
	case okx && x != y:
		if v.Desc {
			x, y = y, x
		}
		return cmp.Compare(x, y)
	}
	c := 0
	switch v.Sort {
	case "name":
		c = cmp.Compare(name(a), name(b))
	case "status":
		c = cmp.Compare(a.StateText, b.StateText)
	case "host":
		c = cmp.Compare(strings.ToLower(a.Host), strings.ToLower(b.Host))
	}
	if v.Desc {
		c = -c
	}
	return cmp.Or(c, cmp.Compare(name(a), name(b)))
}

type sysGroup struct {
	Host     sysRow
	Children []sysRow
}

// tree puts every system under the machine it runs on: Proxmox, its VMs and LXCs, the systems the owner
// confirmed run on one of those, and their containers. A machine is kept when something on it matches.
func (v sysView) tree(groups []sysGroup, runsOn map[int64]int64) []sysRow {
	on := map[int64][]sysGroup{}
	var top []sysGroup
	known := map[int64]bool{}
	for _, g := range groups {
		for _, c := range g.Children {
			known[c.ItemID] = c.Kind == "vm" || c.Kind == "lxc"
		}
	}
	for _, g := range groups {
		if vm := runsOn[g.Host.HostID]; vm != 0 && known[vm] {
			on[vm] = append(on[vm], g)
		} else {
			top = append(top, g)
		}
	}
	type node struct {
		row  sysRow
		kids []sysGroup
	}
	var walk func(gs []sysGroup, depth int, host string) []sysRow
	walk = func(gs []sysGroup, depth int, host string) (out []sysRow) {
		slices.SortStableFunc(gs, func(a, b sysGroup) int { return v.compare(a.Host, b.Host) })
		for _, g := range gs {
			g.Host.Host = host
			var under []sysRow
			slices.SortStableFunc(g.Children, v.compare)
			for _, c := range g.Children {
				var below []sysRow
				if c.ItemID != 0 {
					below = walk(on[c.ItemID], depth+2, orStr(c.Show, c.Name))
				}
				if v.match(c) || len(below) > 0 {
					c.Depth, c.Kids = depth+1, len(below) > 0
					under = append(append(under, c), below...)
				}
			}
			if v.match(g.Host) || len(under) > 0 {
				g.Host.Depth, g.Host.Kids = depth, len(under) > 0
				out = append(append(out, g.Host), under...)
			}
		}
		return out
	}
	return walk(top, 0, "")
}

func (v sysView) flat(groups []sysGroup) (out []sysRow) {
	for _, g := range groups {
		out = append(append(out, g.Host), g.Children...)
	}
	slices.SortStableFunc(out, v.compare)
	return out
}

func stateKind(status string) string {
	switch status {
	case "running", "online", "ok", "ONLINE":
		return "running"
	case "":
		return ""
	}
	return "stopped"
}

var stateWords = map[string]string{"running": "Online", "online": "Online", "exited": "Stopped", "offline": "Stopped", "dead": "Stopped", "created": "Not started"}

// setState gives a row its colour and word: green runs, orange runs with an update or a restart waiting, grey is off,
// red failed or cannot be reached.
func (r *sysRow) setState(status string, waiting, restart bool) {
	r.StateKind = stateKind(status)
	r.StateText = stateWords[status]
	if r.StateText == "" && status != "" {
		r.StateText = strings.ToUpper(status[:1]) + status[1:]
	}
	switch {
	case r.StateKind == "":
		r.State, r.StateText, r.Attn = "", "Not checked", 4
	case r.R.Off():
		r.State, r.UpdKind, r.Attn = "off", "off", 3
		r.Items, r.Issues, r.Pending, r.Sec = nil, nil, 0, false
	case r.StateKind != "running":
		r.State, r.Attn = "bad", 1
		if r.R.Failed != "" && status != "restarting" {
			r.StateText = "Failed"
		}
	case restart || waiting:
		r.State, r.StateKind, r.Attn = "warn", "waiting", 0
		if restart {
			r.StateText = "Restart needed"
		}
	default:
		r.State, r.Attn = "ok", 2
	}
}

var unreachable = regexp.MustCompile(`(?i)dial |timeout|deadline|refused|no route|unreachable|no such host|EOF`)

// lastPatched picks the newer of what Lighthouse did itself and what a check noticed, and says which.
func lastPatched(job time.Time, d store.ItemInfo) (time.Time, string) {
	seen := time.Unix(d.Patched, 0)
	switch {
	case d.Patched == 0 && job.IsZero():
		return time.Time{}, "Lighthouse has not seen an update of it yet."
	case d.Patched == 0, !job.IsZero() && seen.Sub(job) < time.Hour: // the check after an update notices that update
		return job, "updated from Lighthouse"
	}
	return seen, d.PatchedBy
}

// usageOf adds up what a system uses: the machine's own figures when it reports them, else its containers.
func usageOf(res []checks.Resource) (u checks.Resource) {
	for _, x := range res {
		switch x.Type {
		case "node", "host":
			return x
		case "container":
			u.CPUPct += x.CPUPct
			u.MemUsed += x.MemUsed
			u.MemMax = max(u.MemMax, x.MemMax, x.HostMem)
			u.DiskUsed, u.DiskMax = max(u.DiskUsed, x.HostDisk), max(u.DiskMax, x.DiskMax) // not a sum: containers share image files
		}
	}
	if u.MemUsed > u.MemMax { // the proxy did not tell the memory of the machine
		u.MemMax = 0
	}
	return u
}

// buildSystems turns the cards and the live lookups into host rows and their children.
func (s *Server) buildSystems(cs []card, live map[string]*ctrlInfo) []sysGroup {
	jobsDone := s.Store.LastUpdates()
	items := map[int64][]store.Item{}
	if all, err := s.Store.Items(0); err == nil {
		for _, i := range all {
			items[i.TargetID] = append(items[i.TargetID], i)
		}
	}
	var out []sysGroup
	for i := range cs {
		c := &cs[i]
		id := strconv.FormatInt(c.T.ID, 10)
		host := sysRow{Kind: "host", KindLabel: c.Spec.Title, Name: c.T.Name, HostID: c.T.ID, Group: c.Group, C: c, Sel: id, Checking: c.Checking,
			Patchable: patchable[c.T.Kind], Pending: c.Pending, UpdKind: map[string]string{"ok": "current", "updates": "pending", "failed": "failed"}[c.Status]}
		status, restart := "", false
		if c.R != nil {
			host.Checked, host.Sec, host.R = c.R.Checked, hasSecurity(c.R.Pending), usageOf(c.R.Resources)
			status = "running"
			if !c.R.OK {
				status = "check failed"
				if unreachable.MatchString(c.R.Err) {
					status = "unreachable"
				}
			}
			restart = slices.Contains(c.R.Notes, restartNote)
		}
		host.OSWait = host.Pending
		if c.T.Kind == "docker" { // the rows of its containers say what waits for them
			host.OSWait = 0
			if boot, _ := strconv.ParseInt(s.Store.Setting(bootKey(c.T.ID), ""), 10, 64); boot > 0 && c.R != nil && c.R.OK {
				host.R.Uptime = max(0, time.Now().Unix()-boot)
			}
			if c.R != nil {
				own := checks.Packages(c.R.Pending)
				host.OSWait, host.Pending, host.Sec = len(own), len(own), hasSecurity(own)
				if len(own) == 0 && host.UpdKind == "pending" {
					host.UpdKind = "current"
				}
			}
		}
		host.setState(status, host.UpdKind == "pending" && host.OSWait > 0, restart)
		host.Restart = s.restartText(c)
		g := sysGroup{Host: host}
		add := func(r sysRow) {
			r.HostID, r.C, r.Checked, r.Checking = c.T.ID, c, host.Checked, c.Checking
			r.Host = cmp.Or(r.R.Node, c.T.Name)
			g.Children = append(g.Children, r)
		}
		child := func(kind, label string, res checks.Resource, ci *ctrlInfo, sel string) {
			r := sysRow{Kind: kind, KindLabel: label, Name: res.Name, Sub: res.Detail, R: res, Ctl: ci, Sel: sel, Group: c.Group}
			// A container's pending image and check problems belong on its own row; the host only rolls them up.
			if kind == "container" && c.R != nil {
				local := false
				for _, p := range c.R.Pending {
					if t, ok := strings.CutPrefix(p, res.Name+": "); ok {
						r.Items = append(r.Items, t)
					}
				}
				for _, nt := range c.R.Notes {
					if t, ok := strings.CutPrefix(nt, res.Name+": "); ok {
						if strings.Contains(t, "could not") {
							r.Issues = append(r.Issues, t)
						}
						local = local || strings.Contains(t, checks.BuiltLocallyMark)
					}
				}
				switch {
				case len(r.Items) > 0:
					r.UpdKind = "pending"
				case len(r.Issues) > 0:
					r.UpdKind = "failed"
				case local:
					r.UpdKind = "local"
				case c.Status != "unchecked":
					r.UpdKind = "current"
				}
			}
			r.Pending, r.Sec = len(r.Items), hasSecurity(r.Items)
			r.setState(res.Status, r.UpdKind == "pending", false)
			add(r)
		}
		used := map[*ctrlInfo]bool{}
		if c.R != nil {
			for _, res := range c.R.Resources {
				kind, label := kindFor(res.Type)
				if kind == "" {
					continue
				}
				key, sel := "g", id+":g:"+res.Name
				if kind == "container" {
					key, sel = "d", id+":c:"+res.Name
				}
				ci := live[key+"|"+id+"|"+res.Name]
				if ci != nil {
					used[ci] = true
					if !ci.Docker {
						sel = id + ":g:" + guestSel(ci.Base)
					}
				}
				child(kind, label, res, ci, sel)
			}
		}
		var extra []*ctrlInfo
		for _, ci := range live {
			if ci.TID == c.T.ID && !used[ci] {
				extra = append(extra, ci)
			}
		}
		slices.SortFunc(extra, func(a, b *ctrlInfo) int { return cmp.Compare(a.Name, b.Name) })
		for _, ci := range extra {
			sel := id + ":c:" + ci.Name
			if !ci.Docker {
				sel = id + ":g:" + guestSel(ci.Base)
			}
			child(ci.Kind, ci.KindLabel, checks.Resource{Name: ci.Name, Status: ci.State, Detail: ci.Image}, ci, sel)
		}
		for _, it := range items[c.T.ID] {
			kind, label := kindFor(it.Kind)
			if kind == "" {
				if it.Kind == "host" {
					g.Host.ItemID, g.Host.URL, g.Host.Logo = it.ID, it.URL(), it.Logo()
					g.Host.Patched, g.Host.PatchedBy = lastPatched(jobsDone[id], it.Detected)
				}
				continue
			}
			name := it.Key
			if kind != "container" {
				name = it.Detected.Name + " (" + it.Key + ")"
			}
			n := slices.IndexFunc(g.Children, func(r sysRow) bool { return r.Kind == kind && r.Name == name && r.ItemID == 0 })
			if n < 0 && it.Missing {
				add(sysRow{Kind: kind, KindLabel: label, Name: name, Sub: it.Detected.Image, Sel: id + ":i:" + itoa(it.ID), State: "bad", StateText: "Not found", StateKind: "stopped", Attn: 1, Gone: true})
				n = len(g.Children) - 1
			}
			if n >= 0 && it.Missing == g.Children[n].Gone {
				r := &g.Children[n]
				r.ItemID, r.URL, r.Logo = it.ID, it.URL(), it.Logo()
				r.Patched, r.PatchedBy = lastPatched(jobsDone[id+"/"+it.Key], it.Detected)
				if _, ok := it.Edited["name"]; ok {
					r.Show = it.Name()
				}
			}
		}
		var checked time.Time
		if c.R != nil {
			checked = c.R.Checked
		}
		next := s.Runner.NextCheck(c.T, checked, time.Now())
		s.hoverFor(&g.Host, next)
		for i := range g.Children {
			s.hoverFor(&g.Children[i], next)
		}
		out = append(out, g)
	}
	return out
}

// guestSel turns /guests/{tid}/{node}/{type}/{vmid} into node:type:vmid.
func guestSel(base string) string {
	p := strings.Split(strings.TrimPrefix(base, "/guests/"), "/")
	if len(p) == 4 {
		return p[1] + ":" + p[2] + ":" + p[3]
	}
	return ""
}

func (s *Server) systemsPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.renderSystems(w, r, ses, "", 200)
}

func (s *Server) renderSystems(w http.ResponseWriter, r *http.Request, ses *Sess, errMsg string, status int) {
	L := s.sysListData(w, r, "", "/systems", true)
	L["CSRF"] = ses.S.CSRF
	s.render(w, r, ses, "systems", status, map[string]any{
		"Title": "Systems", "Offers": s.offerNames(), "L": L, "Suggest": s.suggestRunsOn(),
		"Specs": specList, "Host": r.URL.Query().Get("add") == "host", "Flash": flashFrom(r), "Error": errMsg,
	})
}

// systemDetails shows everything Lighthouse knows about one row of the table.
func (s *Server) systemDetails(w http.ResponseWriter, r *http.Request, ses *Sess) {
	t := s.credTarget(w, r, ses)
	if t == nil {
		return
	}
	cs, err := s.cards()
	if err != nil {
		s.fail(w, r, ses, 500, err.Error())
		return
	}
	cs = slices.DeleteFunc(cs, func(c card) bool { return c.T.ID != t.ID })
	live, _ := s.liveControls(r.Context(), t.ID)
	sel := cmp.Or(r.URL.Query().Get("sel"), itoa(t.ID))
	for _, g := range s.buildSystems(cs, live) {
		for _, row := range append([]sysRow{g.Host}, g.Children...) {
			if row.Sel != sel {
				continue
			}
			d := map[string]any{"Title": orStr(row.Show, row.Name), "R": row}
			if row.Kind == "host" {
				d["Log"], d["F"], d["V"], d["Auto"] = s.systemLog(t.Name), formOf(t), s.credView(t), autoText(t)
				if canRunOn(t.Kind) {
					d["Machines"], d["RunsOn"] = s.machines(), s.runsOn()[t.ID]
				}
			}
			if it, err := s.Store.Item(row.ItemID); err == nil && !row.Gone {
				s.itemForm(d, it)
			}
			_, byName := s.Store.Samples(t.ID, time.Now().Add(-24*time.Hour))
			d["Trend"], _ = spark(byName[row.R.Name], func(p store.Sample) int { return p.CPU })
			s.render(w, r, ses, "sysdetails", 200, d)
			return
		}
	}
	s.fail(w, r, ses, 404, "That is no longer on the list.")
}

// systemLog is the recent activity that names a system. Of its checks only the last one is there: they can run every
// few minutes and would push out the rest.
func (s *Server) systemLog(name string) (out []AuditLine) {
	rows, _ := s.Store.AuditList(300)
	checked := false
	for _, a := range rows {
		if a.Check != nil && !checked {
			i := slices.IndexFunc(a.Check.Systems, func(x store.CheckSys) bool { return x.Name == name && x.State == "" })
			if i >= 0 {
				checked = true
				what := "Up to date"
				if x := a.Check.Systems[i]; x.Err != "" {
					what = "Failed: " + x.Err
				} else if x.Found > 0 {
					what = plural(x.Found, "update", "updates")
				}
				out = append(out, AuditLine{a.TS, "Checked for updates", what})
			}
			continue
		}
		if len(out) < 6 && strings.Contains(a.Detail, name) {
			what, _, _ := auditWords(a.Action)
			out = append(out, AuditLine{a.TS, what, a.Detail})
		}
	}
	return out
}

func qmark(q string) string {
	if q == "" {
		return ""
	}
	return "?" + q
}

// hasSecurity says whether any pending update is marked as a security update (apt lists them from the
// security archive, and the reports say so).
func hasSecurity(items []string) bool {
	for _, it := range items {
		if strings.Contains(strings.ToLower(it), "security") {
			return true
		}
	}
	return false
}
