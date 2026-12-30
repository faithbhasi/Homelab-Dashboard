package web

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
)

// How confirmation works: every action goes through guard (security.go), which counts it against a rate limit
// and, when its switch in Settings > Security is on, asks for the password and a fresh authenticator code. A
// single sign-on account has no password, so it confirms with its identity provider (see /reauth).

const reauthPrefix = "reauth:"

// ReauthTTL is how long a re-authentication at the identity provider counts as a fresh confirmation.
const ReauthTTL = 5 * time.Minute

// act is the check in front of a normal action. It needs no password or code, but it counts the
// action against a per-person rate limit. It returns status 0 when the action may go on.
func (s *Server) act(r *http.Request, ses *Sess) (status int, msg string) {
	if ses.counted { // protected did it already
		return 0, ""
	}
	if err := s.acts.Count("act:" + ses.User.Name); err != nil {
		return http.StatusTooManyRequests, "Too many actions in a short time. Wait a minute and try again."
	}
	ses.counted = true
	return 0, ""
}

// guess checks one password or code. Looking at the limits, checking and counting happen as one step, so guesses sent
// at the same moment cannot all pass before the first is counted. An empty ip leaves the address out of it.
// Never answer a request inside check: a slow reader would hold up every other sign-in.
func (s *Server) guess(user, ip string, check func() bool) (ok, locked bool, err error) {
	s.guessMu.Lock()
	defer s.guessMu.Unlock()
	if ip != "" {
		if err := s.byIP.Allow(ip); err != nil {
			return false, false, err
		}
	}
	if err := s.byUser.Allow(user); err != nil {
		return false, false, err
	}
	if check() {
		return true, false, nil
	}
	locked = s.byUser.Fail(user)
	if ip != "" && s.byIP.Fail(ip) {
		locked = true
	}
	return false, locked, nil
}

func field(r *http.Request, names ...string) string {
	for _, n := range names {
		if v := r.FormValue(n); v != "" {
			return v
		}
	}
	return ""
}

// stepUp checks the signed-in person's own password and a fresh authenticator code, typed for this
// action only and never remembered. Form fields are lh_password and lh_code when present (the page
// also asks for another password), otherwise password and code. It returns status 0 when it is fine;
// otherwise a status and a message for the page, and the denial is already audited.
func (s *Server) stepUp(r *http.Request, ses *Sess, what string) (status int, msg string) {
	if strings.HasPrefix(ses.User.Name, "oidc:") {
		return s.stepUpSSO(ses, what)
	}
	pw, code := field(r, "lh_password", "password"), strings.TrimSpace(field(r, "lh_code", "code"))
	_, ip := s.guessKeys(r, ses.User.Name)
	ok, _, err := s.guess("ctl:"+ses.User.Name, ip, func() bool {
		ok := auth.Verify(pw, ses.User.Salt, ses.User.Hash, auth.Params{MemKiB: ses.User.MemKiB, Time: ses.User.Iters})
		if ok {
			_, ok = s.checkSecond(ses.User.ID, code)
		}
		return ok
	})
	if err != nil {
		return http.StatusTooManyRequests, err.Error()
	}
	if !ok {
		s.Store.Audit(s.actor(ses), what+"-denied", "wrong password or code")
		return http.StatusUnauthorized, "The password or the authenticator code is not right (a code works once). Nothing was changed."
	}
	return 0, ""
}

// stepUpSSO accepts a recent re-authentication at the identity provider, once.
func (s *Server) stepUpSSO(ses *Sess, what string) (int, string) {
	if t, ok := strings.CutPrefix(ses.S.Extra, reauthPrefix); ok {
		if n, err := strconv.ParseInt(t, 10, 64); err == nil && time.Since(time.Unix(n, 0)) <= ReauthTTL && s.Store.TakeSessionExtra(ses.S.ID, ses.S.Extra) { // one confirmation covers one action
			ses.S.Extra = ""
			return 0, ""
		}
	}
	s.Store.Audit(s.actor(ses), what+"-denied", "no recent re-authentication at the identity provider")
	if s.OIDC == nil || !s.OIDC.Enabled() {
		return http.StatusForbidden, "This action needs a local account with a password and an authenticator app."
	}
	return http.StatusForbidden, "This action needs a fresh confirmation. Open Confirm with your identity provider (/reauth), sign in again there, then repeat this action. A local account with a password and authenticator app works too."
}
