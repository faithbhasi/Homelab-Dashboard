package store

import (
	"errors"
	"strconv"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

// Task is one scheduled action: "restart this container every Sunday at 03:00". It is a view of a
// recurring job (see jobs.go): the same row, in the shape the Schedules page and the scheduler use.
// Kind is "docker" (Subject is the container name), "guest" (Node, CType and Subject = VMID) or "script".
type Task struct {
	ID, TargetID            int64
	Name, Kind, Node, CType string
	Subject, Label, Action  string
	When                    jobs.When // once, or on days of the week or the month
	Enabled                 bool
	Next, Last              time.Time
	LastOK                  bool
	LastMsg                 string
	Created                 time.Time
}

const taskCols = `id,name,kind,target_id,node,ctype,subject,label,action,days,at,enabled,next_run,last_run,last_ok,last_msg,created`

type rowScanner interface{ Scan(...any) error }

// taskKinds are the kinds of job that show up as scheduled tasks.
var taskKinds = []jobs.Kind{jobs.KindDocker, jobs.KindGuest, jobs.KindScript}

func jobToTask(j *jobs.Job) *Task {
	return &Task{ID: j.ID, TargetID: j.TargetID, Name: j.Name, Kind: string(j.Kind), Node: j.Node, CType: j.CType, Subject: j.Subject, Label: j.Label,
		Action: j.Action, When: j.When, Enabled: !j.Paused && j.State == jobs.Armed, Next: j.Next, Last: j.LastRun, LastOK: j.LastOK,
		LastMsg: j.LastMsg, Created: j.Created}
}

func isTask(j *jobs.Job) bool {
	if j.When.Mode != jobs.ModeWindow && (j.When.Mode != jobs.ModeAt || j.State != jobs.Armed) {
		return false
	}
	for _, k := range taskKinds {
		if j.Kind == k {
			return true
		}
	}
	return false
}

func (s *Store) Tasks() ([]*Task, error) {
	js, err := s.JobsByKind(taskKinds...)
	if err != nil {
		return nil, err
	}
	var out []*Task
	for _, j := range js {
		if isTask(j) && j.State != jobs.Cancelled {
			out = append(out, jobToTask(j))
		}
	}
	return out, nil
}

func (s *Store) Task(id int64) (*Task, error) {
	j, err := s.Job(id)
	if err != nil {
		return nil, err
	}
	if !isTask(j) {
		return nil, errors.New("not a scheduled task")
	}
	return jobToTask(j), nil
}

// MaxTasks keeps the list readable and the scheduler tick cheap.
const MaxTasks = 50

func (s *Store) CreateTask(t *Task) (int64, error) {
	ts, _ := s.Tasks()
	if len(ts) >= MaxTasks {
		return 0, errors.New("that is the most scheduled tasks Lighthouse keeps (50). Remove one first")
	}
	j := taskToJob(t)
	j.ID, j.Paused, j.Created, j.Next = 0, false, time.Now(), t.Next
	j.Actor = "schedule"
	if err := j.Validate(); err != nil {
		return 0, err
	}
	if err := s.SaveJob(j); err != nil {
		return 0, err
	}
	return j.ID, nil
}

func (s *Store) SetTaskEnabled(id int64, on bool, next time.Time) error {
	j, err := s.Job(id)
	if err != nil {
		return err
	}
	j.Paused = !on
	j.State = jobs.Armed
	j.Next = next
	if !on {
		j.Next = time.Time{}
	}
	return s.SaveJob(j)
}

func (s *Store) DeleteTask(id int64) error { return s.DeleteJob(id) }

// DeleteTasksFor removes the jobs of a system that is being deleted.
func (s *Store) DeleteTasksFor(targetID int64) {
	s.db.Exec(`DELETE FROM job_log WHERE job_id IN (SELECT id FROM jobs WHERE target_id=?)`, targetID)
	s.db.Exec(`DELETE FROM jobs WHERE target_id=?`, targetID)
}

// TaskCredAAD binds a stored task credential to its task.
func TaskCredAAD(id int64) string { return JobCredAAD(id) }

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// SetTaskCred keeps a sealed Proxmox credential for a task (empty clears it). It is only used when the
// user has switched on "store the credential encrypted" on the Automation page.
func (s *Store) SetTaskCred(id int64, sealed string) error {
	_, err := s.db.Exec(`UPDATE jobs SET cred_sealed=? WHERE id=?`, sealed, id)
	return err
}

func (s *Store) TaskCred(id int64) string {
	var v string
	s.db.QueryRow(`SELECT cred_sealed FROM jobs WHERE id=?`, id).Scan(&v)
	return v
}

// TasksWithCred reports which tasks have a stored credential.
func (s *Store) TasksWithCred() map[int64]bool {
	out := map[int64]bool{}
	rows, err := s.db.Query(`SELECT id FROM jobs WHERE cred_sealed<>''`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		out[id] = true
	}
	return out
}

// ClearTaskCreds erases every stored task credential.
func (s *Store) ClearTaskCreds() error {
	_, err := s.db.Exec(`UPDATE jobs SET cred_sealed=''`)
	return err
}

// ProveTask records who armed the task, and whether they typed a password and a code for it (the switch may be off).
func (s *Store) ProveTask(id int64, by string, coded bool) error {
	j, err := s.Job(id)
	if err != nil {
		return err
	}
	j.Prove(by, time.Now(), coded)
	return s.SaveJob(j)
}
