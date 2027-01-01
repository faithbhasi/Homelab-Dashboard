package web

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

// event is one line of the update history on the Overview: what was updated, and what failed.
type event struct {
	At                      time.Time
	Class, Name, Text, When string
}

// The labels of update jobs (see updates_ui.go, sched/window.go and sched/found.go) as the log keeps them, with the outcome behind.
var (
	updatedCtr = regexp.MustCompile(`^(?:Update|(?:Scheduled|Automatic) update of) container (.+?) on .+?(?:: (.*))?$`)
	updatedOS  = regexp.MustCompile(`^(?:Update the operating system of|Scheduled OS update of|Automatic update of) (.+?)(?:: (.*))?$`)
)

const historyRows = 10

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
			m = updatedOS.FindStringSubmatch(a.Detail)
		}
		if m == nil {
			continue // a restart, or a script
		}
		e := event{At: a.TS, Name: m[1], Class: "ok", Text: "updated"}
		switch a.Action {
		case "job-failed":
			e.Class, e.Text = "bad", strings.TrimSuffix("update failed: "+m[2], ": ")
		case "job-rolled-back":
			e.Class, e.Text = "warn", "update failed, and the previous version was put back"
		default:
			if a.TS.After(last[m[1]]) {
				last[m[1]] = a.TS
			}
		}
		out = append(out, e)
	}
	// shortcut: only the newest update made outside Lighthouse is known for each container
	its, _ := s.Store.Items(0)
	for _, i := range its {
		at := time.Unix(i.Detected.Patched, 0)
		if strings.HasPrefix(i.Detected.PatchedBy, "seen by a check") && at.Sub(last[i.Detected.Name]) > time.Hour && now.Sub(at) < 90*24*time.Hour {
			out = append(out, event{At: at, Name: i.Detected.Name, Class: "ok", Text: "updated outside Lighthouse"})
		}
	}
	names := s.targetNames()
	days, _ := s.Store.History(30)
	for _, d := range days {
		if at, err := time.ParseInLocation("2006-01-02", d.Day, time.Local); err == nil && !d.OK && names[d.TargetID] != "" {
			out = append(out, event{At: at, Name: names[d.TargetID], Class: "bad", Text: "could not be checked", When: at.Format("Mon 2 Jan")})
		}
	}
	slices.SortStableFunc(out, func(a, b event) int { return b.At.Compare(a.At) })
	out = out[:min(len(out), historyRows)]
	for i := range out {
		if out[i].When == "" {
			out[i].When = out[i].At.Format("Mon 2 Jan, 15:04")
		}
	}
	return out
}
