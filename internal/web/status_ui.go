package web

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// The Status page: how reliably each system answered its daily check over 30 days, how its nodes, guests
// and pools have been trending for a week, and what needs attention now. Read-only.

func (s *Server) registerStatusRoutes() {
	s.mux.HandleFunc("GET /status", s.protected(s.statusPage))
}

type stripDay struct{ Class, Title string }

type trend struct {
	Name, CPU, Mem, Disk    string // polyline points, empty when there is nothing to draw
	CPUNow, MemNow, DiskNow string
}

type statusSys struct {
	T      *store.Target
	Strip  []stripDay
	Uptime string
	Trends []trend
}

func spark(pts []store.Sample, f func(store.Sample) int) (points, now string) {
	if len(pts) < 2 {
		return "", ""
	}
	t0, t1 := pts[0].TS.Unix(), pts[len(pts)-1].TS.Unix()
	if t1 == t0 {
		return "", ""
	}
	var b strings.Builder
	n := 0
	for _, p := range pts {
		v := f(p)
		if v < 0 {
			continue
		}
		x := float64(p.TS.Unix()-t0) / float64(t1-t0) * 100
		y := 22 - float64(v)/1000*20
		fmt.Fprintf(&b, "%.1f,%.1f ", x, y)
		n++
	}
	if n < 2 {
		return "", ""
	}
	last := f(pts[len(pts)-1])
	if last >= 0 {
		now = fmt.Sprintf("%.0f%%", float64(last)/10)
	}
	return strings.TrimSpace(b.String()), now
}

func (s *Server) statusPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	d := s.statusData(nil)
	d["Title"] = "Status"
	s.render(w, r, ses, "status", 200, d)
}

// statusData is the reliability strip, trends and attention list, shown on the Overview.
func (s *Server) statusData(skip map[int64]bool) map[string]any {
	ts, _ := s.Store.Targets()
	hist, _ := s.Store.History(store.HistoryDays)
	byDay := map[int64]map[string]bool{}
	for _, h := range hist {
		if byDay[h.TargetID] == nil {
			byDay[h.TargetID] = map[string]bool{}
		}
		byDay[h.TargetID][h.Day] = h.OK
	}
	now := time.Now()
	var systems []statusSys
	var attention []string
	results, _ := s.Store.Results()
	for _, t := range ts {
		if skip[t.ID] {
			continue
		}
		x := statusSys{T: t}
		ok, seen := 0, 0
		for i := 29; i >= 0; i-- {
			d := now.AddDate(0, 0, -i).Format("2006-01-02")
			v, has := byDay[t.ID][d]
			switch {
			case !has:
				x.Strip = append(x.Strip, stripDay{"none", d + ": no check"})
			case v:
				ok++
				seen++
				x.Strip = append(x.Strip, stripDay{"ok", d + ": ok"})
			default:
				seen++
				x.Strip = append(x.Strip, stripDay{"bad", d + ": check failed"})
			}
		}
		if seen > 0 {
			x.Uptime = fmt.Sprintf("%d%% of %d days", ok*100/seen, seen)
		} else {
			x.Uptime = "no checks yet"
		}
		names, by := s.Store.Samples(t.ID, now.AddDate(0, 0, -store.SampleDays))
		for _, n := range names {
			tr := trend{Name: n}
			tr.CPU, tr.CPUNow = spark(by[n], func(p store.Sample) int { return p.CPU })
			tr.Mem, tr.MemNow = spark(by[n], func(p store.Sample) int { return p.Mem })
			tr.Disk, tr.DiskNow = spark(by[n], func(p store.Sample) int { return p.Disk })
			if tr.CPU != "" || tr.Mem != "" || tr.Disk != "" {
				x.Trends = append(x.Trends, tr)
			}
		}
		if res := results[t.ID]; res != nil && !res.OK {
			attention = append(attention, t.Name+": the last check failed ("+res.Err+")")
		}
		systems = append(systems, x)
	}
	tasks, _ := s.Store.Tasks()
	for _, t := range tasks {
		if skip[t.TargetID] {
			continue
		}
		switch {
		case !t.Last.IsZero() && !t.LastOK:
			attention = append(attention, "Task "+t.Name+" failed: "+t.LastMsg)
		case t.Enabled && (t.Kind == "guest" || t.Kind == "script") && !s.Vault.Has(sched.VaultKey(t.ID)) && s.Store.TaskCred(t.ID) == "":
			attention = append(attention, "Task "+t.Name+" is not armed, so it will not run")
		}
	}
	return map[string]any{"Systems": systems, "Attention": attention}
}
