package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestBackupIsARealUsableCopyAndRotates(t *testing.T) {
	s := open(t)
	id, _ := s.CreateTarget("NAS", "truenas", map[string]string{"host": "10.0.0.2"})
	s.SetSetting("ui_title", "Home")
	dir := filepath.Join(t.TempDir(), "backups")
	day := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	if created, err := s.BackupDaily(dir, day); err != nil || !created {
		t.Fatalf("first snapshot: %v %v", created, err)
	}
	if created, _ := s.BackupDaily(dir, day); created {
		t.Fatal("a second snapshot on the same day must not be taken")
	}
	for i := 1; i <= 9; i++ { // more days than are kept
		s.BackupDaily(dir, day.AddDate(0, 0, i))
	}
	list := ListBackups(dir)
	if len(list) != KeepBackups || list[0].Name != BackupName(day.AddDate(0, 0, 9)) {
		t.Fatalf("kept %d, newest %q", len(list), list[0].Name)
	}
	if fi, _ := os.Stat(filepath.Join(dir, list[0].Name)); fi.Mode().Perm() != 0o600 {
		t.Fatalf("snapshot mode %v, want 0600", fi.Mode().Perm())
	}
	if ents, _ := os.ReadDir(dir); len(ents) != KeepBackups {
		t.Fatalf("stray files in the backup folder: %d", len(ents))
	}
	// the snapshot opens as a database and holds the data
	c, err := Open(filepath.Join(dir, list[0].Name))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if tg, err := c.Target(id); err != nil || tg.Name != "NAS" || c.Setting("ui_title", "") != "Home" {
		t.Fatalf("snapshot content wrong: %v %+v", err, tg)
	}
}

// A database written by an older release (before columns were added) must open and keep working.
func TestOldDatabaseStillOpens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(schema); err != nil { // the original tables, none of the later columns
		t.Fatal(err)
	}
	raw.Exec(`INSERT INTO targets(id,name,kind,config,created) VALUES(1,'old','docker','{"url":"http://x"}',1)`)
	raw.Close()
	for i := 0; i < 2; i++ { // twice: opening must be repeatable
		s, err := Open(path)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		tg, err := s.Target(1)
		if err != nil || tg.Name != "old" {
			t.Fatalf("old row lost: %v %+v", err, tg)
		}
		s.Close()
	}
}
