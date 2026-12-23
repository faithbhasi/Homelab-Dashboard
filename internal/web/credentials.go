package web

import (
	"net/http"
	"strconv"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// A stored credential this old is flagged so you remember to rotate it.
const rotateAfter = 180 * 24 * time.Hour

type credRow struct {
	T       *store.Target
	Spec    Spec
	Stored  bool
	Needs   bool // this kind of system uses a stored secret at all
	Changed time.Time
	Old     bool
	Result  string
	ResBad  bool

	CanUpdate bool
	Login     string    // the user name of the saved update login
	Newest    time.Time // when either was last saved
}

func (s *Server) credRows() []credRow {
	ts, _ := s.Store.Targets()
	logins := s.Store.CredKeys("ssh:")
	var rows []credRow
	for _, t := range ts {
		sp := specs[t.Kind]
		r := credRow{T: t, Spec: sp, Needs: sp.SecretLabel != "", Stored: t.SecretSealed != "", Changed: t.SecretChanged}
		r.CanUpdate, r.Login = patchable[t.Kind] && !t.NotifyOnly(), s.storedUser(t.ID)
		if r.Stored {
			r.Newest = r.Changed
		}
		if at := logins[sched.SSHCredKey(t.ID)]; r.Login != "" && at.After(r.Newest) {
			r.Newest = at
		}
		r.Old = r.Stored && !r.Changed.IsZero() && time.Since(r.Changed) > rotateAfter
		rows = append(rows, r)
	}
	return rows
}

func (s *Server) credentials(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.renderCreds(w, r, ses, nil, 200)
}

func (s *Server) renderCreds(w http.ResponseWriter, r *http.Request, ses *Sess, mark func(*credRow), status int) {
	rows := s.credRows()
	if mark != nil {
		for i := range rows {
			mark(&rows[i])
		}
	}
	d := s.settingsData(ses, "", "")
	for k, v := range map[string]any{"Title": "Systems", "Rows": rows, "Flash": flashFrom(r), "Days": int(rotateAfter.Hours() / 24)} {
		d[k] = v
	}
	s.render(w, r, ses, "credentials", status, d)
}

func (s *Server) credTarget(w http.ResponseWriter, r *http.Request, ses *Sess) *store.Target {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	t, err := s.Store.Target(id)
	if err != nil {
		s.fail(w, r, ses, 404, "No such system.")
		return nil
	}
	return t
}

// credentialTest re-checks the stored credential without changing anything.
func (s *Server) credentialTest(w http.ResponseWriter, r *http.Request, ses *Sess) {
	t := s.credTarget(w, r, ses)
	if t == nil {
		return
	}
	if code, msg := s.act(r, ses); code != 0 {
		s.fail(w, r, ses, code, msg)
		return
	}
	var plain []byte
	if t.SecretSealed != "" {
		var err error
		if plain, err = s.Box.Open(t.SecretSealed, t.AAD()); err != nil {
			s.renderCreds(w, r, ses, func(c *credRow) {
				if c.T.ID == t.ID {
					c.Result, c.ResBad = "The stored credential cannot be read: "+err.Error()+". Was master.key replaced? Rotate it to store a new one.", true
				}
			}, 200)
			return
		}
	}
	res := s.Runner.Check(r.Context(), t.Kind, t.Config, plain)
	secrets.Zero(plain)
	s.Store.Audit(s.actor(ses), "credential-tested", t.Name)
	s.renderCreds(w, r, ses, func(c *credRow) {
		if c.T.ID != t.ID {
			return
		}
		if res.Err != nil {
			c.Result, c.ResBad = "Test failed: "+res.Err.Error(), true
		} else {
			c.Result = "Works."
		}
	}, 200)
}

// credForget asks which of the two credentials of a system to erase.
func (s *Server) credForget(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if t := s.credTarget(w, r, ses); t != nil {
		s.render(w, r, ses, "credforget", 200, map[string]any{"Title": "Forget a credential", "T": t, "Check": t.SecretSealed != "", "Login": s.storedUser(t.ID)})
	}
}

func (s *Server) rotateForm(w http.ResponseWriter, r *http.Request, ses *Sess) {
	t := s.credTarget(w, r, ses)
	if t == nil {
		return
	}
	s.renderRotate(w, r, ses, t, "", 200)
}

func (s *Server) renderRotate(w http.ResponseWriter, r *http.Request, ses *Sess, t *store.Target, errMsg string, status int) {
	s.render(w, r, ses, "rotate", status, map[string]any{"Title": "Rotate the credential for " + t.Name, "T": t, "Spec": specs[t.Kind], "Error": errMsg})
}

// rotatePost tests the new credential first. The old one is replaced only if the new one works.
func (s *Server) rotatePost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	t := s.credTarget(w, r, ses)
	if t == nil {
		return
	}
	if code, msg := s.act(r, ses); code != 0 {
		s.renderRotate(w, r, ses, t, msg, code)
		return
	}
	if err := s.saveCheck(r.Context(), s.actor(ses), t, r.FormValue("secret")); err != nil {
		s.renderRotate(w, r, ses, t, err.Error(), 400)
		return
	}
	redirect(w, r, "/systems/credentials"+flashParam("rotated"))
}
