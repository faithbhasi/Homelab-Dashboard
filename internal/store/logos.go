package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"
)

// Logos are small images a person uploads or pastes for an app tile. They live in the database so a backup
// carries them, and are served only to a signed-in session.
const logoSchema = `
CREATE TABLE IF NOT EXISTS logos(
  id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, mime TEXT NOT NULL, data BLOB NOT NULL, created INTEGER NOT NULL, hash TEXT NOT NULL DEFAULT '');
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

// AddLogo stores a picture. The same bytes are stored once: a second add returns the first one's id, so the
// pictures behave as an internal library and pasting the same logo twice costs nothing.
func (s *Store) AddLogo(name, mime string, data []byte) (int64, error) {
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	var have int64
	if err := s.db.QueryRow(`SELECT id FROM logos WHERE hash=? LIMIT 1`, hash).Scan(&have); err == nil {
		return have, nil
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM logos`).Scan(&n)
	if n >= MaxLogos {
		return 0, errors.New("that is the most logos Lighthouse keeps (100). Remove one first")
	}
	r, err := s.db.Exec(`INSERT INTO logos(name,mime,data,created,hash) VALUES(?,?,?,?,?)`, name, mime, data, time.Now().Unix(), hash)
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
	if _, err := s.db.Exec(`UPDATE items SET edited=json_remove(edited,'$.logo') WHERE json_extract(edited,'$.logo')=?`, itoa(id)); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM logos WHERE id=?`, id)
	return err
}
