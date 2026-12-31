package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/faithbhasi/lighthouse/internal/jobs"
)

// The jobs tables hold every patch hand-off, update, power action, schedule and script run (see
// internal/jobs). Older databases kept these in the runs and tasks tables: Open copies them across
// once (migrateLegacy) and leaves the old tables untouched.

const jobSchema = `
CREATE TABLE IF NOT EXISTS jobs(
  id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, kind TEXT NOT NULL, target_id INTEGER NOT NULL,
  action TEXT NOT NULL, subject TEXT NOT NULL DEFAULT '', node TEXT NOT NULL DEFAULT '', ctype TEXT NOT NULL DEFAULT '',
  label TEXT NOT NULL DEFAULT '', params TEXT NOT NULL DEFAULT '{}', when_json TEXT NOT NULL DEFAULT '{}',
  guard_json TEXT NOT NULL DEFAULT '{}', trust TEXT NOT NULL DEFAULT 'notify', state TEXT NOT NULL,
  paused INTEGER NOT NULL DEFAULT 0, actor TEXT NOT NULL DEFAULT '', batch TEXT NOT NULL DEFAULT '', rank INTEGER NOT NULL DEFAULT 0,
  next_run INTEGER NOT NULL DEFAULT 0, last_run INTEGER NOT NULL DEFAULT 0, last_ok INTEGER NOT NULL DEFAULT 0,
  last_msg TEXT NOT NULL DEFAULT '', created INTEGER NOT NULL, updated INTEGER NOT NULL, finished INTEGER NOT NULL DEFAULT 0,
  cred_sealed TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS jobs_state ON jobs(state);
CREATE TABLE IF NOT EXISTS job_log(
  id INTEGER PRIMARY KEY AUTOINCREMENT, job_id INTEGER NOT NULL, ts INTEGER NOT NULL, level TEXT NOT NULL, line TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS job_log_job ON job_log(job_id, id);
CREATE TABLE IF NOT EXISTS creds(key TEXT PRIMARY KEY, sealed TEXT NOT NULL, changed INTEGER NOT NULL);
`

const jobCols = `id,name,kind,target_id,target_kind,action,subject,node,ctype,label,params,when_json,guard_json,trust,state,paused,actor,batch,rank,next_run,last_run,last_ok,last_msg,created,updated,finished`

