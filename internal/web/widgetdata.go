package web

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// The data each system-backed widget draws. It is built once per page from the same cards the rest of
// the app uses, so a widget never disagrees with the Systems page.

type pendRow struct {
	ID       int64
	Name     string
	Count    int
	Mode     string
	HC       HC
	Checking bool // being checked again after a change: the count is about to change
	Items    []string
}

type dotRow struct {
	ID    int64
	Name  string
	Class string // ok, warn, bad, none
	HC    HC
}

type meter struct {
	Label          string
	Now, Avg, Peak int // percent, -1 when unknown
	Spark          string
	HC             HC
	Class          string
}

type gaugeRow struct {
	Host, Name string
	Meters     []meter
}

type ovData struct {
	Pending, Failing, Watched, Healthy, PendingSystems int
	AttnCount                                          int
	Attn                                               []attnItem
	TaskAttn                                           []string
	PendRows                                           []pendRow
	Spark                                              sparkSet
	Last, Next                                         time.Time
	Running                                            bool
	Checking                                           int       // systems being checked again after a change
	Updated                                            time.Time // when anything shown here was last read (live status or update check)
	HCPend, HCFail, HCWatch                            HC
}

func (s *Server) overviewData(cs []card, skip map[int64]bool, sys int64) *ovData {
	o := &ovData{Running: s.Runner.Running() || s.rescanPending(), Next: runner.NextRun(time.Now(), s.Store.Setting("scan_time", "00:00"))}
	var vis []card
	for _, c := range cs {
		if skip[c.T.ID] {
			continue
		}
		vis = append(vis, c)
		o.Watched++
		switch c.Status {
		case "failed":
			o.Failing++
		case "updates":
			o.PendingSystems++
		default:
			o.Healthy++
		}
		o.Pending += c.Pending
		o.Failing += len(containerIssues(c))
		if c.R != nil && c.R.Checked.After(o.Last) {
			o.Last = c.R.Checked
		}
		if c.R != nil && c.R.LastRead().After(o.Updated) {
			o.Updated = c.R.LastRead()
		}
		if c.Checking {
			o.Checking++
		}
	}
	o.HCPend = hcd(uid(), "Updates waiting", "Systems", plural(o.PendingSystems, "system", "systems"), "Checked", clock(o.Last), "Install", "Nothing is installed unless you arm it").withFoot("Update now opens Patching & updates.")
	o.HCFail = hcd(uid(), "Checks failing", "Systems", strconv.Itoa(o.Failing), "Next check", o.Next.Format("Mon 15:04"))
	o.HCWatch = hcd(uid(), "Systems watched", "Healthy", strconv.Itoa(o.Healthy), "Waiting for updates", strconv.Itoa(o.PendingSystems), "Failing", strconv.Itoa(o.Failing))
	ex := s.overviewExtras(cs, skip)
	for _, a := range ex["Attn"].([]attnItem) {
		if sys == 0 || a.ID == sys {
			o.Attn = append(o.Attn, a)
		}
	}
	if sys == 0 {
		o.TaskAttn, _ = ex["TaskAttn"].([]string)
	}
	o.AttnCount = len(o.Attn) + len(o.TaskAttn)
	o.Spark, _ = ex["Spark"].(sparkSet)
	for _, c := range vis {
		if (c.Pending == 0 && !c.Checking) || (sys != 0 && c.T.ID != sys) {
			continue
		}
		mode := s.modeOf(c.T)
		h := hcd(uid(), plural(c.Pending, "update", "updates")+" on "+c.T.Name)
		if c.R != nil {
			h = h.withItems(c.R.Pending).withFoot("From the " + c.Spec.Title + " check, " + clockWord(c.R.Checked))
		}
		var items []string
		if c.R != nil {
			items = c.R.Pending
		}
		o.PendRows = append(o.PendRows, pendRow{c.T.ID, c.T.Name, c.Pending, modeLabels[mode], h, c.Checking, items})
	}
	return o
}

