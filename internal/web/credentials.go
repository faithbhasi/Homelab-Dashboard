package web

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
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
}

func (s *Server) credRows() []credRow {
	ts, _ := s.Store.Targets()
	var rows []credRow
	for _, t := range ts {
		sp := specs[t.Kind]
		r := credRow{T: t, Spec: sp, Needs: sp.SecretLabel != "", Stored: t.SecretSealed != "", Changed: t.SecretChanged}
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
	s.render(w, r, ses, "credentials", status, map[string]any{"Title": "Credentials", "Rows": rows, "Flash": flashFrom(r), "Days": int(rotateAfter.Hours() / 24)})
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
	sp := specs[t.Kind]
	if sp.SecretLabel == "" {
		s.fail(w, r, ses, 400, "This kind of system has no stored credential.")
		return
	}
	secret := r.FormValue("secret")
	if sp.SecretArea {
		secret = normalisePEM(secret)
	} else {
		secret = strings.TrimSpace(secret) // a pasted token often carries a trailing newline
	}
	bad := func(m string) { s.renderRotate(w, r, ses, t, m, 400) }
	if err := auth.CheckLength(secret); err != nil {
		bad(sp.SecretLabel + ": " + err.Error())
		return
	}
	plain := []byte(secret)
	res := s.Runner.Check(r.Context(), t.Kind, t.Config, plain)
	if res.Err != nil {
		secrets.Zero(plain)
		bad("The new credential did not work, so nothing was changed: " + res.Err.Error())
		return
	}
	err := s.Store.SetTargetSecret(t.ID, s.Box.Seal(plain, t.AAD()))
	secrets.Zero(plain)
	if err != nil {
		bad(err.Error())
		return
	}
	s.Vault.Wipe("target:" + strconv.FormatInt(t.ID, 10))
	s.Store.Audit(s.actor(ses), "credential-rotated", t.Name)
	redirect(w, r, "/credentials"+flashParam("rotated"))
}
