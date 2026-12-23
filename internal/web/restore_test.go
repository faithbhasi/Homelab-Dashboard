package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

func TestRestoreABackup(t *testing.T) {
	h := newHarness(t)
	sec := h.login()
	tok := h.csrf("/settings")
	restarted := make(chan bool, 1)
	h.srv.Restart = func() { restarted <- true }
	staged := filepath.Join(h.srv.DataDir, store.RestoreFile)
	h.st.SetSetting("ui_title", "Before")
	good := filepath.Join(t.TempDir(), "b.db")
	if err := h.st.Backup(good); err != nil {
		t.Fatal(err)
	}
	file, _ := os.ReadFile(good)
	h.st.SetSetting("ui_title", "After")
	off := int64(-30)
	send := func(pw string, b []byte) (int, string) {
		f := map[string]string{}
		for k, v := range h.stepVals(sec, tok, off, nil) {
			f[k] = v[0]
		}
		f["password"] = pw
		return h.multipart("/settings/restore", f, map[string][]byte{"backup": b})
	}
	if c, _ := send("wrong password!!", file); c != 401 {
		t.Errorf("wrong password: %d", c)
	}
	if c, body := send(goodPW, []byte("SQLite format 3\x00 and then nothing")); c != 400 || !strings.Contains(body, "not a Lighthouse backup") {
		t.Errorf("a broken file: %d", c)
	}
	if _, err := os.Stat(staged); err == nil {
		t.Fatal("a refused file must not be kept")
	}
	off = 0
	c, body := send(goodPW, file)
	if c != 200 || !strings.Contains(body, "Restoring") {
		t.Fatalf("restore: %d %.300s", c, body)
	}
	select {
	case <-restarted:
	case <-time.After(3 * time.Second):
		t.Fatal("no restart")
	}
	st, err := store.Open(staged)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if st.Setting("ui_title", "") != "Before" {
		t.Error("the staged file is not the backup")
	}
	rows, _ := st.AuditList(1)
	if len(rows) != 1 || rows[0].Action != "backup-restored" {
		t.Error("the restore must be in the restored audit log")
	}
	if u, _ := st.UserByID(1); u == nil || u.TOTPStep == 0 {
		t.Error("the code just used must not work a second time")
	}
	if left, _ := filepath.Glob(filepath.Join(h.srv.DataDir, "restore-*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestRestoreRefusesABackupOfAnotherMasterKey(t *testing.T) {
	h := newHarness(t)
	h.login()
	good := filepath.Join(t.TempDir(), "b.db")
	h.st.Backup(good)
	other, _, err := secrets.OpenBox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := checkRestore(good, h.srv.Box); err != nil {
		t.Errorf("own key: %v", err)
	}
	if err := checkRestore(good, other); err == nil || !strings.Contains(err.Error(), "master.key") {
		t.Errorf("another key: %v", err)
	}
}

func TestRestoreKeepsUsedBackupCodesUsed(t *testing.T) {
	for name, x := range map[string]struct{ then, now, want []string }{
		"some used":   {[]string{"a", "b", "c"}, []string{"b", "c"}, []string{"b", "c"}},
		"all used":    {[]string{"a", "b"}, nil, nil},
		"a newer set": {[]string{"a", "b"}, []string{"x", "y"}, []string{"a", "b"}}, // the password of then comes back too
	} {
		h := newHarness(t)
		h.login()
		h.st.SetUserBackup(1, x.then)
		file, out := filepath.Join(t.TempDir(), "b.db"), filepath.Join(t.TempDir(), "out.db")
		if err := h.st.Backup(file); err != nil {
			t.Fatal(err)
		}
		h.st.SetUserBackup(1, x.now)
		me, _ := h.st.UserByID(1)
		if err := prepareRestore(file, out, "admin", me); err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(out)
		if err != nil {
			t.Fatal(err)
		}
		if u, _ := st.UserByID(1); strings.Join(u.BackupHashes, ",") != strings.Join(x.want, ",") {
			t.Errorf("%s: %v", name, u.BackupHashes)
		}
		st.Close()
	}
}
