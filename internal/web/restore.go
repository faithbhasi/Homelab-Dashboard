package web

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// maxBackup is the largest backup file accepted.
const maxBackup = 256 << 20

// Restoring a backup takes two steps, so a file that does not work never replaces the live database: the upload is
// opened, checked and put aside here, and the next start of Lighthouse swaps it in (store.ApplyRestore), keeping a copy
// of what was there. Restart, set by main, starts Lighthouse again by itself.

func (s *Server) restorePost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	unverified := false
	bad := func(code int, msg string) {
		d := s.settingsData(ses, "", msg)
		d["Tab"], d["Unverified"] = "backup", unverified
		s.render(w, r, ses, "settings", code, d)
	}
	if code, msg := s.guardStrict(r, ses, "backup-restore"); code != 0 {
		bad(code, msg)
		return
	}
	if s.Sched.Engine.Current() != 0 {
		bad(409, "A job is running. Wait until it is done, then restore.")
		return
	}
	in, _, err := r.FormFile("backup")
	if err != nil {
		bad(400, "Choose a backup file first.")
		return
	}
	defer in.Close()
	dir, err := os.MkdirTemp(s.DataDir, "restore-")
	if err != nil {
		bad(500, "Could not save the file: "+err.Error())
		return
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "in.db")
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = io.Copy(out, in)
		err = errors.Join(err, out.Close())
	}
	if err != nil {
		bad(500, "Could not save the file: "+err.Error())
		return
	}
	signed, err := s.Box.Unsign(tmp) // first: opening the file changes it
	if err != nil {
		bad(500, "Could not read the file: "+err.Error())
		return
	}
	if err := checkRestore(tmp, s.Box); err != nil {
		bad(400, "Nothing was changed. "+err.Error())
		return
	}
	if !signed {
		s.Store.Audit(s.actor(ses), "backup-unverified", "accepted: "+strconv.FormatBool(r.FormValue("unverified") == "1"))
		if r.FormValue("unverified") != "1" {
			unverified = true
			bad(400, "Nothing was changed. Lighthouse cannot tell whether this file was changed after it was made: it has no valid signature. That is normal for a backup made by an older Lighthouse or with another master.key. A changed file could switch protections off or send your logins to another machine. If you trust the place it was kept in, choose it again and tick the box.")
			return
		}
	}
	me, err := s.Store.UserByID(ses.User.ID) // again: the code typed just now moved the counter on
	if err == nil {
		err = prepareRestore(tmp, filepath.Join(s.DataDir, store.RestoreFile), s.actor(ses), me, s.Store)
	}
	if err != nil {
		bad(500, "Nothing was changed. The backup could not be prepared: "+err.Error())
		return
	}
	s.Store.Audit(s.actor(ses), "backup-restored", "")
	d := map[string]any{"Title": "Restoring", "Auto": s.Restart != nil}
	if s.Restart != nil {
		d["RefreshTo"], d["RefreshSecs"] = "/login", 6
	}
	s.render(w, r, ses, "restoring", 200, d)
	if s.Restart != nil {
		s.Restart()
	}
}

// checkRestore says why a file cannot be restored here, in words for the person.
func checkRestore(path string, box *secrets.Box) error {
	st, err := store.Open(path) // on a private copy: this also brings an older backup up to date
	if err != nil {
		return errors.New("That is not a Lighthouse backup, or the file is damaged.")
	}
	defer st.Close()
	users, err := st.Users()
	if err != nil || len(users) == 0 || !st.Healthy() {
		return errors.New("That is not a Lighthouse backup, or the file is damaged.")
	}
	other := errors.New("The backup was made with another master.key, so its logins cannot be read here. Put that master.key in the data folder first.")
	for _, u := range users {
		if u.TOTPSealed != "" {
			b, err := box.Open(u.TOTPSealed, totpAAD(u.ID))
			if err != nil {
				return other
			}
			secrets.Zero(b)
		}
	}
	ts, err := st.Targets()
	if err != nil {
		return errors.New("That is not a Lighthouse backup, or the file is damaged.")
	}
	for _, t := range ts {
		if t.SecretSealed != "" {
			b, err := box.Open(t.SecretSealed, t.AAD())
			if err != nil {
				return other
			}
			secrets.Zero(b)
		}
	}
	return nil
}

// prepareRestore makes the checked copy ready and puts it in place for the next start: everyone signs in again, me signs
// in as today (a password, authenticator, backup code or summary token replaced since the backup does not come back), a
// code used since the backup cannot be used twice, and a job that was due in the meantime does not run late.
func prepareRestore(tmp, final, actor string, me *store.User, live *store.Store) error {
	st, err := store.Open(tmp)
	if err != nil {
		return err
	}
	defer st.Close()
	users, err := st.Users()
	if err != nil {
		return err
	}
	for _, u := range users {
		if err := errors.Join(st.DeleteUserSessions(u.ID), st.SetUserTOTPStep(u.ID, max(me.TOTPStep, u.TOTPStep))); err != nil {
			return err
		}
		if u.ID != me.ID || u.Name != me.Name {
			continue
		}
		if err := errors.Join(st.SetUserPassword(u.ID, me.Salt, me.Hash, me.MemKiB, me.Iters), st.SetUserTOTP(u.ID, me.TOTPSealed, me.TOTPConfirmed, me.BackupHashes)); err != nil {
			return err
		}
	}
	for _, k := range []string{settingSummarySHA, settingSummaryAt} {
		if err := st.SetSetting(k, live.Setting(k, "")); err != nil {
			return err
		}
	}
	if err := jobs.NewEngine(st).SkipDue(time.Now(), "a backup was restored after this was due"); err != nil {
		return err
	}
	st.Audit(actor, "backup-restored", "")
	part := tmp + ".ready" // one file, without the write-ahead log
	if err := st.Backup(part); err != nil {
		return err
	}
	return os.Rename(part, final)
}
