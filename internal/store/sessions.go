package store

import (
	"database/sql"
	"strings"
	"time"
)

type Session struct {
	ID       string // sha256 hex of the cookie token
	UserID   int64
	Stage    string // "pw" (password ok, second check pending) or "full"
	CSRF     string
	Expires  time.Time
	Extra    string
	Created  time.Time
	LastSeen time.Time // last real use; the page refreshing itself does not count
	IP, UA   string
}

const signinSchema = `
CREATE TABLE IF NOT EXISTS signins(id INTEGER PRIMARY KEY, ts INTEGER NOT NULL, user TEXT NOT NULL, ip TEXT NOT NULL, ua TEXT NOT NULL, ok INTEGER NOT NULL, result TEXT NOT NULL);
`

// migrateSessions adds what sessions from before did not record. They count as used now.
func migrateSessions(db *sql.DB) error {
	for _, c := range []string{`last_seen INTEGER NOT NULL DEFAULT 0`, `ip TEXT NOT NULL DEFAULT ''`, `ua TEXT NOT NULL DEFAULT ''`} {
		if _, err := db.Exec(`ALTER TABLE sessions ADD COLUMN ` + c); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}
	}
	if _, err := db.Exec(`UPDATE sessions SET last_seen=? WHERE last_seen=0`, ts(time.Now())); err != nil {
		return err
	}
	_, err := db.Exec(signinSchema)
	return err
}

func (s *Store) CreateSession(x Session) error {
	now := ts(time.Now())
	_, err := s.db.Exec(`INSERT INTO sessions(id,user_id,stage,csrf,expires,created,extra,last_seen,ip,ua) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		x.ID, x.UserID, x.Stage, x.CSRF, ts(x.Expires), now, x.Extra, now, x.IP, x.UA)
	return err
}

const sessionCols = `id,user_id,stage,csrf,expires,extra,created,last_seen,ip,ua`

func scanSession(sc interface{ Scan(...any) error }) (*Session, error) {
	var x Session
	var exp, created, seen int64
	if err := sc.Scan(&x.ID, &x.UserID, &x.Stage, &x.CSRF, &exp, &x.Extra, &created, &seen, &x.IP, &x.UA); err != nil {
		return nil, err
	}
	x.Expires, x.Created, x.LastSeen = time.Unix(exp, 0), time.Unix(created, 0), time.Unix(seen, 0)
	return &x, nil
}

func (s *Store) Session(id string) (*Session, error) {
	x, err := scanSession(s.db.QueryRow(`SELECT `+sessionCols+` FROM sessions WHERE id=?`, id))
	if err != nil {
		return nil, err
	}
	if time.Now().After(x.Expires) {
		s.DeleteSession(id)
		return nil, sql.ErrNoRows
	}
	return x, nil
}

// Sessions lists everyone signed in, most recently used first.
func (s *Store) Sessions() []Session {
	rows, err := s.db.Query(`SELECT `+sessionCols+` FROM sessions WHERE stage='full' AND expires>=? ORDER BY last_seen DESC`, ts(time.Now()))
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		if x, err := scanSession(rows); err == nil {
			out = append(out, *x)
		}
	}
	return out
}

func (s *Store) TouchSession(id string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE sessions SET last_seen=? WHERE id=?`, ts(at), id)
	return err
}

func (s *Store) PromoteSession(id string, newID string, expires time.Time) error {
	now := ts(time.Now())
	_, err := s.db.Exec(`UPDATE sessions SET id=?, stage='full', expires=?, created=?, last_seen=? WHERE id=?`, newID, ts(expires), now, now, id)
	return err
}

func (s *Store) SetSessionExtra(id, extra string) error {
	_, err := s.db.Exec(`UPDATE sessions SET extra=? WHERE id=?`, extra, id)
	return err
}

// TakeSessionExtra clears extra if it is still what the caller read, and reports whether it was: of several requests
// that read the same value, one gets it.
func (s *Store) TakeSessionExtra(id, extra string) bool {
	r, err := s.db.Exec(`UPDATE sessions SET extra='' WHERE id=? AND extra=?`, id, extra)
	if err != nil {
		return false
	}
	n, _ := r.RowsAffected()
	return n == 1
}

func (s *Store) DeleteSession(id string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE id=?`, id)
	return err
}

func (s *Store) DeleteUserSessions(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, userID)
	return err
}

// DeleteOtherSessions signs out every device but the one that keeps id. userID 0 means everyone's.
func (s *Store) DeleteOtherSessions(id string, userID int64) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE id<>?1 AND (?2=0 OR user_id=?2)`, id, userID)
	return err
}

func (s *Store) PurgeSessions() { s.db.Exec(`DELETE FROM sessions WHERE expires<?`, ts(time.Now())) }

// Signin is one attempt to sign in.
type Signin struct {
	TS           time.Time
	User, IP, UA string
	OK           bool
	Result       string
}

func (s *Store) AddSignin(x Signin) error {
	_, err := s.db.Exec(`INSERT INTO signins(ts,user,ip,ua,ok,result) VALUES(?,?,?,?,?,?)`, ts(time.Now()), x.User, x.IP, x.UA, b2i(x.OK), x.Result)
	return err
}

// Signins is the newest n attempts, newest first.
func (s *Store) Signins(n int) ([]Signin, error) {
	rows, err := s.db.Query(`SELECT ts,user,ip,ua,ok,result FROM signins ORDER BY id DESC LIMIT ?`, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Signin
	for rows.Next() {
		var x Signin
		var t int64
		if err := rows.Scan(&t, &x.User, &x.IP, &x.UA, &x.OK, &x.Result); err != nil {
			return nil, err
		}
		x.TS = time.Unix(t, 0)
		out = append(out, x)
	}
	return out, rows.Err()
}
