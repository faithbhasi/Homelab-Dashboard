package web

import (
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Data for the pages that show update status. The page layouts (Systems, Automation, Overview) call
// these and draw the result.

// updateInfo is what the Systems drawer and the Updates view need to know about one system.
type updateInfo struct {
	Mode       string // notify (locked), manual, armed, scheduled: internal, how a login is held
	ModeLabel  string
	Locked     bool   // locked to Notify only
	LastResult string // the last update job's outcome in a few words, or ""
	NextRun    time.Time
	CanUpdate  bool // Update now is switched on (the mode is Manual or higher)
	Stored     bool // an encrypted SSH login is stored
	Pending    int
}

// updateInfo reads the mode of a system and the state of its update jobs.
func (s *Server) updateInfo(t *store.Target) updateInfo {
	m := t.Mode()
	u := updateInfo{Mode: string(m), ModeLabel: m.Label(), CanUpdate: m.AtLeast(jobs.TrustManual), Locked: t.NotifyOnly(), Stored: s.Store.Cred("ssh:"+itoa(t.ID)) != ""}
	js, _ := s.Store.JobsByKind(jobs.KindOS, jobs.KindContainer)
	for _, j := range js {
		if j.TargetID != t.ID {
			continue
		}
		if j.State == jobs.Armed && !j.Paused && !j.Next.IsZero() && (u.NextRun.IsZero() || j.Next.Before(u.NextRun)) {
			u.NextRun = j.Next
		}
		if !j.LastRun.IsZero() || j.State.Terminal() {
			u.LastResult = resultText(j)
		}
	}
	if rs, err := s.Store.Results(); err == nil && rs[t.ID] != nil {
		u.Pending = len(rs[t.ID].Pending)
	}
	return u
}

func resultText(j *jobs.Job) string {
	switch {
	case j.State == jobs.Done:
		return "updated " + j.Name
	case j.State == jobs.RolledBack:
		return "rolled back " + j.Name
	case j.State == jobs.Failed:
		return "failed: " + j.Name
	case j.LastMsg != "":
		return j.Name + ": " + j.LastMsg
	}
	return ""
}

// containerPolicy is "auto", "manual" or "never" for one container: the person's choice, or the default
// for its kind (databases and DNS servers are never automatic).
func (s *Server) containerPolicy(tid int64, name, image string) string {
	return string(s.Store.ContainerPolicy(tid, name, image))
}

// updateRow is one system in the Patching and updates view.
type updateRow struct {
	T          *store.Target
	System     string
	Pending    int
	Checked    time.Time
	OK         bool
	Mode       string
	ModeLabel  string
	NextRun    time.Time
	LastResult string
}

// updatesView is the data behind the Patching and updates view: update status of every system, recent
// update jobs and the jobs that are armed and waiting.
func (s *Server) updatesView() (rows []updateRow, recent []jobListRow, armed []jobListRow) {
	ts, _ := s.Store.Targets()
	rs, _ := s.Store.Results()
	names := map[int64]string{}
	for _, t := range ts {
		names[t.ID] = t.Name
		u := s.updateInfo(t)
		row := updateRow{T: t, System: t.Name, Mode: u.Mode, ModeLabel: u.ModeLabel, NextRun: u.NextRun, LastResult: u.LastResult}
		if r := rs[t.ID]; r != nil {
			row.Pending, row.Checked, row.OK = len(r.Pending), r.Checked, r.OK
		}
		rows = append(rows, row)
	}
	list, _ := s.Store.Jobs(80)
	for _, j := range list {
		if j.Kind != jobs.KindOS && j.Kind != jobs.KindContainer {
			continue
		}
		r := jobListRow{J: j, System: names[j.TargetID], Pill: pillFor(j.State), When: whenText(j.When)}
		if j.State == jobs.Armed && !j.Paused {
			armed = append(armed, r)
		}
		if len(recent) < 30 {
			recent = append(recent, r)
		}
	}
	return rows, recent, armed
}

// duration is how long a finished job took, for the recent-jobs list.
func jobDuration(j *jobs.Job) string {
	if j.LastRun.IsZero() || j.Finished.IsZero() || j.Finished.Before(j.LastRun) {
		return ""
	}
	return j.Finished.Sub(j.LastRun).Round(time.Second).String()
}

// pendingFor lists the containers of a Docker system that have a pending update, from its last check.
func pendingContainers(r *store.ResultRow) map[string]bool {
	out := map[string]bool{}
	if r == nil {
		return out
	}
	for _, p := range r.Pending {
		if i := strings.Index(p, ": "); i > 0 {
			out[p[:i]] = true
		}
	}
	return out
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func parseAuthorizedKey(line string) (ssh.PublicKey, string, []string, string, error) {
	pk, c, o, rest, err := ssh.ParseAuthorizedKey([]byte(line))
	return pk, c, o, string(rest), err
}

func checksFingerprint(pk ssh.PublicKey) string { _, f := checks.HostKeyLine(pk); return f }
