package store

import (
	"os"
	"path/filepath"
	"testing"
)

// The database holds password hashes and sealed logins, so other users of the machine must not read it.
func TestDatabaseIsPrivate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.db")
	for _, what := range []string{"new", "made readable by an older version"} {
		s, err := Open(p)
		if err != nil {
			t.Fatal(err)
		}
		s.SetSetting("a", "b")
		files, _ := filepath.Glob(p + "*")
		for _, f := range files {
			if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("%s, %s: %v %v, want 0600", what, filepath.Base(f), fi.Mode().Perm(), err)
			}
		}
		s.Close()
		os.Chmod(p, 0o644)
	}
}