func (s *Server) dotRows(cs []card, skip map[int64]bool, sys int64) []dotRow {
	var out []dotRow
	next := runner.NextRun(time.Now(), s.Store.Setting("scan_time", "00:00"))
	for _, c := range cs {
		if skip[c.T.ID] || (sys != 0 && c.T.ID != sys) {
			continue
		}
		d := dotRow{ID: c.T.ID, Name: c.T.Name, Class: map[string]string{"ok": "ok", "updates": "warn", "failed": "bad"}[c.Status]}
		if d.Class == "" {
			d.Class = "none"
		}
		id := uid()
		switch c.Status {
		case "failed":
			n, ok := s.failRun(c.T.ID)
			h := hcd(id, c.T.Name+": last check failed", "When", clock(c.R.Checked), "Why", c.R.Err, "Last success", firstNonEmpty(ok, "not in the last 30 days"), "Next attempt", next.Format("Mon 15:04"))
			if n > 0 {
				h.Rows = append(h.Rows, HCRow{"In a row", plural(n, "failure", "failures")})
			}
			d.HC = h
		case "updates":
			d.HC = hcd(id, c.T.Name+": "+plural(c.Pending, "update", "updates")+" waiting").withItems(c.R.Pending).withFoot("Checked " + fmtAgo(c.R.Checked))
		case "ok":
			d.HC = hcd(id, c.T.Name+": up to date", "Last checked", clock(c.R.Checked), "Next check", next.Format("Mon 15:04"))
		default:
			d.HC = hcd(id, c.T.Name+": not checked yet")
		}
		out = append(out, d)
	}
	return out
}

func (s *Server) guestRows(cs []card, skip map[int64]bool, sys int64) (rows []ctrRow, total int) {
	for _, c := range cs {
		if skip[c.T.ID] || c.R == nil || (sys != 0 && c.T.ID != sys) {
			continue
		}
		for _, r := range c.R.Resources {
			if k, _ := kindFor(r.Type); k != "vm" && k != "lxc" {
				continue
			}
			total++
			if len(rows) < 14 {
				rows = append(rows, ctrRow{Name: r.Name, Status: r.Status, Host: c.T.Name, CPU: r.CPUPct, Mem: r.MemUsed})
			}
		}
	}
	return
}

func avgPeak(by []store.Sample, f func(store.Sample) int) (avg, peak int) {
	n, sum := 0, 0
	peak = -1
	for _, p := range by {
		v := f(p)
		if v < 0 {
			continue
		}
		n++
		sum += v
		if v > peak {
			peak = v
		}
	}
	if n == 0 {
		return -1, -1
	}
	return sum / n / 10, peak / 10
}

// gauges builds the CPU, memory and storage meters of each host's main resources, with a week of trend.
func (s *Server) gauges(cs []card, skip map[int64]bool, sys int64, figs map[string]bool) []gaugeRow {
	var out []gaugeRow
	now := time.Now()
	span := "24-hour"
	if s.Store.SampleKeepDays() == 7 {
		span = "7-day"
	}
	for _, c := range cs {
		if skip[c.T.ID] || (sys != 0 && c.T.ID != sys) {
			continue
		}
		names, by := s.Store.Samples(c.T.ID, now.AddDate(0, 0, -s.Store.SampleKeepDays()))
		sort.Strings(names)
		shown := 0
		for _, n := range names {
			pts := by[n]
			if len(pts) == 0 || shown >= 2 {
				continue
			}
			shown++
			g := gaugeRow{Host: c.T.Name, Name: n}
			add := func(key, label string, f func(store.Sample) int) {
				if !figs[key] {
					return
				}
				last := f(pts[len(pts)-1])
				if last < 0 {
					return
				}
				m := meter{Label: label, Now: last / 10, Class: "ok"}
				m.Avg, m.Peak = avgPeak(pts, f)
				m.Spark, _ = spark(pts, f)
				if m.Now >= 90 {
					m.Class = "bad"
				} else if m.Now >= 75 {
					m.Class = "warn"
				}
				m.HC = hcd(uid(), c.T.Name+" "+n+": "+label, "Now", strconv.Itoa(m.Now)+"%", span+" average", strconv.Itoa(m.Avg)+"%", span+" peak", strconv.Itoa(m.Peak)+"%")
				g.Meters = append(g.Meters, m)
			}
			add("cpu", "CPU", func(p store.Sample) int { return p.CPU })
			add("mem", "Memory", func(p store.Sample) int { return p.Mem })
			add("disk", "Storage", func(p store.Sample) int { return p.Disk })
			if len(g.Meters) > 0 {
				out = append(out, g)
			}
		}
	}
	return out
}

func figSet(w Widget, def wdef) map[string]bool {
	m := map[string]bool{}
	if v := w.Opt["figs"]; v != "" {
		for _, f := range strings.Split(v, ",") {
			m[f] = true
		}
		return m
	}
	for _, f := range def.Figs {
		m[f] = true
	}
	return m
}
