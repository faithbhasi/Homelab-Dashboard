package web

import (
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// The Systems page filters and sorts on the server from query parameters, so a view is a link you can
// bookmark and nothing needs a script.

type sysView struct {
	Q, Type, State, Updates, Mode, Sort string
	Host                                int64
	Group                               bool // under their host or one flat list
	ByType                              bool // under Hosts, VMs, LXCs and Containers (the Systems page default)
	Compact                             bool
	Cols                                []string // the columns shown, in order; all of sysCols when not chosen
	P                                   string   // prefix of the query parameters, so the Overview list and the search box do not clash
}

// sysCols are the columns a list can show besides the name, in order. The column chooser picks from them.
var sysCols = []struct{ Key, Label string }{{"type", "Type"}, {"host", "Where"}, {"state", "Status"}, {"cpu", "CPU"}, {"ram", "RAM"}, {"disk", "Disk"}, {"updates", "Updates"}, {"lastupd", "Last updated"}, {"checked", "Last checked"}, {"reboot", "Uptime"}}

func (v sysView) Has(col string) bool {
	for _, c := range v.Cols {
		if c == col {
			return true
		}
	}
	return false
}

var (
	sysTypes   = []string{"host", "container", "vm", "lxc"}
	sysStates  = []string{"running", "stopped", "down"}
	sysUpdates = []string{"pending", "current", "failed"}
	sysModes   = []string{"notify", "manual", "armed", "scheduled"}
	sysSorts   = []string{"attention", "name", "state", "cpu", "memory", "checked"}
)

func lastValue(q url.Values, k string) string {
	if v := q[k]; len(v) > 0 {
		return v[len(v)-1]
	}
	return ""
}

func parseSysView(r *http.Request) sysView { return parseSysViewP(r, "") }

// parseSysViewP reads a view whose parameters all start with prefix (the Overview list uses "sl_").
func parseSysViewP(r *http.Request, p string) sysView {
	q := r.URL.Query()
	v := sysView{
		P:       p,
		Q:       strings.TrimSpace(lastValue(q, p+"q")),
		Type:    oneOf(lastValue(q, p+"type"), sysTypes, ""),
		State:   oneOf(lastValue(q, p+"state"), sysStates, ""),
		Updates: oneOf(lastValue(q, p+"updates"), sysUpdates, ""),
		Mode:    oneOf(lastValue(q, p+"mode"), sysModes, ""),
		Sort:    oneOf(lastValue(q, p+"sort"), sysSorts, "attention"),
		Compact: lastValue(q, p+"compact") == "1",
	}
	switch g := lastValue(q, p+"group"); {
	case g == "0":
	case g == "type" || (g == "" && p == ""):
		v.ByType = true
	default:
		v.Group = true
	}
	for _, c := range q[p+"col"] {
		for _, d := range sysCols {
			if c == d.Key && !v.Has(c) {
				v.Cols = append(v.Cols, c)
			}
		}
	}
	if len(v.Cols) == 0 {
		for _, d := range sysCols {
			v.Cols = append(v.Cols, d.Key)
		}
	}
	if len(v.Q) > 60 {
		v.Q = v.Q[:60]
	}
	v.Host, _ = strconv.ParseInt(lastValue(q, p+"host"), 10, 64)
	return v
}

// Query is the view as a query string, leaving out what is the default.
func (v sysView) Query() string {
	q := url.Values{}
	if v.Q != "" {
		q.Set(v.P+"q", v.Q)
	}
	for k, x := range map[string]string{"type": v.Type, "state": v.State, "updates": v.Updates, "mode": v.Mode} {
		if x != "" {
			q.Set(v.P+k, x)
		}
	}
	if v.Host != 0 {
		q.Set(v.P+"host", strconv.FormatInt(v.Host, 10))
	}
	if v.Sort != "attention" {
		q.Set(v.P+"sort", v.Sort)
	}
	switch {
	case v.ByType && v.P != "":
		q.Set(v.P+"group", "type")
	case v.Group && v.P == "":
		q.Set(v.P+"group", "1")
	case !v.ByType && !v.Group:
		q.Set(v.P+"group", "0")
	}
	if v.Compact {
		q.Set(v.P+"compact", "1")
	}
	if len(v.Cols) > 0 && len(v.Cols) != len(sysCols) {
		q[v.P+"col"] = v.Cols
	}
	return q.Encode()
}

func (v sysView) Active() bool {
	return v.Q != "" || v.Type != "" || v.State != "" || v.Updates != "" || v.Mode != "" || v.Host != 0
}

// match reports whether a row passes every filter.
func (v sysView) match(row sysRow) bool {
	if v.Q != "" && !strings.Contains(strings.ToLower(row.Name+" "+row.Show+" "+row.Sub+" "+row.Host+" "+row.KindLabel), strings.ToLower(v.Q)) {
		return false
	}
	switch {
	case v.Type != "" && v.Type != row.Kind,
		v.State != "" && v.State != row.StateKind,
		v.Updates != "" && v.Updates != row.UpdKind,
		v.Mode != "" && v.Mode != row.Mode,
		v.Host != 0 && v.Host != row.HostID:
		return false
	}
	return true
}

func (v sysView) less(a, b sysRow) bool {
	switch v.Sort {
	case "name":
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	case "state":
		return a.StateText < b.StateText
	case "cpu":
		return a.R.CPUPct > b.R.CPUPct
	case "memory":
		return a.R.MemUsed > b.R.MemUsed
	case "checked":
		return a.Checked.After(b.Checked)
	}
	return a.Attn < b.Attn
}

func (v sysView) sortRows(rows []sysRow) {
	sort.SliceStable(rows, func(i, j int) bool { return v.less(rows[i], rows[j]) })
}

type sysGroup struct {
	Host     sysRow
	Children []sysRow
	Match    bool // the host itself passes the filters
}

func stateKind(status string) string {
	switch status {
	case "running", "online", "ok", "ONLINE":
		return "running"
	case "stopped", "exited", "paused", "offline", "OFFLINE":
		return "stopped"
	case "dead", "failed", "unavailable":
		return "down"
	}
	return ""
}

// buildSystems turns the cards and the live lookups into host rows and their children.
func (s *Server) buildSystems(cs []card, live map[string]*ctrlInfo) []sysGroup {
	logs := map[string][]AuditLine{}
	if rows, err := s.Store.AuditList(300); err == nil {
		for _, a := range rows {
			for _, c := range cs {
				if len(logs[c.T.Name]) < 6 && strings.Contains(a.Detail, c.T.Name) {
					logs[c.T.Name] = append(logs[c.T.Name], AuditLine{a.TS, a.Action, a.Detail})
				}
			}
		}
	}
	lastUpd := s.Store.LastUpdates()
	items := map[int64][]store.Item{}
	if all, err := s.Store.Items(0); err == nil {
		for _, i := range all {
			items[i.TargetID] = append(items[i.TargetID], i)
		}
	}
	var out []sysGroup
	for i := range cs {
		c := cs[i]
		_, byName := s.Store.Samples(c.T.ID, time.Now().Add(-24*time.Hour))
		trendOf := func(name string) string {
			pts, _ := spark(byName[name], func(p store.Sample) int { return p.CPU })
			return pts
		}
		st := map[string]string{"ok": "ok", "updates": "warn", "failed": "bad", "unchecked": ""}[c.Status]
		txt := map[string]string{"ok": "up to date", "updates": plural(c.Pending, "update", "updates"), "failed": "check failed", "unchecked": "not checked"}[c.Status]
		mode := s.modeOf(c.T)
		var checked time.Time
		if c.R != nil {
			checked = c.R.Checked
		}
		upd := map[string]string{"ok": "current", "updates": "pending", "failed": "failed"}[c.Status]
		sk := map[string]string{"ok": "running", "updates": "running", "failed": "down"}[c.Status]
		id := strconv.FormatInt(c.T.ID, 10)
		host := sysRow{Kind: "host", KindLabel: "Host", Name: c.T.Name, Sub: c.Spec.Title, HostID: c.T.ID, Group: c.Group, State: st, StateText: txt, C: &c,
			Patchable: patchable[c.T.Kind], PatchOn: c.T.PatchEnabled, Pending: c.Pending, Checking: c.Checking, Checked: checked, Mode: mode, ModeLabel: modeLabels[mode], Sel: id,
			Attn: map[string]int{"failed": 0, "updates": 1, "ok": 3, "unchecked": 4}[c.Status], StateKind: sk, UpdKind: upd, Log: logs[c.T.Name]}
		if c.R != nil && len(c.R.Resources) > 0 {
			var cpu float64
			var n int
			for _, x := range c.R.Resources {
				if x.CPUPct > 0 {
					cpu += x.CPUPct
					n++
				}
			}
			if n > 0 {
				host.R.CPUPct = cpu / float64(n)
			}
		}
		if c.R != nil {
			host.Sec = hasSecurity(c.R.Pending)
		}
		host.LastUpd = lastUpd[id]
		if c.R != nil {
			for _, x := range c.R.Resources {
				if x.Type == "node" {
					host.Trend = trendOf(x.Name)
					break
				}
			}
		}
		g := sysGroup{Host: host}
		child := func(kind, label string, res checks.Resource, ci *ctrlInfo, sel string) {
			sk := stateKind(res.Status)
			attn := 3
			if sk != "running" && sk != "" {
				attn = 2
			}
			// A container's pending image and check problems belong on its own row; the host only rolls them up.
			var items, issues []string
			cupd := ""
			pre := res.Name + ": "
			if kind == "container" && c.R != nil {
				for _, p := range c.R.Pending {
					if strings.HasPrefix(p, pre) {
						items = append(items, strings.TrimPrefix(p, pre))
					}
				}
				for _, nt := range c.R.Notes {
					if strings.HasPrefix(nt, pre) && strings.Contains(nt, "could not") {
						issues = append(issues, strings.TrimPrefix(nt, pre))
					}
				}
				local := false
				for _, nt := range c.R.Notes {
					if strings.HasPrefix(nt, pre) && strings.Contains(nt, checks.BuiltLocallyMark) {
						local = true
					}
				}
				switch {
				case len(items) > 0:
					cupd, attn = "pending", 1
				case len(issues) == 0 && local:
					cupd = "local"
				case len(issues) > 0:
					cupd, attn = "failed", 1
				case c.Status != "unchecked":
					cupd = "current"
				}
			}
			npend := len(items)
			g.Children = append(g.Children, sysRow{Kind: kind, KindLabel: label, Name: res.Name, Sub: res.Detail, Host: c.T.Name, HostID: c.T.ID, Group: c.Group,
				State: res.Status, StateText: res.Status, R: res, HasRes: true, Ctl: ci, C: &c, Checked: checked, Mode: mode, ModeLabel: modeLabels[mode],
				Sel: sel, Attn: attn, StateKind: sk, UpdKind: cupd, Pending: npend, Items: items, Issues: issues, Checking: c.Checking, Sec: hasSecurity(items),
				LastUpd: lastUpd[id+"/"+res.Name], Trend: trendOf(res.Name)})
		}
		used := map[*ctrlInfo]bool{}
		if c.R != nil {
			for _, res := range c.R.Resources {
				kind, label := kindFor(res.Type)
				if kind == "" {
					continue
				}
				key := "g"
				sel := id + ":g:" + res.Name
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
		for _, it := range items[c.T.ID] {
			kind, label := kindFor(it.Kind)
			if kind == "" {
				continue
			}
			name := it.Key
			if kind != "container" {
				name = it.Detected.Name + " (" + it.Key + ")"
			}
			n := slices.IndexFunc(g.Children, func(r sysRow) bool { return r.Kind == kind && r.Name == name && r.ItemID == 0 })
			switch {
			case it.Missing && n < 0:
				g.Children = append(g.Children, sysRow{Kind: kind, KindLabel: label, Name: name, Show: it.Name(), Sub: it.Detected.Image, Host: c.T.Name, HostID: c.T.ID, Group: it.Group(), C: &c,
					State: "missing", StateText: "Not found", Attn: 2, StateKind: "stopped", ItemID: it.ID, URL: it.URL(), Gone: true, Checked: checked})
			case n >= 0 && !it.Missing:
				r := &g.Children[n]
				r.ItemID, r.URL = it.ID, it.URL()
				if _, ok := it.Edited["name"]; ok {
					r.Show = it.Name()
				}
			}
		}
		var extra []*ctrlInfo
		for _, ci := range live {
			if ci.TID == c.T.ID && !used[ci] {
				extra = append(extra, ci)
			}
		}
		sort.Slice(extra, func(i, j int) bool { return extra[i].Name < extra[j].Name })
		for _, ci := range extra {
			sel := id + ":c:" + ci.Name
			if !ci.Docker {
				sel = id + ":g:" + guestSel(ci.Base)
			}
			r := checks.Resource{Name: ci.Name, Status: ci.State, Detail: ci.Image}
			child(ci.Kind, ci.KindLabel, r, ci, sel)
		}
		out = append(out, g)
	}
	next := runner.NextRun(time.Now(), s.Store.Setting("scan_time", "00:00"))
	for gi := range out {
		g := &out[gi]
		c := cs[gi]
		s.hoverFor(&g.Host, &c, nil, nil, nil, next)
		for ci := range g.Children {
			ch := &g.Children[ci]
			res := ch.R
			s.hoverFor(ch, &c, &res, ch.Issues, ch.Items, next)
		}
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

// applyView filters and sorts the groups. With group off it also returns one flat list.
func (v sysView) apply(groups []sysGroup) (shown []sysGroup, flat []sysRow) {
	for _, g := range groups {
		g.Match = v.match(g.Host)
		var kids []sysRow
		for _, ch := range g.Children {
			if v.match(ch) {
				kids = append(kids, ch)
			}
		}
		if !g.Match && len(kids) == 0 {
			continue
		}
		v.sortRows(kids)
		g.Children = kids
		shown = append(shown, g)
	}
	sort.SliceStable(shown, func(i, j int) bool { return v.less(shown[i].Host, shown[j].Host) })
	if !v.Group {
		for _, g := range shown {
			if g.Match {
				flat = append(flat, g.Host)
			}
			flat = append(flat, g.Children...)
		}
		v.sortRows(flat)
	}
	return shown, flat
}

func (s *Server) systemsPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.renderSystems(w, r, ses, "", 200)
}

func (s *Server) renderSystems(w http.ResponseWriter, r *http.Request, ses *Sess, errMsg string, status int) {
	L := s.sysListData(r, "", "/systems", true)
	L["CSRF"] = ses.S.CSRF
	v := L["V"].(sysView)
	s.render(w, r, ses, "systems", status, map[string]any{
		"Title": "Systems", "Offers": s.offerNames(), "L": L, "V": v, "CtlErrs": L["CtlErrs"],
		"Specs": specList, "Host": r.URL.Query().Get("add") == "host", "Flash": flashFrom(r), "Error": errMsg, "Next": L["Next"],
		"Local": !strings.HasPrefix(ses.User.Name, "oidc:"), "AnyHosts": L["AnyHosts"], "Shown": L["Shown"],
		"ApplyOn": applyEnabled, "ModesOn": modesEnabled,
	})
}

func qmark(q string) string {
	if q == "" {
		return ""
	}
	return "?" + q
}

var sortLabels = []struct{ Key, Label string }{{"attention", "Needs attention first"}, {"name", "Name"}, {"state", "State"}, {"cpu", "CPU"}, {"memory", "Memory"}, {"checked", "Last checked"}}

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

// catGroup is one section of the Systems page: all the hosts, all the VMs, and so on.
type catGroup struct {
	Title string
	Rows  []sysRow
}

var catOrder = []struct{ Kind, Title string }{{"host", "Hosts"}, {"vm", "VMs"}, {"lxc", "LXCs"}, {"container", "Containers"}}

func categorise(flat []sysRow) []catGroup {
	var out []catGroup
	for _, c := range catOrder {
		g := catGroup{Title: c.Title}
		for _, r := range flat {
			if r.Kind == c.Kind {
				g.Rows = append(g.Rows, r)
			}
		}
		if len(g.Rows) > 0 {
			out = append(out, g)
		}
	}
	return out
}
