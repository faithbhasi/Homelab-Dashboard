package web

import (
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
)

// How confirmation works.
//
// A signed-in person needs no password or authenticator code for normal actions: Update now, start,
// restart and stop, VM and LXC power actions, Run now, pause and resume, cancelling, and switching a
// system to Notify only or Manual. Those still need the CSRF token, are rate limited and are audited
// (see act).
//
// Arming and scheduling need the password and a fresh authenticator code (see stepUp): switching a
// system to Armed or Scheduled, storing or replacing a credential, arming a one-off future job,
// creating or editing a schedule or window, setting a container policy to Auto, and turning on an
// opt-in that lets Lighthouse act without being asked. A single sign-on account has no password, so it
// confirms with its identity provider (see /reauth), or the person uses a local account.

// SettingMFAUpdateNow is "1" when Update now should also ask for the password and a code. Off by default.
const SettingMFAUpdateNow = "mfa_update_now"

const reauthPrefix = "reauth:"

// ReauthTTL is how long a re-authentication at the identity provider counts as a fresh confirmation.
const ReauthTTL = 5 * time.Minute

// act is the check in front of a normal action. It needs no password or code, but it counts the
// action against a per-person rate limit. It returns status 0 when the action may go on.
func (s *Server) act(r *http.Request, ses *Sess) (status int, msg string) {
	key := "act:" + ses.User.Name
	if err := s.acts.Allow(key); err != nil {
		return http.StatusTooManyRequests, "Too many actions in a short time. Wait a minute and try again."
	}
	s.acts.Fail(key) // every action is counted
	return 0, ""
}

// actUpdateNow is act, plus the password and a code when the person turned on "Also require MFA for Update now".
func (s *Server) actUpdateNow(r *http.Request, ses *Sess) (int, string) {
	if code, msg := s.act(r, ses); code != 0 {
		return code, msg
	}
	if s.mfaUpdateNow() {
		return s.stepUp(r, ses, "update-now")
	}
	return 0, ""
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
	ip, key := s.clientIP(r), "ctl:"+ses.User.Name
	if err := s.byUser.Allow(key); err != nil {
		return http.StatusTooManyRequests, err.Error()
	}
	if err := s.byIP.Allow(ip); err != nil {
		return http.StatusTooManyRequests, err.Error()
	}
	pw, code := field(r, "lh_password", "password"), strings.TrimSpace(field(r, "lh_code", "code"))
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

// stepUpSSO accepts a recent re-authentication at the identity provider, once.
func (s *Server) stepUpSSO(ses *Sess, what string) (int, string) {
	if t, ok := strings.CutPrefix(ses.S.Extra, reauthPrefix); ok {
		if n, err := strconv.ParseInt(t, 10, 64); err == nil && time.Since(time.Unix(n, 0)) <= ReauthTTL {
			s.Store.SetSessionExtra(ses.S.ID, "") // one confirmation covers one action
			ses.S.Extra = ""
			return 0, ""
		}
	}
	s.Store.Audit(s.actor(ses), what+"-denied", "no recent re-authentication at the identity provider")
	if s.OIDC == nil || !s.OIDC.Enabled() {
		return http.StatusForbidden, "Arming and scheduling need a local account with a password and an authenticator app."
	}
	return http.StatusForbidden, "Arming and scheduling need a fresh confirmation. Open Confirm with your identity provider (/reauth), sign in again there, then repeat this action. A local account with a password and authenticator app works too."
}

// mfaUpdateNow is true when Update now also asks for the password and a code: the person turned it on,
// or a login is stored (a stored login lets Lighthouse act by itself, so a session alone must not be
// enough to use it).
func (s *Server) mfaUpdateNow() bool {
	if s.Store.Setting(SettingMFAUpdateNow, "0") == "1" {
		return true
	}
	ts, _ := s.Store.Targets()
	for _, t := range ts {
		if s.Store.Cred(sched.SSHCredKey(t.ID)) != "" {
			return true
		}
	}
	return false
}
