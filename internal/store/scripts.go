package store

import (
	"errors"
	"strings"
	"time"
)

// Script is a saved shell script that can be run as root, over SSH, on a system set up for patching.
type Script struct {
	ID      int64
	Name    string
	Body    string
	Created time.Time
}

const (
	MaxScripts     = 30
	MaxScriptBytes = 16 << 10
	MaxOutputBytes = 64 << 10
	RunsKept       = 20 // per script
)

func (s *Store) Scripts() ([]*Script, error) {
	rows, err := s.db.Query(`SELECT id,name,body,created FROM scripts ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Script
	for rows.Next() {
		var x Script
		var c int64
		if err := rows.Scan(&x.ID, &x.Name, &x.Body, &c); err != nil {
			return nil, err
		}
		x.Created = time.Unix(c, 0)
		out = append(out, &x)
	}
	return out, rows.Err()
}

func (s *Store) Script(id int64) (*Script, error) {
	var x Script
	var c int64
	if err := s.db.QueryRow(`SELECT id,name,body,created FROM scripts WHERE id=?`, id).Scan(&x.ID, &x.Name, &x.Body, &c); err != nil {
		return nil, err
	}
	x.Created = time.Unix(c, 0)
	return &x, nil
}

// SaveScript creates a script (id 0) or replaces the name and body of an existing one.
func (s *Store) SaveScript(id int64, name, body string) (int64, error) {
	if len(body) > MaxScriptBytes {
		return 0, errors.New("that script is longer than 16 KB")
	}
	if id == 0 {
		var n int
		s.db.QueryRow(`SELECT COUNT(*) FROM scripts`).Scan(&n)
		if n >= MaxScripts {
			return 0, errors.New("that is the most scripts Lighthouse keeps (30). Remove one first")
		}
		r, err := s.db.Exec(`INSERT INTO scripts(id,name,body,created) VALUES(`+newID("scripts")+`,?,?,?)`, name, body, ts(time.Now()))
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return 0, errors.New("a script with that name already exists")
			}
			return 0, err
		}
		return r.LastInsertId()
	}
	_, err := s.db.Exec(`UPDATE scripts SET name=?, body=? WHERE id=?`, name, body, id)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return 0, errors.New("a script with that name already exists")
	}
	return id, err
}

// DeleteScript removes a script, its run history and any scheduled task that runs it.
func (s *Store) DeleteScript(id int64) error {
	for _, q := range []string{`DELETE FROM script_runs WHERE script_id=?`, `DELETE FROM job_log WHERE job_id IN (SELECT id FROM jobs WHERE kind='script' AND subject=CAST(? AS TEXT))`, `DELETE FROM jobs WHERE kind='script' AND subject=CAST(? AS TEXT)`, `DELETE FROM scripts WHERE id=?`} {
		if _, err := s.db.Exec(q, id); err != nil {
			return err
		}
	}
	return nil
}

type ScriptRun struct {
	ID, ScriptID, TargetID int64
	Target, Actor, State   string // State: running, ok, failed
	Output                 string
	Started, Finished      time.Time
}

func (s *Store) BeginScriptRun(scriptID, targetID int64, targetName, actor string) (int64, error) {
	r, err := s.db.Exec(`INSERT INTO script_runs(script_id,target_id,target_name,actor,state,started) VALUES(?,?,?,?, 'running', ?)`,
		scriptID, targetID, targetName, actor, ts(time.Now()))
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// FinishScriptRun stores the outcome and keeps only the newest RunsKept runs of that script.
func (s *Store) FinishScriptRun(id int64, ok bool, output string) {
	if len(output) > MaxOutputBytes {
		output = "[earlier output cut]\n" + output[len(output)-MaxOutputBytes:]
	}
	st := "failed"
	if ok {
		st = "ok"
	}
	s.db.Exec(`UPDATE script_runs SET state=?, output=?, finished=? WHERE id=?`, st, output, ts(time.Now()), id)
	s.db.Exec(`DELETE FROM script_runs WHERE script_id=(SELECT script_id FROM script_runs WHERE id=?) AND id NOT IN
		(SELECT id FROM script_runs WHERE script_id=(SELECT script_id FROM script_runs WHERE id=?) ORDER BY id DESC LIMIT ?)`, id, id, RunsKept)
}

func (s *Store) ScriptRuns(scriptID int64, n int) ([]*ScriptRun, error) {
	rows, err := s.db.Query(`SELECT id,script_id,target_id,target_name,actor,state,output,started,finished FROM script_runs WHERE script_id=? ORDER BY id DESC LIMIT ?`, scriptID, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ScriptRun
	for rows.Next() {
		var x ScriptRun
		var a, b int64
		if err := rows.Scan(&x.ID, &x.ScriptID, &x.TargetID, &x.Target, &x.Actor, &x.State, &x.Output, &a, &b); err != nil {
			return nil, err
		}
		x.Started = time.Unix(a, 0)
		if b > 0 {
			x.Finished = time.Unix(b, 0)
		}
		out = append(out, &x)
	}
	return out, rows.Err()
}

// FailInterruptedScriptRuns marks runs that were still going when Lighthouse stopped.
func (s *Store) FailInterruptedScriptRuns() {
	s.db.Exec(`UPDATE script_runs SET state='failed', output=output || '[Lighthouse restarted while this was running]', finished=? WHERE state='running'`, ts(time.Now()))
}
