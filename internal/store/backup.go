package store

import (
	"crypto/rand"
	"encoding/hex"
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
	return os.Chmod(path, 0o600)
}

// BackupDaily makes today's snapshot in dir unless it already exists, then removes all but the
// newest KeepBackups. A snapshot is written under a temporary name and renamed, so a crash
// never leaves a half-written file that looks real.
func (s *Store) BackupDaily(dir string, now time.Time) (created bool, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	final := filepath.Join(dir, BackupName(now))
	if _, err := os.Stat(final); err == nil {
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
