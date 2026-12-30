package web

import (
	"strconv"
	"strings"
	"time"

	jobspkg "github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
)

// armedItems are the update jobs that are armed for a time or repeat in a window: they belong in the
// Schedules list next to the scheduled tasks, each with a Cancel.
func (s *Server) armedItems() []autoItem {
	list, _ := s.Store.ActiveJobs()
	names := s.targetNames()
	var out []autoItem
	for _, x := range list {
		if x.Kind != jobspkg.KindOS && x.Kind != jobspkg.KindContainer {
			continue
		}
		sp := planOf(x)
		machine := x.Kind == jobspkg.KindOS && x.P("handoff") == "1" // from an older version: its timer is on the machine
		jr := &jobRow{ID: x.ID, Target: names[x.TargetID], State: string(x.State), Mode: x.Label, Starts: x.Next, Next: x.Next, Addr: sp.Addr, JobID: sp.JobID,
			Machine: machine, Result: x.LastMsg, When: whenSummary(x, time.Now())}
		it := autoItem{Kind: "update", ID: x.ID, Name: x.Label, Target: names[x.TargetID], Next: x.Next, Last: x.LastRun, State: "armed", When: jr.When, Job: jr}
		if x.State == jobspkg.Running || x.State == jobspkg.Verifying {
			it.State = "running"
		} else if x.Waiting() {
			it.State, it.When = stateWord(x), "Starts when its turn comes"
		}
		out = append(out, it)
	}
	ts, _ := s.Store.Targets()
	for _, t := range ts { // these have no next time, so no armed job stands for them
		if sched.WindowOf(t).Found && autoText(t) != "" {
			out = append(out, autoItem{Kind: "found", ID: t.ID, Name: "Automatic updates", Target: t.Name, State: "on"})
		}
	}
	return out
}

// jobTableRow is one line of the Jobs view.
type jobTableRow struct {
	ID       int64
	Started  time.Time
	Target   string
	What     string
	State    string
	Pill     string
	Duration time.Duration
	Step     string // the step that failed
	Err      string // the first error line
	Retry    string // a link that opens the update dialog again, when the job can be retried
}

// jobTable lists the newest jobs, one table: when each started, what it did, how long it took and, for a
// failure, which step failed and why. The bool says whether a job is still running (the page refreshes).
func (s *Server) jobTable(f string) ([]jobTableRow, bool) {
	list, _ := s.Store.Jobs(100)
	names := s.targetNames()
	var out []jobTableRow
	live := false
	for _, j := range list {
		failed := j.State == jobspkg.Failed || j.State == jobspkg.RolledBack
		switch {
		case f == "running" && !j.State.Live(), f == "failed" && !failed, f == "done" && j.State != jobspkg.Done:
			continue
		}
		live = live || j.State.Live()
		row := jobTableRow{ID: j.ID, Started: j.LastRun, Target: names[j.TargetID], What: j.Label, State: stateWord(j), Pill: pillFor(j.State)}
		if !j.Finished.IsZero() && !j.LastRun.IsZero() {
			row.Duration = j.Finished.Sub(j.LastRun).Round(time.Second)
		}
		if failed {
			row.Step, row.Err = s.failureOf(j)
		}
		row.Retry = retryLink(j)
		out = append(out, row)
	}
	return out, live
}

// failureOf finds the step that failed (the last thing logged before the first error) and the first error line.
func (s *Server) failureOf(j *jobspkg.Job) (step, errLine string) {
	ls, _ := s.Store.JobLog(j.ID, 0)
	prev := ""
	for _, l := range ls {
		if l.Level == "error" {
			errLine = l.Line
			break
		}
		if l.Level != "out" {
			prev = l.Line
		}
	}
	if errLine == "" {
		errLine = firstLine(j.LastMsg)
	}
	return firstLine(prev), errLine
}

func firstLine(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, '\n'); i >= 0 {
		v = v[:i]
	}
	if len(v) > 200 {
		v = v[:200] + "…"
	}
	return v
}

// retryLink opens the same update in the update dialog again. Only updates that did not finish can be retried.
func retryLink(j *jobspkg.Job) string {
	switch j.State {
	case jobspkg.Failed, jobspkg.RolledBack, jobspkg.Cancelled, jobspkg.Skipped:
	default:
		return ""
	}
	if j.Action != "update" {
		return ""
	}
	tid := strconv.FormatInt(j.TargetID, 10)
	sel := ""
	switch j.Kind {
	case jobspkg.KindOS:
		sel = tid
	case jobspkg.KindContainer, jobspkg.KindDocker:
		if j.Subject != "" {
			sel = tid + ":c:" + j.Subject
		}
	case jobspkg.KindGuest:
		if j.Node != "" && j.CType != "" && j.Subject != "" {
			sel = tid + ":g:" + j.Node + ":" + j.CType + ":" + j.Subject
		}
	}
	if sel == "" {
		return ""
	}
	return "/updates/start?sel=" + urlQuery(sel)
}
