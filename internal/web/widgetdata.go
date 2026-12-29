package web

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// The data each system-backed widget draws. It is built once per page from the same cards the rest of
// the app uses, so a widget never disagrees with the Systems page.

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

// checkState is what the top bar says about the last check.
type checkState struct {
	Last    time.Time
	Running bool
	Again   int // systems being checked again after a change
}

func (s *Server) checkState(cs []card) checkState {
	o := checkState{Running: s.Runner.Running() || s.rescanPending()}
	for _, c := range cs {
		if c.R != nil && c.R.Checked.After(o.Last) {
			o.Last = c.R.Checked
		}
		if c.Checking {
			o.Again++
		}
	}
	return o
}

// ringPart is one arc of the ring; the path length is the number of systems.
type ringPart struct {
	Class, Dash string
	Off         float64
}

// healthView is the Health widget. Every row of the systems table counts once: a problem (unreachable, failed or a check
// that failed) before an update, an update before up to date.
type healthView struct {
	Total, OK, Waiting, Bad, Off, Unknown, Failing int
	What                                           string // "4 hosts, 10 containers"
	Ring                                           []ringPart
	Job                                            string
	At                                             time.Time
}

func (s *Server) healthView(groups []sysGroup) *healthView {
	h := &healthView{}
	kinds := map[string]int{}
	for _, r := range (sysView{}).flat(groups) {
		h.Total++
		kinds[r.Kind]++
		if r.UpdKind == "failed" {
			h.Failing++
		}
		switch {
		case r.State == "bad" || r.UpdKind == "failed":
			h.Bad++
		case r.State == "off":
			h.Off++
		case r.UpdKind == "pending" && r.C.T.Kind == "docker" && r.Kind == "host": // its containers' rows say so
			h.OK++
		case r.UpdKind == "pending":
			h.Waiting++
		case r.UpdKind == "":
			h.Unknown++
		default:
			h.OK++
		}
	}
	var what []string
	for _, k := range [][3]string{{"host", "host", "hosts"}, {"vm", "VM", "VMs"}, {"lxc", "LXC", "LXCs"}, {"container", "container", "containers"}} {
		if n := kinds[k[0]]; n > 0 {
			what = append(what, plural(n, k[1], k[2]))
		}
	}
	h.What = strings.Join(what, ", ")
	at, gap := 0, float64(h.Total)*.011
	for _, p := range []struct {
		n     int
		class string
	}{{h.OK, "ok"}, {h.Waiting, "warn"}, {h.Bad, "bad"}, {h.Off, "off"}, {h.Unknown, "none"}} {
		if p.n == 0 {
			continue
		}
		if p.n == h.Total {
			gap = 0
		}
		h.Ring = append(h.Ring, ringPart{p.class, fmt.Sprintf("%.3f %d", max(float64(p.n)-gap, float64(p.n)/2), h.Total), -float64(at)})
		at += p.n
	}
	h.Job, h.At = "Nightly check", runner.NextRun(time.Now(), s.Store.Setting("scan_time", "00:00"))
	first := time.Time{}
	js, _ := s.Store.ActiveJobs()
	for _, j := range js {
		if j.State == jobs.Armed && !j.Paused && !j.Next.IsZero() && (first.IsZero() || j.Next.Before(first)) {
			first = j.Next
			h.Job, h.At = orStr(j.Name, j.Label), j.Next
		}
	}
	return h
}

type ovData struct {
	Attn     []attnItem
	TaskAttn []string
	Pending  bool   // something can be updated from here
	Guide    string // how far the setup guide is, while it is not finished
}

func (o *ovData) Count() int {
	n := len(o.Attn) + len(o.TaskAttn)
	if o.Guide != "" {
		n++
	}
	return n
}

func (s *Server) overviewData(cs []card, sys int64) *ovData {
	o := &ovData{}
	for _, c := range cs {
		if sys != 0 && c.T.ID != sys {
			continue
		}
		for _, is := range containerIssues(c) {
			o.Attn = append(o.Attn, attnItem{Kind: "failed", ID: c.T.ID, Name: is.Name + " on " + c.T.Name, Text: is.Text})
		}
		switch c.Status {
		case "failed":
			txt := "The last check failed."
			if c.R != nil && c.R.Err != "" {
				txt = c.R.Err
			}
			o.Attn = append(o.Attn, attnItem{Kind: "failed", ID: c.T.ID, Name: c.T.Name, Text: txt})
		case "updates":
			o.Attn = append(o.Attn, attnItem{Kind: "updates", ID: c.T.ID, Name: c.T.Name, Text: updateText(c)})
			o.Pending = true
		}
	}
	if sys == 0 {
		o.TaskAttn = s.taskAttention()
		if pending, done, total := s.guidePending(); pending {
			o.Guide = fmt.Sprintf("%d of %d steps done", done, total)
		}
	}
	return o
}

func (s *Server) dotRows(cs []card, sys int64) []dotRow {
	var out []dotRow
	next := runner.NextRun(time.Now(), s.Store.Setting("scan_time", "00:00"))
	for _, c := range cs {
		if sys != 0 && c.T.ID != sys {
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

func (s *Server) guestRows(cs []card, sys int64) (rows []ctrRow, total int) {
	for _, c := range cs {
		if c.R == nil || (sys != 0 && c.T.ID != sys) {
			continue
		}
		for _, r := range c.R.Resources {
			if k, _ := kindFor(r.Type); k != "vm" && k != "lxc" {
				continue
			}
			total++
			if len(rows) < 14 {
				rows = append(rows, ctrRow{Name: r.Name, Status: statusWord(r), Host: c.T.Name, CPU: r.CPUPct, Mem: r.MemUsed})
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
func (s *Server) gauges(cs []card, sys int64, figs map[string]bool) []gaugeRow {
	var out []gaugeRow
	now := time.Now()
	span := "24-hour"
	if s.Store.SampleKeepDays() == 7 {
		span = "7-day"
	}
	for _, c := range cs {
		if sys != 0 && c.T.ID != sys {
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
