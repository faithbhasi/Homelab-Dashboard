package store

import (
	"errors"
	"time"
)

// Logos are small images a person uploads or pastes for an app tile. They live in the database so a backup
// carries them, and are served only to a signed-in session.
const logoSchema = `
CREATE TABLE IF NOT EXISTS logos(
  id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, mime TEXT NOT NULL, data BLOB NOT NULL, created INTEGER NOT NULL);
`

// MaxLogos keeps the table small.
const MaxLogos = 100

type Logo struct {
	ID      int64
	Name    string
	Mime    string
	Data    []byte
	Created time.Time
}

func (s *Store) AddLogo(name, mime string, data []byte) (int64, error) {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM logos`).Scan(&n)
	if n >= MaxLogos {
		return 0, errors.New("that is the most logos Lighthouse keeps (100). Remove one first")
	}
	r, err := s.db.Exec(`INSERT INTO logos(name,mime,data,created) VALUES(?,?,?,?)`, name, mime, data, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func (s *Store) Logo(id int64) (*Logo, error) {
	var l Logo
	var ts int64
	if err := s.db.QueryRow(`SELECT id,name,mime,data,created FROM logos WHERE id=?`, id).Scan(&l.ID, &l.Name, &l.Mime, &l.Data, &ts); err != nil {
		return nil, err
	}
	l.Created = time.Unix(ts, 0)
	return &l, nil
}

// Logos lists the stored logos without their bytes, newest first.
func (s *Store) Logos() ([]Logo, error) {
	rows, err := s.db.Query(`SELECT id,name,mime,created FROM logos ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Logo
	for rows.Next() {
		var l Logo
		var ts int64
		if err := rows.Scan(&l.ID, &l.Name, &l.Mime, &ts); err != nil {
			return nil, err
		}
		l.Created = time.Unix(ts, 0)
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) DeleteLogo(id int64) error {
	_, err := s.db.Exec(`DELETE FROM logos WHERE id=?`, id)
	return err
}
