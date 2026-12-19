package store

import (
	"errors"
	"strconv"
	"time"
)

// Task is one scheduled action: "restart this container every Sunday at 03:00".
// Kind is "docker" (Subject is the container name) or "guest" (Node, CType and Subject = VMID).
type Task struct {
	ID, TargetID               int64
	Name, Kind, Node, CType    string
	Subject, Label, Action, At string
	Days                       int // bit 0 = Sunday ... bit 6 = Saturday
	Enabled                    bool
	Next, Last                 time.Time
	LastOK                     bool
	LastMsg                    string
	Created                    time.Time
}

const taskCols = `id,name,kind,target_id,node,ctype,subject,label,action,days,at,enabled,next_run,last_run,last_ok,last_msg,created`

type rowScanner interface{ Scan(...any) error }

func scanTask(sc rowScanner) (*Task, error) {
	var t Task
	var en, ok int
	var next, last, created int64
	if err := sc.Scan(&t.ID, &t.Name, &t.Kind, &t.TargetID, &t.Node, &t.CType, &t.Subject, &t.Label, &t.Action, &t.Days, &t.At, &en, &next, &last, &ok, &t.LastMsg, &created); err != nil {
		return nil, err
	}
	t.Enabled, t.LastOK = en == 1, ok == 1
	if next > 0 {
		t.Next = time.Unix(next, 0)
	}
	if last > 0 {
		t.Last = time.Unix(last, 0)
	}
	t.Created = time.Unix(created, 0)
	return &t, nil
}

func (s *Store) Tasks() ([]*Task, error) {
	rows, err := s.db.Query(`SELECT ` + taskCols + ` FROM tasks ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) Task(id int64) (*Task, error) {
	return scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id=?`, id))
}

// MaxTasks keeps the list readable and the scheduler tick cheap.
const MaxTasks = 50

func (s *Store) CreateTask(t *Task) (int64, error) {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM tasks`).Scan(&n)
	if n >= MaxTasks {
		return 0, errors.New("that is the most scheduled tasks Lighthouse keeps (50). Remove one first")
	}
	r, err := s.db.Exec(`INSERT INTO tasks(name,kind,target_id,node,ctype,subject,label,action,days,at,enabled,next_run,created) VALUES(?,?,?,?,?,?,?,?,?,?,1,?,?)`,
		t.Name, t.Kind, t.TargetID, t.Node, t.CType, t.Subject, t.Label, t.Action, t.Days, t.At, ts(t.Next), ts(time.Now()))
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func (s *Store) SetTaskEnabled(id int64, on bool, next time.Time) error {
	v := 0
	if on {
		v = 1
	}
	_, err := s.db.Exec(`UPDATE tasks SET enabled=?, next_run=? WHERE id=?`, v, ts(next), id)
	return err
}

// RecordTaskRun stores the outcome of one run and the next time it is due.
func (s *Store) RecordTaskRun(id int64, when time.Time, ok bool, msg string, next time.Time) error {
	v := 0
	if ok {
		v = 1
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	_, err := s.db.Exec(`UPDATE tasks SET last_run=?, last_ok=?, last_msg=?, next_run=? WHERE id=?`, ts(when), v, msg, ts(next), id)
	return err
}

func (s *Store) DeleteTask(id int64) error {
	_, err := s.db.Exec(`DELETE FROM tasks WHERE id=?`, id)
	return err
}

// DeleteTasksFor removes the tasks of a system that is being deleted.
func (s *Store) DeleteTasksFor(targetID int64) {
	s.db.Exec(`DELETE FROM tasks WHERE target_id=?`, targetID)
}

// TaskCredAAD binds a stored task credential to its task.
func TaskCredAAD(id int64) string { return "task-cred:" + itoa(id) }

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// SetTaskCred keeps a sealed Proxmox credential for a task (empty clears it). It is only used when the
// user has switched on "store the credential encrypted" on the Schedules page.
func (s *Store) SetTaskCred(id int64, sealed string) error {
	_, err := s.db.Exec(`UPDATE tasks SET cred_sealed=? WHERE id=?`, sealed, id)
	return err
}

func (s *Store) TaskCred(id int64) string {
	var v string
	s.db.QueryRow(`SELECT cred_sealed FROM tasks WHERE id=?`, id).Scan(&v)
	return v
}

// TaskHasCred reports which tasks have a stored credential.
func (s *Store) TasksWithCred() map[int64]bool {
	out := map[int64]bool{}
	rows, err := s.db.Query(`SELECT id FROM tasks WHERE cred_sealed<>''`)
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
	_, err := s.db.Exec(`UPDATE tasks SET cred_sealed=''`)
	return err
}
