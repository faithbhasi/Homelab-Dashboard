package store

import (
	"database/sql"
	"errors"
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

// The clock is fixed at midday so the test gives the same result at any time of day (it used to
// fail after ~21:00 UTC, when "now + RefreshAfter" crossed midnight and a different day's file was written).
// File times are set by hand, because BackupDaily compares them with the fake clock.
func TestTodaysSnapshotIsRefreshedAndStaleTempFilesGoAway(t *testing.T) {
	s := open(t)
	dir := filepath.Join(t.TempDir(), "b")
	os.MkdirAll(dir, 0o700)
	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.Local)
	old := filepath.Join(dir, "download-deadbeef.tmp")
	os.WriteFile(old, []byte("x"), 0o600)
	past := now.Add(-5 * time.Hour)
	os.Chtimes(old, past, past)
	snap := filepath.Join(dir, BackupName(now))
	if made, err := s.BackupDaily(dir, now); err != nil || !made {
		t.Fatalf("first: %v %v", made, err)
	}
	os.Chtimes(snap, now, now)
	if _, err := os.Stat(old); err == nil {
		t.Error("a stale download copy should have been removed")
	}
	if made, _ := s.BackupDaily(dir, now.Add(time.Hour)); made {
		t.Error("a fresh snapshot must not be redone within the refresh window")
	}
	s.SetSetting("ui_title", "Changed")
	if made, err := s.BackupDaily(dir, now.Add(RefreshAfter+time.Minute)); err != nil || !made {
		t.Fatalf("an old snapshot of the same day should be refreshed: %v %v", made, err)
	}
	c, err := Open(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Setting("ui_title", "") != "Changed" {
		t.Error("the refreshed snapshot must hold the newer data")
	}
}

// Two calls on either side of midnight are two different days, so two files (this is the expected behaviour
// that made the old test flaky).
func TestSnapshotsAcrossMidnightAreTwoFiles(t *testing.T) {
	s := open(t)
	dir := filepath.Join(t.TempDir(), "b")
	before := time.Date(2026, 1, 15, 23, 50, 0, 0, time.Local)
	after := before.Add(20 * time.Minute)
	for _, at := range []time.Time{before, after} {
		if made, err := s.BackupDaily(dir, at); err != nil || !made {
			t.Fatalf("snapshot at %v: %v %v", at, made, err)
		}
	}
	if got := ListBackups(dir); len(got) != 2 || got[0].Name == got[1].Name {
		t.Fatalf("want two different files across midnight, got %+v", got)
	}
}

// A background job that started before a system was deleted must not overwrite the new system that took its id.
func TestUpdateTargetIfSkipsAReplacedSystem(t *testing.T) {
	s := open(t)
	id, _ := s.CreateTarget("BadPin", "proxmox", map[string]string{"url": "x"})
	old, _ := s.Target(id)
	if ok, err := s.UpdateTargetIf(old, old.Name, map[string]string{"url": "y"}); err != nil || !ok {
		t.Fatalf("the unchanged system must be updated: %v %v", ok, err)
	}
	s.DeleteTarget(id)
	id2, _ := s.CreateTarget("TrueNAS", "truenas", map[string]string{"host": "h"})
	if id2 != id {
		t.Skip("the id was not reused")
	}
	if ok, _ := s.UpdateTargetIf(old, old.Name, map[string]string{"url": "z"}); ok {
		t.Fatal("a replaced system must be left alone")
	}
	if cur, _ := s.Target(id2); cur.Name != "TrueNAS" || cur.Config["host"] != "h" {
		t.Fatalf("the new system was overwritten: %+v", cur)
	}
}

func TestApplyRestoreSwapsTheDatabaseAndKeepsTheOldOne(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "updmon.db")
	now := time.Date(2026, 3, 1, 9, 30, 0, 0, time.UTC)
	if did, err := ApplyRestore(dir, db, now); did || err != nil {
		t.Fatalf("nothing waits: %v %v", did, err)
	}
	put := func(path, v string) {
		t.Helper()
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(st.SetSetting("title", v), st.Close()); err != nil {
			t.Fatal(err)
		}
	}
	title := func(path string) string {
		t.Helper()
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		return st.Setting("title", "")
	}
	put(db, "now")
	put(filepath.Join(dir, RestoreFile), "then")
	if did, err := ApplyRestore(dir, db, now); !did || err != nil {
		t.Fatalf("restore: %v %v", did, err)
	}
	if got := title(db); got != "then" {
		t.Errorf("the backup is not in place: %q", got)
	}
	if got := title(filepath.Join(dir, "backups", "before-restore-2026-03-01-093000.db")); got != "now" {
		t.Errorf("the old database was not kept: %q", got)
	}
	if did, _ := ApplyRestore(dir, db, now); did {
		t.Error("it must run once")
	}
}
