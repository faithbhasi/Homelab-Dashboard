package web

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// A single sign-on account has no Lighthouse password, so arming and scheduling are confirmed by
// signing in again at the identity provider (prompt=login). A successful sign-in stamps the session;
// stepUpSSO accepts the stamp once, for a few minutes.

func (s *Server) reauthPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	local := !strings.HasPrefix(ses.User.Name, "oidc:")
	s.render(w, r, ses, "reauth", 200, map[string]any{"Title": "Confirm with your identity provider", "Local": local,
		"Enabled": s.OIDC != nil && s.OIDC.Enabled(), "Done": r.URL.Query().Get("done") == "1", "Error": r.URL.Query().Get("e")})
}

func (s *Server) reauthStart(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if !strings.HasPrefix(ses.User.Name, "oidc:") || s.OIDC == nil || !s.OIDC.Enabled() {
		s.fail(w, r, ses, 400, "Only single sign-on accounts confirm this way. A local account types its password and an authenticator code.")
		return
	}
	to, err := s.OIDC.StartReauth(w, r)
	if err != nil {
		s.fail(w, r, ses, 502, "Single sign-on is not available: "+err.Error())
		return
	}
	// Not a redirect: form-action 'self' also covers where a posted form is redirected to, and Chromium blocks that.
	s.render(w, r, ses, "reauth", 200, map[string]any{"Title": "Confirm with your identity provider", "To": to, "RefreshTo": to, "RefreshSecs": 1})
}

// reauthDone finishes a re-authentication started on /reauth. It only counts for the person already signed in.
func (s *Server) reauthDone(w http.ResponseWriter, r *http.Request, sub string, ferr error) {
	ses := s.session(r)
	if ses == nil || ses.S.Stage != "full" {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if ferr != nil || "oidc:"+sub != ses.User.Name {
		s.Store.Audit(s.actor(ses), "reauth-failed", "the identity provider did not confirm this account")
		redirect(w, r, "/reauth?e=Confirmation+failed")
		return
	}
	s.Store.SetSessionExtra(ses.S.ID, reauthPrefix+strconv.FormatInt(time.Now().Unix(), 10))
	s.Store.Audit(s.actor(ses), "reauth", "confirmed with the identity provider")
	redirect(w, r, "/reauth?done=1")
}
