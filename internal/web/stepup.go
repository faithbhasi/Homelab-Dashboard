package web

import (
	"net/http"
	"strings"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
)

// stepUp checks the signed-in person's own password and a fresh authenticator code. Every action that
// changes a system asks for it, typed for that action only and never remembered. It returns status 0
// when it is fine; otherwise status and a message for the page, and the denial is already audited.
func (s *Server) stepUp(r *http.Request, ses *Sess, what string) (status int, msg string) {
	if strings.HasPrefix(ses.User.Name, "oidc:") {
		return http.StatusForbidden, "This needs a local account with a password and an authenticator app. Single sign-on accounts cannot confirm it."
	}
	ip, key := s.clientIP(r), "ctl:"+ses.User.Name
	if err := s.byUser.Allow(key); err != nil {
		return http.StatusTooManyRequests, err.Error()
	}
	if err := s.byIP.Allow(ip); err != nil {
		return http.StatusTooManyRequests, err.Error()
	}
	pw, code := r.FormValue("password"), strings.TrimSpace(r.FormValue("code"))
	ok := auth.Verify(pw, ses.User.Salt, ses.User.Hash, auth.Params{MemKiB: ses.User.MemKiB, Time: ses.User.Iters})
	if ok {
		_, ok = s.checkSecond(ses.User.ID, code)
	}
	if !ok {
		s.byUser.Fail(key)
		s.byIP.Fail(ip)
		s.Store.Audit(s.actor(ses), what+"-denied", "wrong password or code")
		return http.StatusUnauthorized, "The password or the authenticator code is not right (a code works once). Nothing was changed."
	}
	return 0, ""
}
