package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

func TestPruneKeepsRecentAndUnfinished(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	old := now.AddDate(0, 0, -HistoryDays-2).Format("2006-01-02")
	recent := now.AddDate(0, 0, -3).Format("2006-01-02")
	s.AddHistory(old, 1, checks.Result{})
	s.AddHistory(recent, 1, checks.Result{})
	s.db.Exec(`INSERT INTO audit(ts,actor,action) VALUES(?,?,?)`, ts(now.AddDate(0, 0, -AuditDays-1)), "a", "old")
	s.db.Exec(`INSERT INTO audit(ts,actor,action) VALUES(?,?,?)`, ts(now), "a", "new")
	s.db.Exec(`INSERT INTO runs(kind,state,started,finished) VALUES('x','done',1,?)`, ts(now.AddDate(0, 0, -RunDays-1)))
	s.db.Exec(`INSERT INTO runs(kind,state,started,finished) VALUES('x','armed',1,0)`)
	if n := s.Prune(now); n != 3 {
		t.Fatalf("pruned %d rows, want 3", n)
	}
	var h, a, r int
	s.db.QueryRow(`SELECT count(*) FROM history`).Scan(&h)
	s.db.QueryRow(`SELECT count(*) FROM audit`).Scan(&a)
	s.db.QueryRow(`SELECT count(*) FROM runs`).Scan(&r)
	if h != 1 || a != 1 || r != 1 {
		t.Fatalf("history=%d audit=%d runs=%d, want 1 each (recent rows and the unfinished run stay)", h, a, r)
	}
}
