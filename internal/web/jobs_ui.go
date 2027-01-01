package web

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/lighthouse/internal/jobs"
	"github.com/faithbhasi/lighthouse/internal/sched"
	"github.com/faithbhasi/lighthouse/internal/store"
)

// The Jobs page lists everything Lighthouse has done or is going to do. A job opens in a drawer with
// its live log. The page refreshes by itself while a job is running, with no JavaScript.

func (s *Server) registerJobRoutes() {
	s.mux.HandleFunc("GET /jobs", s.protected(s.jobsPage))
	s.mux.HandleFunc("GET /jobs/{id}", s.protected(s.jobsPage))
	s.mux.HandleFunc("POST /jobs/{id}/cancel", s.protected(s.jobCancel))
	s.registerStreamRoute()
	s.registerLiveRoute()
	s.registerUpdateRoutes()
}

type jobListRow struct {
	J      *jobs.Job
	System string
	State  string
	Pill   string
	When   string
}

type logRow struct {
	Time  string
	Level string
	Line  string
}

// stateWord is the state as the pages name it: an update confirmed for now is not armed, it waits for its turn.
func stateWord(j *jobs.Job) string {
	if j.Waiting() {
		return "waiting"
	}
	return string(j.State)
}

func pillFor(st jobs.State) string {
	switch st {
	case jobs.Done:
		return "ok"
	case jobs.Armed, jobs.Running, jobs.Verifying, jobs.Preview:
		return "updates"
	}
	return "failed"
}

func whenText(w jobs.When) string {
	switch w.Mode {
	case jobs.ModeNow:
		return "Now"
	case jobs.ModeAt:
		return w.At.Format("Mon 2 Jan 15:04")
	case jobs.ModeWindow:
		t := sentence(w.Text())
		if w.Length > 0 {
			t += " for " + w.Length.String()
		}
		return t
	}
	return ""
}

func (s *Server) targetNames() map[int64]string {
	names := map[int64]string{}
	ts, _ := s.Store.Targets()
	for _, t := range ts {
		names[t.ID] = t.Name
	}
	return names
}

func (s *Server) jobsPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if r.PathValue("id") == "" { // the list of jobs is the Jobs view of Automation
		redirect(w, r, "/automation?view=jobs")
		return
	}
	s.renderJobs(w, r, ses, 0, "", 200)
}

func (s *Server) renderJobs(w http.ResponseWriter, r *http.Request, ses *Sess, open int64, errMsg string, status int) {
	if open == 0 {
		open, _ = strconv.ParseInt(r.PathValue("id"), 10, 64)
	}
	names := s.targetNames()
	list, _ := s.Store.Jobs(60)
	var rows []jobListRow
	live := false
	for _, j := range list {
		rows = append(rows, jobListRow{J: j, System: names[j.TargetID], State: stateWord(j), Pill: pillFor(j.State), When: whenText(j.When)})
		live = live || j.State.Live()
	}
	data := map[string]any{"Title": "Jobs", "View": "jobs", "Rows": rows, "Flash": flashFrom(r), "Error": errMsg, "Busy": s.Sched.Engine.Current(),
		"Local": !strings.HasPrefix(ses.User.Name, "oidc:")}
	if open != 0 {
		j, err := s.Store.Job(open)
		if err != nil {
			s.fail(w, r, ses, 404, "No such job.")
			return
		}
		var lines []logRow
		ls, _ := s.Store.JobLog(j.ID, 0)
		for _, l := range ls {
			lines = append(lines, logRow{l.TS.Format("15:04:05"), l.Level, l.Line})
		}
		data["Job"] = jobListRow{J: j, System: names[j.TargetID], State: stateWord(j), Pill: pillFor(j.State), When: whenText(j.When)}
		data["Log"] = lines
		if n := len(ls); n > 0 {
			data["LogAfter"] = ls[n-1].ID
		}
		data["Stream"] = !j.State.Terminal()
		data["Commands"] = j.P("commands")
		data["CanCancel"] = (j.State == jobs.Armed || j.State == jobs.Preview) && j.P("handoff") != "1"
		data["CanRollback"] = j.Kind == jobs.KindContainer && j.P("prev_image") != "" && j.P("self") != "1" && (j.State == jobs.Failed || j.State == jobs.Done) && j.Action == "update"
		data["CanRun"] = j.State == jobs.Preview
		if tg, err := s.Store.Target(j.TargetID); err == nil {
			_, data["SSHUser"] = s.guessLogin(tg)
			data["NeedLogin"] = tg.Mode() == jobs.TrustManual
		}
		live = live || j.State.Live()
		data["Title"] = j.Name
	}
	// The log streams in by itself (livelog.js); without JavaScript the page reloads every few seconds instead.
	data["NoscriptRefresh"] = live
	s.render(w, r, ses, "jobs", status, data)
}

func (s *Server) jobCancel(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	j, err := s.Store.Job(id)
	if err != nil {
		s.fail(w, r, ses, 404, "No such job.")
		return
	}
	if j.P("handoff") == "1" && j.State == jobs.Armed {
		s.fail(w, r, ses, 400, "This job runs from a timer on the machine itself. Cancel it under Automation, Schedules, which removes the timer.")
		return
	}
	if code, msg := s.act(r, ses); code != 0 {
		s.renderJobs(w, r, ses, id, msg, code)
		return
	}
	if err := s.Sched.Engine.Cancel(j, s.actor(ses), ""); err != nil {
		s.renderJobs(w, r, ses, id, err.Error(), 409)
		return
	}
	s.Vault.Wipe(jobVaultKey(j.ID))
	if n := localPath(r.FormValue("next"), ""); n != "" {
		redirect(w, r, n+map[bool]string{true: "&", false: "?"}[strings.Contains(n, "?")]+"m="+flashCode("job-cancelled"))
		return
	}
	redirect(w, r, "/jobs/"+strconv.FormatInt(j.ID, 10)+flashParam("job-cancelled"))
}

// jobVaultKey is where the login typed for one job is held in memory.
func jobVaultKey(id int64) string { return sched.JobKey(id) }

var _ = time.Now
var _ = store.MaxTasks
