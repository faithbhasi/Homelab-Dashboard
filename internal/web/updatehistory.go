package web

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// event is one line of the update history on the Overview: what was updated, and what failed.
type event struct {
	At                      time.Time
	Class, Name, Text, When string
	Key                     string // the app and its system, when it is an update
}

// The labels of update jobs (see updates_ui.go, sched/window.go and sched/found.go) as the log keeps them, with the outcome behind.
var (
	updatedCtr = regexp.MustCompile(`^(?:Update|(?:Scheduled|Automatic) update of) container (.+?) on (.+?)(?:: (.*))?$`)
	updatedOS  = regexp.MustCompile(`^(?:Update the operating system of|Scheduled OS update of|Automatic update of) (.+?)(?:: (.*))?$`)
)

const historyRows = 6

// updateHistory reads the updates from the log, newest first. What a check noticed without Lighthouse having done it is in
// there too, and so are the days on which a system could not be checked.
func (s *Server) updateHistory() []event {
	var out []event
	now := time.Now()
	last := map[string]time.Time{}
	rows, _ := s.Store.Updates(now.AddDate(0, 0, -90))
	for _, a := range rows {
		m := updatedCtr.FindStringSubmatch(a.Detail)
		if m == nil {
			if m = updatedOS.FindStringSubmatch(a.Detail); m != nil {
				m = []string{m[0], m[1], m[1], m[2]}
			}
		}
		if m == nil {
			continue // a restart, or a script
		}
		e := event{At: a.TS, Name: m[1], Key: m[1] + "@" + m[2], Class: "ok", Text: "updated"}
		switch a.Action {
		case "job-failed":
			e.Class, e.Text = "bad", strings.TrimSuffix("update failed: "+m[3], ": ")
		case "job-rolled-back":
			e.Class, e.Text = "warn", "update failed, and the previous version was put back"
		default:
			if a.TS.After(last[e.Key]) {
				last[e.Key] = a.TS
			}
		}
		out = append(out, e)
	}
	// shortcut: only the newest update made outside Lighthouse is known for each container
	names := s.targetNames()
	its, _ := s.Store.Items(0)
	for _, i := range its {
		key := i.Detected.Name + "@" + names[i.TargetID]
		at := time.Unix(i.Detected.Patched, 0)
		if strings.HasPrefix(i.Detected.PatchedBy, "seen by a check") && at.Sub(last[key]) > time.Hour && now.Sub(at) < 90*24*time.Hour {
			out = append(out, event{At: at, Name: i.Detected.Name, Key: key, Class: "ok", Text: "updated outside Lighthouse"})
		}
	}
	days, _ := s.Store.History(30)
	for _, d := range days {
		if at, err := time.ParseInLocation("2006-01-02", d.Day, time.Local); err == nil && !d.OK && names[d.TargetID] != "" {
			out = append(out, event{At: at, Name: names[d.TargetID], Class: "bad", Text: "could not be checked", When: at.Format("Mon 2 Jan")})
		}
	}
	slices.SortStableFunc(out, func(a, b event) int { return b.At.Compare(a.At) })
	for i := range out {
		if out[i].When == "" {
			out[i].When = out[i].At.Format("Mon 2 Jan, 15:04")
		}
	}
	return out
}

const (
	graphDays = 14
	graphMax  = 96 // the height of the tallest bar, in pixels
	graphUnit = 16 // the most one update takes, so a quiet fortnight has small bars
)

type daySeg struct {
	Class string
	N, H  int
}

// dayBar is one day of the graph, its parts from top to bottom.
type dayBar struct {
	Title, Text, Day, Date string
	Total                  int
	Today                  bool
	Segs                   []daySeg
}

// updateDays counts the updates of each of the last days. An app counts once a day, by how its last update of that day
// ended, so one that failed and then went through is an update. What waits is a part of today's bar only. waited is
// how many were waiting at the last check of a day, and now how many wait at this moment.
func updateDays(evs []event, waited map[string]int, now int) []dayBar {
	type count struct{ ok, bad int }
	per, seen := map[string]count{}, map[string]bool{}
	for _, e := range evs { // newest first
		day := e.At.Format("2006-01-02")
		if e.Key == "" || seen[day+e.Key] {
			continue
		}
		seen[day+e.Key] = true
		c := per[day]
		if e.Class == "ok" {
			c.ok++
		} else {
			c.bad++
		}
		per[day] = c
	}
	n := time.Now()
	out, most := make([]dayBar, graphDays), 1
	for i := range out {
		at := time.Date(n.Year(), n.Month(), n.Day()-(graphDays-1-i), 12, 0, 0, 0, time.Local)
		day := at.Format("2006-01-02")
		c, d := per[day], dayBar{Title: at.Format("Mon 2 Jan"), Day: at.Format("Mon")[:2], Date: at.Format("2"), Today: i == graphDays-1}
		var say []string
		switch done := c.ok + c.bad; {
		case done == 0:
			if !d.Today || now == 0 {
				say = append(say, "No updates")
			}
		case c.bad == 0:
			say = append(say, plural(done, "update", "updates")+", all went through")
		default:
			say = append(say, plural(done, "update", "updates")+": "+strconv.Itoa(c.ok)+" updated, "+strconv.Itoa(c.bad)+" failed")
		}
		wait := 0
		if d.Today {
			d.Title = "Today"
			wait = max(0, now-c.bad) // what failed today still waits, and is in the bar already
			if now > 0 {
				say = append(say, strconv.Itoa(now)+" waiting now")
			}
		} else if w := waited[day]; w > 0 {
			say = append(say, plural(w, "was", "were")+" waiting at the end of the day")
		}
		d.Text = strings.Join(say, ". ")
		for _, g := range []daySeg{{"warn", wait, 0}, {"bad", c.bad, 0}, {"ok", c.ok, 0}} {
			if g.N > 0 {
				d.Segs, d.Total = append(d.Segs, g), d.Total+g.N
			}
		}
		most = max(most, d.Total)
		out[i] = d
	}
	for i := range out {
		for k := range out[i].Segs {
			g := &out[i].Segs[k]
			g.H = max(3, min(graphUnit*g.N, (graphMax-6)*g.N/most))
		}
	}
	return out
}

// waitedOn is how many updates the last check of each day found, over all systems.
func (s *Server) waitedOn() map[string]int {
	out := map[string]int{}
	rows, _ := s.Store.History(graphDays)
	for _, h := range rows {
		if out[h.Day] += h.Pending; h.Available != "" {
			out[h.Day]++
		}
	}
	return out
}
