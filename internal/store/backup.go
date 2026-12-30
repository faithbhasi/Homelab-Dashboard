package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// KeepBackups is how many daily snapshots are kept.
const KeepBackups = 7

var backupRe = regexp.MustCompile(`^updmon-\d{4}-\d{2}-\d{2}\.db$`)

// BackupName is the file name of the snapshot for a day.
func BackupName(t time.Time) string { return "updmon-" + t.Format("2006-01-02") + ".db" }

// Backup writes a consistent snapshot of the whole database (systems, stored credentials in their
// encrypted form, alert channels, settings, history) to path, which must not exist yet. It is
// safe to run while the app is in use. The master key is not part of it: keep that separately.
func (s *Store) Backup(path string) error {
	if _, err := s.db.Exec(`VACUUM INTO ?`, path); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	if s.Sign != nil {
		if err := s.Sign(path); err != nil {
			return fmt.Errorf("backup: %w", err)
		}
	}
	return os.Chmod(path, 0o600)
}

// RefreshAfter is how old today's snapshot may get before it is replaced by a newer one, so a
// snapshot taken at start-up (possibly before anything was configured) does not stand all day.
const RefreshAfter = 3 * time.Hour

// BackupDaily makes today's snapshot in dir (and refreshes it when it is older than RefreshAfter),
// then removes all but the newest KeepBackups. A snapshot is written under a temporary name and renamed, so a crash
// never leaves a half-written file that looks real.
func (s *Store) BackupDaily(dir string, now time.Time) (created bool, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	cleanStale(dir, now)
	final := filepath.Join(dir, BackupName(now))
	if fi, err := os.Stat(final); err == nil && now.Sub(fi.ModTime()) < RefreshAfter {
		return false, nil
	}
	tmp := final + ".tmp"
	os.Remove(tmp)
	if err := s.Backup(tmp); err != nil {
		os.Remove(tmp)
		return false, err
	}
	if err := os.Rename(tmp, final); err != nil {
		os.Remove(tmp)
		return false, err
	}
	for i, b := range ListBackups(dir) {
		if i >= KeepBackups {
			os.Remove(filepath.Join(dir, b.Name))
		}
	}
	return true, nil
}

// cleanStale removes work files a crash left behind (download copies and half-written snapshots).
func cleanStale(dir string, now time.Time) {
	for _, pat := range []string{"download-*.tmp", "updmon-*.db.tmp"} {
		m, _ := filepath.Glob(filepath.Join(dir, pat))
		for _, f := range m {
			if fi, err := os.Stat(f); err == nil && now.Sub(fi.ModTime()) > time.Hour {
				os.Remove(f)
			}
		}
	}
}

// BackupTemp writes a snapshot to a new private file in dir and returns its path. The caller
// must delete it after use (it is used for the download on the Settings page).
func (s *Store) BackupTemp(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	b := make([]byte, 8)
	rand.Read(b)
	p := filepath.Join(dir, "download-"+hex.EncodeToString(b)+".tmp")
	if err := s.Backup(p); err != nil {
		os.Remove(p)
		return "", err
	}
	return p, nil
}

// Healthy runs SQLite's own check of the whole file.
func (s *Store) Healthy() bool {
	var r string
	return s.db.QueryRow(`PRAGMA quick_check(1)`).Scan(&r) == nil && r == "ok"
}

// RestoreFile is a checked backup in the data folder, waiting for the next start.
const RestoreFile = "restore.db"

// ApplyRestore swaps a waiting backup in as db, before the database is opened. What was there is kept in backups under a
// before-restore name, which the daily clean-up leaves alone. It reports whether it did anything; on an error the old
// database is still in place.
func ApplyRestore(dataDir, db string, now time.Time) (bool, error) {
	in := filepath.Join(dataDir, RestoreFile)
	if _, err := os.Stat(in); err != nil {
		return false, nil
	}
	if _, err := os.Stat(db); err == nil {
		dir := filepath.Join(dataDir, "backups")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return false, err
		}
		old, err := Open(db)
		if err != nil {
			return false, err
		}
		err = old.Backup(filepath.Join(dir, "before-restore-"+now.Format("2006-01-02-150405")+".db"))
		if err = errors.Join(err, old.Close()); err != nil {
			return false, err
		}
		// Close folded these into the old database. Left behind, they would be read as part of the new one.
		for _, x := range []string{"-wal", "-shm"} {
			if err := os.Remove(db + x); err != nil && !os.IsNotExist(err) {
				return false, err
			}
		}
	}
	return true, os.Rename(in, db)
}

// BackupInfo describes one snapshot file.
type BackupInfo struct {
	Name string
	Size int64
	Time time.Time
}

// ListBackups returns the snapshots in dir, newest first.
func ListBackups(dir string) []BackupInfo {
	ents, _ := os.ReadDir(dir)
	var out []BackupInfo
	for _, e := range ents {
		if !backupRe.MatchString(e.Name()) {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
			out = append(out, BackupInfo{e.Name(), fi.Size(), fi.ModTime()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out
}