// tsz is ts, but a zero time is stored as 0.
func tsz(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fromTs(n int64) time.Time {
	if n <= 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

func scanJob(sc rowScanner) (*jobs.Job, error) {
	var j jobs.Job
	var params, when, guard, kind, trust, state string
	var paused, ok int
	var next, last, created, updated, fin int64
	if err := sc.Scan(&j.ID, &j.Name, &kind, &j.TargetID, &j.TargetKind, &j.Action, &j.Subject, &j.Node, &j.CType, &j.Label, &params, &when, &guard, &trust, &state,
		&paused, &j.Actor, &j.Batch, &j.Rank, &next, &last, &ok, &j.LastMsg, &created, &updated, &fin); err != nil {
		return nil, err
	}
	j.Kind, j.Trust, j.State = jobs.Kind(kind), jobs.Trust(trust), jobs.State(state)
	if j.TargetKind == "" { // a job from before the target picker
		j.TargetKind = j.DefaultTargetKind()
	}
	j.Params = map[string]string{}
	json.Unmarshal([]byte(params), &j.Params)
	json.Unmarshal([]byte(when), &j.When)
	json.Unmarshal([]byte(guard), &j.Guard)
	j.Paused, j.LastOK = paused == 1, ok == 1
	j.Next, j.LastRun, j.Created, j.Updated, j.Finished = fromTs(next), fromTs(last), fromTs(created), fromTs(updated), fromTs(fin)
	return &j, nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// SaveJob inserts a job (ID 0, the new id is set on j) or updates an existing one.
func (s *Store) SaveJob(j *jobs.Job) error {
	params, _ := json.Marshal(j.Params)
	when, _ := json.Marshal(j.When)
	guard, _ := json.Marshal(j.Guard)
	now := time.Now()
	if j.Created.IsZero() {
		j.Created = now
	}
	j.Updated = now
	if j.TargetKind == "" {
		j.TargetKind = j.DefaultTargetKind()
	}
	msg := j.LastMsg
	if len(msg) > 300 {
		msg = msg[:300]
	}
	if j.ID == 0 {
		r, err := s.db.Exec(`INSERT INTO jobs(name,kind,target_id,target_kind,action,subject,node,ctype,label,params,when_json,guard_json,trust,state,paused,actor,batch,rank,next_run,last_run,last_ok,last_msg,created,updated,finished)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			j.Name, string(j.Kind), j.TargetID, j.TargetKind, j.Action, j.Subject, j.Node, j.CType, j.Label, string(params), string(when), string(guard), string(j.Trust), string(j.State),
			b2i(j.Paused), j.Actor, j.Batch, j.Rank, tsz(j.Next), tsz(j.LastRun), b2i(j.LastOK), msg, tsz(j.Created), tsz(j.Updated), tsz(j.Finished))
		if err != nil {
			return err
		}
		j.ID, err = r.LastInsertId()
		return err
	}
	_, err := s.db.Exec(`UPDATE jobs SET name=?,kind=?,target_id=?,target_kind=?,action=?,subject=?,node=?,ctype=?,label=?,params=?,when_json=?,guard_json=?,trust=?,state=?,paused=?,actor=?,batch=?,rank=?,next_run=?,last_run=?,last_ok=?,last_msg=?,updated=?,finished=? WHERE id=?`,
		j.Name, string(j.Kind), j.TargetID, j.TargetKind, j.Action, j.Subject, j.Node, j.CType, j.Label, string(params), string(when), string(guard), string(j.Trust), string(j.State),
		b2i(j.Paused), j.Actor, j.Batch, j.Rank, tsz(j.Next), tsz(j.LastRun), b2i(j.LastOK), msg, tsz(j.Updated), tsz(j.Finished), j.ID)
	return err
}

// Job reads one job.
func (s *Store) Job(id int64) (*jobs.Job, error) {
	return scanJob(s.db.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE id=?`, id))
}

func (s *Store) jobsWhere(where string, args ...any) ([]*jobs.Job, error) {
	rows, err := s.db.Query(`SELECT `+jobCols+` FROM jobs `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*jobs.Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// Jobs lists the newest jobs first. Jobs still in the preview state are left out: nobody confirmed them.
func (s *Store) Jobs(n int) ([]*jobs.Job, error) {
	return s.jobsWhere(`WHERE state<>'preview' ORDER BY updated DESC, id DESC LIMIT ?`, n)
}

// JobsByKind lists jobs of some kinds, oldest first, previews left out.
func (s *Store) JobsByKind(kinds ...jobs.Kind) ([]*jobs.Job, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	q := make([]string, len(kinds))
	args := make([]any, len(kinds))
	for i, k := range kinds {
		q[i], args[i] = "?", string(k)
	}
	return s.jobsWhere(`WHERE state<>'preview' AND kind IN (`+strings.Join(q, ",")+`) ORDER BY id`, args...)
}

// ActiveJobs lists jobs that are armed, running or verifying.
func (s *Store) ActiveJobs() ([]*jobs.Job, error) {
	return s.jobsWhere(`WHERE state IN ('armed','running','verifying') ORDER BY id`)
}

// JobsOf returns every job of one system.
func (s *Store) JobsOf(target int64) ([]*jobs.Job, error) {
	return s.jobsWhere(`WHERE target_id=?`, target)
}

// JobsInBatch lists the jobs confirmed together, in run order.
func (s *Store) JobsInBatch(batch string) ([]*jobs.Job, error) {
	if batch == "" {
		return nil, nil
	}
	return s.jobsWhere(`WHERE batch=? ORDER BY rank, name, id`, batch)
}

// DeleteJob removes a job and its log.
func (s *Store) DeleteJob(id int64) error {
	for _, q := range []string{`DELETE FROM job_log WHERE job_id=?`, `DELETE FROM jobs WHERE id=?`} {
		if _, err := s.db.Exec(q, id); err != nil {
			return err
		}
	}
	return nil
}

// LogLine is one line of a job's log.
type LogLine struct {
	ID    int64
	TS    time.Time
	Level string // info, out, error
	Line  string
}

// MaxJobLog is how many lines a job keeps. When it is full the oldest lines make room.
const MaxJobLog = 2000

// AddLog appends a line to a job's log.
func (s *Store) AddLog(jobID int64, level, line string) error {
	if _, err := s.db.Exec(`INSERT INTO job_log(job_id,ts,level,line) VALUES(?,?,?,?)`, jobID, ts(time.Now()), level, line); err != nil {
		return err
	}
	s.db.Exec(`DELETE FROM job_log WHERE job_id=? AND id <= (SELECT MAX(id) FROM job_log WHERE job_id=?) - ?`, jobID, jobID, MaxJobLog)
	s.logMu.Lock()
	if s.logWake != nil {
		close(s.logWake)
		s.logWake = nil
	}
	s.logMu.Unlock()
	return nil
}

// LogWake returns a channel that is closed the next time any job log line is added. Take it before reading the log,
// so a line added in between is not missed.
func (s *Store) LogWake() <-chan struct{} {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	if s.logWake == nil {
		s.logWake = make(chan struct{})
	}
	return s.logWake
}

// JobLog returns a job's log lines with an id above after, oldest first.
func (s *Store) JobLog(jobID, after int64) ([]LogLine, error) {
	rows, err := s.db.Query(`SELECT id,ts,level,line FROM job_log WHERE job_id=? AND id>? ORDER BY id`, jobID, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LogLine
	for rows.Next() {
		var l LogLine
		var t int64
		if err := rows.Scan(&l.ID, &t, &l.Level, &l.Line); err != nil {
			return nil, err
		}
		l.TS = time.Unix(t, 0)
		out = append(out, l)
	}
	return out, rows.Err()
}

// JobCredAAD binds a stored job credential to its job.
func JobCredAAD(id int64) string { return "task-cred:" + itoa(id) }

// ---- stored credentials (always sealed by the caller with the master key)

// CredAAD binds a sealed credential to its key.
func CredAAD(key string) string { return "cred:" + key }

// RestartPrefix and the id of a system: what its saved login last read about a waiting restart.
const RestartPrefix = "restart:"

// BootPrefix and the id of a system: when that login last read that the machine had started, in unix seconds.
const BootPrefix = "boot:"

// GitPrefix, the id of a system, ":" and a container name: what its last build on the machine used.
const GitPrefix = "git:"

// SetCred keeps a sealed credential under key. An empty value removes it. What was read with the login before goes too.
func (s *Store) SetCred(key, sealed string) error {
	if id, ok := strings.CutPrefix(key, "ssh:"); ok {
		if _, err := s.db.Exec(`DELETE FROM settings WHERE k IN (?,?)`, RestartPrefix+id, BootPrefix+id); err != nil {
			return err
		}
	}
	if sealed == "" {
		_, err := s.db.Exec(`DELETE FROM creds WHERE key=?`, key)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO creds(key,sealed,changed) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET sealed=excluded.sealed, changed=excluded.changed`, key, sealed, ts(time.Now()))
	return err
}

// Cred returns the sealed credential under key, or "".
func (s *Store) Cred(key string) string {
	var v string
	if err := s.db.QueryRow(`SELECT sealed FROM creds WHERE key=?`, key).Scan(&v); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	return v
}

// CredKeys lists the keys that start with prefix, with when each was set.
func (s *Store) CredKeys(prefix string) map[string]time.Time {
	out := map[string]time.Time{}
	rows, err := s.db.Query(`SELECT key,changed FROM creds WHERE substr(key,1,?)=?`, len(prefix), prefix)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var c int64
		rows.Scan(&k, &c)
		out[k] = time.Unix(c, 0)
	}
	return out
}

// ClearCreds erases every stored credential whose key starts with prefix.
func (s *Store) ClearCreds(prefix string) error {
	_, err := s.db.Exec(`DELETE FROM creds WHERE substr(key,1,?)=?`, len(prefix), prefix)
	return err
}

// PruneJobs drops previews nobody confirmed and old finished one-off jobs with their logs.
func (s *Store) PruneJobs(now time.Time) {
	s.db.Exec(`DELETE FROM job_log WHERE job_id IN (SELECT id FROM jobs WHERE state='preview' AND created < ?)`, ts(now.Add(-24*time.Hour)))
	s.db.Exec(`DELETE FROM jobs WHERE state='preview' AND created < ?`, ts(now.Add(-24*time.Hour)))
	old := ts(now.AddDate(0, 0, -RunDays))
	s.db.Exec(`DELETE FROM job_log WHERE job_id IN (SELECT id FROM jobs WHERE finished > 0 AND finished < ? AND when_json NOT LIKE '%"window"%')`, old)
	s.db.Exec(`DELETE FROM jobs WHERE finished > 0 AND finished < ? AND when_json NOT LIKE '%"window"%'`, old)
	s.db.Exec(`DELETE FROM job_log WHERE job_id NOT IN (SELECT id FROM jobs)`)
}

// ---- migration from the runs and tasks tables

const settingJobsMigrated = "jobs_migrated"

// migrateLegacy copies scheduled tasks and patch runs into the jobs table, once. Task ids are kept,
// because a stored task credential is sealed to its id. The old tables are left as they are.
func (s *Store) migrateLegacy() error {
	if s.Setting(settingJobsMigrated, "") == "1" {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT ` + taskCols + `, cred_sealed FROM tasks ORDER BY id`)
	if err != nil {
		return err
	}
	type legacy struct {
		t    *Task
		cred string
	}
	var ts_ []legacy
	for rows.Next() {
		var t Task
		var en, ok int
		var next, last, created int64
		var cred string
		if err := rows.Scan(&t.ID, &t.Name, &t.Kind, &t.TargetID, &t.Node, &t.CType, &t.Subject, &t.Label, &t.Action, &t.When.Days, &t.When.Start, &en, &next, &last, &ok, &t.LastMsg, &created, &cred); err != nil {
			rows.Close()
			return err
		}
		t.When.Mode, t.Enabled, t.LastOK = jobs.ModeWindow, en == 1, ok == 1
		t.Next, t.Last, t.Created = fromTs(next), fromTs(last), fromTs(created)
		ts_ = append(ts_, legacy{&t, cred})
	}
	rows.Close()
	for _, l := range ts_ {
		j := taskToJob(l.t)
		when, _ := json.Marshal(j.When)
		guard, _ := json.Marshal(j.Guard)
		params, _ := json.Marshal(j.Params)
		if _, err := tx.Exec(`INSERT INTO jobs(id,name,kind,target_id,action,subject,node,ctype,label,params,when_json,guard_json,trust,state,paused,actor,next_run,last_run,last_ok,last_msg,created,updated,cred_sealed)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			j.ID, j.Name, string(j.Kind), j.TargetID, j.Action, j.Subject, j.Node, j.CType, j.Label, string(params), string(when), string(guard), string(j.Trust), string(j.State),
			b2i(j.Paused), "migrated", tsz(j.Next), tsz(j.LastRun), b2i(j.LastOK), j.LastMsg, tsz(j.Created), time.Now().Unix(), l.cred); err != nil {
			return err
		}
	}
	rrows, err := tx.Query(`SELECT id,kind,state,plan,log,started,finished FROM runs ORDER BY id`)
	if err != nil {
		return err
	}
	var runs []*Run
	for rrows.Next() {
		r, err := scanRun(rrows)
		if err != nil {
			rrows.Close()
			return err
		}
		runs = append(runs, r)
	}
	rrows.Close()
	for _, r := range runs {
		j, lines := runToJob(r)
		when, _ := json.Marshal(j.When)
		guard, _ := json.Marshal(j.Guard)
		params, _ := json.Marshal(j.Params)
		res, err := tx.Exec(`INSERT INTO jobs(name,kind,target_id,action,subject,node,ctype,label,params,when_json,guard_json,trust,state,paused,actor,next_run,last_run,last_ok,last_msg,created,updated,finished)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			j.Name, string(j.Kind), j.TargetID, j.Action, j.Subject, j.Node, j.CType, j.Label, string(params), string(when), string(guard), string(j.Trust), string(j.State),
			0, j.Actor, tsz(j.Next), tsz(j.LastRun), b2i(j.LastOK), j.LastMsg, tsz(j.Created), tsz(j.Created), tsz(j.Finished))
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		for _, ln := range lines {
			if _, err := tx.Exec(`INSERT INTO job_log(job_id,ts,level,line) VALUES(?,?,?,?)`, id, tsz(j.Created), "info", ln); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`INSERT INTO settings(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, settingJobsMigrated, "1"); err != nil {
		return err
	}
	return tx.Commit()
}

// runToJob turns an old patch run into an OS job. The old plan is JSON with the fields of web.storedPlan.
func runToJob(r *Run) (*jobs.Job, []string) {
	var p struct {
		Target   string    `json:"target"`
		TargetID int64     `json:"target_id"`
		Addr     string    `json:"addr"`
		JobID    string    `json:"job_id"`
		Mode     string    `json:"mode"`
		Starts   time.Time `json:"starts"`
		Ends     time.Time `json:"ends"`
		Compose  string    `json:"compose"`
		Reboot   string    `json:"reboot"`
		Armed    string    `json:"armed_by"`
	}
	json.Unmarshal([]byte(r.Plan), &p)
	var lines []string
	json.Unmarshal([]byte(r.Log), &lines)
	j := &jobs.Job{Name: "OS update on " + p.Target, Kind: jobs.KindOS, TargetID: p.TargetID, Action: "update", Subject: p.Target, Actor: p.Armed, Trust: jobs.TrustManual,
		Label: "Update " + p.Target + " (" + p.Mode + " job " + p.JobID + ")", Created: r.Started, Finished: r.Finished, LastRun: p.Starts,
		When: jobs.When{Mode: jobs.ModeAt, At: p.Starts}, Params: map[string]string{"addr": p.Addr, "job_id": p.JobID, "mode": p.Mode, "compose": p.Compose,
			"reboot": p.Reboot, "handoff": "1", "target_name": p.Target}}
	if !p.Ends.IsZero() {
		j.Params["ends"] = p.Ends.Format(time.RFC3339)
	}
	switch r.State {
	case "handed-off":
		j.State = jobs.Armed
		if !p.Starts.IsZero() && !p.Starts.After(time.Now()) {
			j.State = jobs.Running
		}
		j.Next = p.Starts
	case "done":
		j.State, j.LastOK, j.LastMsg = jobs.Done, true, "done"
	case "aborted":
		j.State, j.LastMsg = jobs.Cancelled, "cancelled"
	case "skipped":
		j.State, j.LastMsg = jobs.Skipped, "skipped"
	default:
		j.State, j.LastMsg = jobs.Failed, r.State
	}
	if !j.State.Valid() || j.TargetID == 0 {
		j.TargetID = 0
	}
	return j, lines
}

// taskToJob turns an old scheduled task into a recurring job. Power tasks and scripts keep their own
// opt-ins, so they carry the "notify" trust level, as they did before trust levels existed.
func taskToJob(t *Task) *jobs.Job {
	j := &jobs.Job{ID: t.ID, Name: t.Name, Kind: jobs.Kind(t.Kind), TargetID: t.TargetID, Action: t.Action, Subject: t.Subject, Node: t.Node, CType: t.CType,
		Label: t.Label, Trust: jobs.TrustNotify, State: jobs.Armed, Paused: !t.Enabled, Next: t.Next, LastRun: t.Last, LastOK: t.LastOK, LastMsg: t.LastMsg,
		Created: t.Created, When: t.When, Params: map[string]string{}}
	if !t.Enabled {
		j.Next = time.Time{}
	}
	return j
}

// ChangeStamp is a short text that changes whenever something a page shows may have changed: a check result or a
// live reading came in, a job moved, a system was added or removed. The live pages compare it to know when to
// fetch themselves again. It is a few cheap aggregate queries, so it can be asked about every second.
func (s *Store) ChangeStamp() string {
	var a, b, c, d, e, f, g int64
	s.db.QueryRow(`SELECT COALESCE(MAX(checked),0), COALESCE(MAX(live_checked),0), COUNT(*) FROM results`).Scan(&a, &b, &c)
	s.db.QueryRow(`SELECT COALESCE(MAX(updated),0), COUNT(*), COALESCE(MAX(id),0) FROM jobs`).Scan(&d, &e, &f)
	s.db.QueryRow(`SELECT COUNT(*) + COALESCE(MAX(id),0) FROM targets`).Scan(&g)
	return fmt.Sprintf("%d.%d.%d.%d.%d.%d.%d", a, b, c, d, e, f, g)
}
