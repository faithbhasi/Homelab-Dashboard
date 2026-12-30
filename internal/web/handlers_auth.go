package web

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

var userRe = regexp.MustCompile(`^[A-Za-z0-9._-]{3,32}$`)

func totpAAD(id int64) string { return fmt.Sprintf("totp:%d", id) }

func (s *Server) setupForm(w http.ResponseWriter, r *http.Request) {
	if s.Store.CountUsers() > 0 {
		redirect(w, r, "/login")
		return
	}
	s.render(w, r, nil, "setup", 200, map[string]any{"Title": "Welcome"})
}

func (s *Server) setupPost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	r.ParseForm()
	ip := s.clientIP(r)
	s.setupMu.Lock() // before the limit is read, so guesses sent at once are counted one by one
	defer s.setupMu.Unlock()
	if err := s.byIP.Allow("setup:" + ip); err != nil {
		s.render(w, r, nil, "setup", 429, map[string]any{"Title": "Welcome", "Error": err.Error()})
		return
	}
	fail := func(msg string) {
		s.render(w, r, nil, "setup", 400, map[string]any{"Title": "Welcome", "Error": msg, "Username": r.FormValue("username")})
	}
	if s.Store.CountUsers() > 0 {
		redirect(w, r, "/login")
		return
	}
	code := s.setupCodeLocked()
	if !auth.EqualConst(strings.TrimSpace(r.FormValue("code")), code) {
		s.byIP.Fail("setup:" + ip)
		fail("That setup code is wrong. It is printed in the container log when Lighthouse starts.")
		return
	}
	name, pw := strings.TrimSpace(r.FormValue("username")), r.FormValue("password")
	switch {
	case !userRe.MatchString(name):
		fail("The user name needs 3 to 32 letters, numbers, dots, dashes or underscores.")
		return
	case auth.CheckPassword(pw) != nil:
		fail(auth.CheckPassword(pw).Error())
		return
	case pw != r.FormValue("confirm"):
		fail("The two passwords do not match.")
		return
	}
	salt, key := auth.Hash(pw, auth.Default)
	u := &store.User{Name: name, Salt: salt, Hash: key, MemKiB: auth.Default.MemKiB, Iters: auth.Default.Time}
	if err := s.Store.CreateUser(u); err != nil {
		fail("Could not create the user: " + err.Error())
		return
	}
	raw, b32 := auth.NewTOTPSecret()
	s.Store.SetUserTOTP(u.ID, s.Box.Seal([]byte(b32), totpAAD(u.ID)), false, nil)
	secrets.Zero(raw)
	s.Store.SetSetting(settingSecNotice, "0")
	s.Store.Audit(name, "setup", "first administrator created from "+ip)
	if _, err := s.newSession(w, r, u.ID, "enrol", 30*time.Minute); err != nil {
		s.fail(w, r, nil, 500, err.Error())
		return
	}
	redirect(w, r, "/totp/setup")
}

// setupCodeLocked is SetupCode for callers already holding setupMu.
func (s *Server) setupCodeLocked() string {
	if s.setupCode == "" {
		s.setupMu.Unlock()
		c := s.SetupCode()
		s.setupMu.Lock()
		return c
	}
	return s.setupCode
}

func (s *Server) enrolSession(w http.ResponseWriter, r *http.Request) *Sess {
	ses := s.session(r)
	if ses == nil || ses.S.Stage != "enrol" {
		redirect(w, r, "/login")
		return nil
	}
	return ses
}

func (s *Server) enrolForm(w http.ResponseWriter, r *http.Request) {
	ses := s.enrolSession(w, r)
	if ses == nil {
		return
	}
	s.renderEnrol(w, r, ses, "", 200)
}

func (s *Server) renderEnrol(w http.ResponseWriter, r *http.Request, ses *Sess, errMsg string, status int) {
	b32, err := s.Box.Open(ses.User.TOTPSealed, totpAAD(ses.User.ID))
	if err != nil {
		s.fail(w, r, ses, 500, "The authenticator secret cannot be read: "+err.Error())
		return
	}
	png, err := auth.QRPNG(auth.ProvisioningURI("Lighthouse", ses.User.Name, string(b32)))
	if err != nil {
		s.fail(w, r, ses, 500, err.Error())
		return
	}
	s.render(w, r, ses, "totp_setup", status, map[string]any{
		"Title": "Set up your authenticator", "Secret": groupSecret(string(b32)),
		"QR": template_dataURI(png), "Error": errMsg,
	})
}

func (s *Server) enrolPost(w http.ResponseWriter, r *http.Request) {
	ses := s.enrolSession(w, r)
	if ses == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	r.ParseForm()
	if !auth.EqualConst(r.FormValue("csrf"), ses.S.CSRF) {
		s.fail(w, r, ses, 403, "The page expired. Reload it and try again.")
		return
	}
	b32, err := s.Box.Open(ses.User.TOTPSealed, totpAAD(ses.User.ID))
	if err != nil {
		s.fail(w, r, ses, 500, err.Error())
		return
	}
	key, err := auth.DecodeTOTPSecret(string(b32))
	var step int64
	ok, _, lerr := s.guess("2fa:"+ses.User.Name, "", func() (ok bool) {
		if err == nil {
			step, ok = auth.VerifyTOTP(key, time.Now().Unix(), strings.ReplaceAll(strings.TrimSpace(r.FormValue("code")), " ", ""))
		}
		return ok
	})
	if lerr != nil {
		s.renderEnrol(w, r, ses, lerr.Error(), 429)
		return
	}
	if !ok {
		s.renderEnrol(w, r, ses, "That code is not right. Check the time on your phone and try the next code.", 400)
		return
	}
	codes, hashes := auth.NewBackupCodes(10)
	s.Store.SetUserTOTP(ses.User.ID, ses.User.TOTPSealed, true, hashes)
	s.Store.SetUserTOTPStep(ses.User.ID, step)
	s.Store.Audit(ses.User.Name, "totp-enrolled", "")
	s.signin(r, ses.User.Name, true, "Signed in with a new authenticator")
	s.knowBrowser(w, ses.User.Name)
	if err := s.promote(w, ses); err != nil {
		s.fail(w, r, ses, 500, err.Error())
		return
	}
	s.render(w, r, &Sess{User: ses.User, S: &store.Session{Stage: "full", CSRF: ses.S.CSRF}}, "backup_codes", 200, map[string]any{"Title": "Save your backup codes", "Codes": codes})
}

func (s *Server) loginForm(w http.ResponseWriter, r *http.Request) {
	if s.Store.CountUsers() == 0 {
		redirect(w, r, "/setup")
		return
	}
	if ses := s.session(r); ses != nil && ses.S.Stage == "full" {
		redirect(w, r, "/")
		return
	}
	s.render(w, r, nil, "login", 200, map[string]any{"Title": "Sign in", "OIDC": s.OIDC != nil && s.OIDC.Enabled()})
}

func (s *Server) loginPost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	r.ParseForm()
	ip := s.clientIP(r)
	name, pw := strings.TrimSpace(r.FormValue("username")), r.FormValue("password")
	show := func(status int, msg string) {
		s.render(w, r, nil, "login", status, map[string]any{"Title": "Sign in", "Error": msg, "Username": name, "OIDC": s.OIDC != nil && s.OIDC.Enabled()})
	}
	shown := name // a name nobody has may be a password typed in the wrong box, so it is not kept
	if _, err := s.Store.UserByName(name); err != nil {
		shown = "unknown name"
	}
	var u *store.User
	key, from := s.guessKeys(r, name)
	ok, locked, err := s.guess(key, from, func() bool {
		var err error
		if u, err = s.Store.UserByName(name); err == nil && !strings.HasPrefix(u.Name, "oidc:") {
			return auth.Verify(pw, u.Salt, u.Hash, auth.Params{MemKiB: u.MemKiB, Time: u.Iters})
		}
		auth.BurnHash(pw, auth.Default) // same timing for unknown users
		return false
	})
	if err != nil {
		show(429, err.Error())
		return
	}
	if !ok {
		if locked {
			s.Store.Audit("system", "lockout", "user "+clip(shown)+" locked after repeated failures from "+ip)
			s.signin(r, clip(shown), false, "Locked out")
		} else {
			s.signin(r, clip(shown), false, "Wrong password")
		}
		s.Store.Audit("system", "login-failed", "user "+clip(shown)+" from "+ip)
		show(401, "Wrong user name or password.")
		return
	}
	stage, to, ttl := "pw", "/login/second", 15*time.Minute
	if !u.TOTPConfirmed {
		stage, to = "enrol", "/totp/setup"
	} else if !s.asks(askSignIn) {
		stage, to, ttl = "full", "/", s.sessionTTL()
		s.byUser.Reset(key)
		s.knowBrowser(w, u.Name)
		s.Store.Audit(u.Name, "login", "from "+ip+", password only: the sign-in code is off")
		s.byIP.Reset(ip)
		s.signin(r, u.Name, true, "Signed in with the password only")
	}
	if _, err := s.newSession(w, r, u.ID, stage, ttl); err != nil {
		show(500, err.Error())
		return
	}
	redirect(w, r, to)
}

// guessKeys says under which name and address a guess of the password is counted. A browser that signed in before has a
// limit of its own, so a stranger who types this user name again and again cannot lock its owner out. All others share
// one for the name and one for the address.
func (s *Server) guessKeys(r *http.Request, name string) (key, ip string) {
	if c, err := r.Cookie(s.browserCookie()); err == nil {
		if id, err := s.Box.Open(c.Value, "browser:"+name); err == nil {
			return "browser:" + string(id), ""
		}
	}
	return "login:" + clip(name), s.clientIP(r)
}

func (s *Server) browserCookie() string {
	if s.Secure {
		return "__Host-updmon_browser"
	}
	return "updmon_browser"
}

// knowBrowser marks this browser as one that signed in as name. The mark signs nobody in.
func (s *Server) knowBrowser(w http.ResponseWriter, name string) {
	_, id := auth.NewToken()
	http.SetCookie(w, &http.Cookie{Name: s.browserCookie(), Value: s.Box.Seal([]byte(id), "browser:"+name), Path: "/", HttpOnly: true, Secure: s.Secure,
		SameSite: http.SameSiteStrictMode, MaxAge: 365 * 24 * 3600})
}

func clip(s string) string {
	if len(s) > 40 {
		return s[:40]
	}
	return s
}

func (s *Server) pwSession(w http.ResponseWriter, r *http.Request) *Sess {
	ses := s.session(r)
	if ses == nil || ses.S.Stage != "pw" {
		redirect(w, r, "/login")
		return nil
	}
	return ses
}

func (s *Server) pushAvailable(u *store.User) bool {
	return s.Push != nil && s.Push.Enabled() && u.Second == "push"
}

func (s *Server) secondForm(w http.ResponseWriter, r *http.Request) {
	ses := s.pwSession(w, r)
	if ses == nil {
		return
	}
	s.renderSecond(w, r, ses, "", 200)
}

func (s *Server) renderSecond(w http.ResponseWriter, r *http.Request, ses *Sess, msg string, status int) {
	s.render(w, r, ses, "second", status, map[string]any{"Title": "Second check", "Error": msg, "Push": s.pushAvailable(ses.User)})
}

func (s *Server) secondPost(w http.ResponseWriter, r *http.Request) {
	ses := s.pwSession(w, r)
	if ses == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	r.ParseForm()
	if !auth.EqualConst(r.FormValue("csrf"), ses.S.CSRF) {
		s.fail(w, r, ses, 403, "The page expired. Sign in again.")
		return
	}
	ip, used := s.clientIP(r), ""
	_, from := s.guessKeys(r, ses.User.Name)
	ok, locked, err := s.guess("2fa:"+ses.User.Name, from, func() (ok bool) {
		used, ok = s.checkSecond(ses.User.ID, strings.TrimSpace(r.FormValue("code")))
		return ok
	})
	if err != nil {
		s.renderSecond(w, r, ses, err.Error(), 429)
		return
	}
	if !ok {
		result := "Wrong code"
		if locked {
			result = "Locked out"
			s.Store.Audit("system", "lockout", "second check of user "+ses.User.Name+" locked after repeated failures from "+ip)
		}
		s.signin(r, ses.User.Name, false, result)
		s.Store.Audit("system", "second-check-failed", "user "+ses.User.Name+" from "+ip)
		s.renderSecond(w, r, ses, "That code is not right or was already used.", 401)
		return
	}
	s.finishLogin(w, r, ses, used)
}

// checkSecond verifies an authenticator or backup code and spends it. It runs under a lock, on
// a fresh copy of the user, so two requests carrying the same code cannot both succeed, and two
// different backup codes used at once cannot bring each other back.
func (s *Server) checkSecond(userID int64, code string) (used string, ok bool) {
	s.secondMu.Lock()
	defer s.secondMu.Unlock()
	u, err := s.Store.UserByID(userID)
	if err != nil {
		return "", false
	}
	if strings.Contains(code, "-") { // backup code
		if rem, good := auth.UseBackupCode(u.BackupHashes, code); good {
			s.Store.SetUserBackup(u.ID, rem)
			return fmt.Sprintf("backup code (%d left)", len(rem)), true
		}
		return "", false
	}
	b32, err := s.Box.Open(u.TOTPSealed, totpAAD(u.ID))
	if err != nil {
		return "", false
	}
	sec, err := auth.DecodeTOTPSecret(string(b32))
	if err != nil {
		return "", false
	}
	step, good := auth.VerifyTOTP(sec, time.Now().Unix(), strings.ReplaceAll(code, " ", ""))
	if good && step > u.TOTPStep { // a code works once
		s.Store.SetUserTOTPStep(u.ID, step)
		return "authenticator code", true
	}
	return "", false
}

func (s *Server) finishLogin(w http.ResponseWriter, r *http.Request, ses *Sess, how string) {
	if err := s.promote(w, ses); err != nil {
		s.fail(w, r, ses, 500, err.Error())
		return
	}
	key, _ := s.guessKeys(r, ses.User.Name)
	s.byUser.Reset(key)
	s.byUser.Reset("2fa:" + ses.User.Name)
	s.knowBrowser(w, ses.User.Name)
	s.byIP.Reset(s.clientIP(r))
	s.Store.Audit(ses.User.Name, "login", "from "+s.clientIP(r)+" with "+how)
	s.signin(r, ses.User.Name, true, "Signed in with "+how)
	redirect(w, r, "/")
}

// ---- push approval

func (s *Server) pushStart(w http.ResponseWriter, r *http.Request) {
	ses := s.pwSession(w, r)
	if ses == nil {
		return
	}
	r.ParseForm()
	if !auth.EqualConst(r.FormValue("csrf"), ses.S.CSRF) || !s.pushAvailable(ses.User) {
		redirect(w, r, "/login/second")
		return
	}
	if err := s.byUser.Count("push:" + ses.User.Name); err != nil { // counts every prompt: only a few a minute
		s.renderSecond(w, r, ses, err.Error(), 429)
		return
	}
	ch, err := s.Push.Start(r.Context(), ses.User.Name)
	if err != nil {
		s.renderSecond(w, r, ses, "Could not send the prompt: "+err.Error()+". Use the code from your authenticator app.", 502)
		return
	}
	s.Store.SetSessionExtra(ses.S.ID, "push:"+ch)
	s.Store.Audit(ses.User.Name, "push-prompt", "sign-in approval sent")
	redirect(w, r, "/login/push")
}

func (s *Server) pushStatus(w http.ResponseWriter, r *http.Request) {
	ses := s.pwSession(w, r)
	if ses == nil {
		return
	}
	if s.Push == nil {
		redirect(w, r, "/login/second")
		return
	}
	ch := strings.TrimPrefix(ses.S.Extra, "push:")
	if ch == "" || ch == ses.S.Extra {
		redirect(w, r, "/login/second")
		return
	}
	switch st := s.Push.Poll(r.Context(), ch); st {
	case "approved":
		s.Store.SetSessionExtra(ses.S.ID, "")
		s.finishLogin(w, r, ses, "push approval")
	case "denied", "expired":
		s.Store.SetSessionExtra(ses.S.ID, "")
		if st == "denied" {
			s.Store.Audit(ses.User.Name, "push-denied", "sign-in approval was denied or the wrong number was tapped")
			s.signin(r, ses.User.Name, false, "Denied on the phone")
		}
		msg := "The prompt expired."
		if st == "denied" {
			msg = "The approval was denied or the wrong number was tapped. If that was not you, change your password."
		}
		s.renderSecond(w, r, ses, msg, 401)
	default:
		s.render(w, r, ses, "push_wait", 200, map[string]any{"Title": "Approve on your phone", "Number": s.Push.Number(ch), "RefreshTo": "/login/push"})
	}
}

// ---- OIDC (optional)

func (s *Server) oidcStart(w http.ResponseWriter, r *http.Request) {
	if s.OIDC == nil || !s.OIDC.Enabled() {
		http.NotFound(w, r)
		return
	}
	to, err := s.OIDC.StartURL(w, r)
	if err != nil {
		s.render(w, r, nil, "login", 502, map[string]any{"Title": "Sign in", "Error": "Single sign-on is not available: " + err.Error()})
		return
	}
	http.Redirect(w, r, to, http.StatusFound)
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	if s.OIDC == nil || !s.OIDC.Enabled() {
		http.NotFound(w, r)
		return
	}
	ip := s.clientIP(r)
	if err := s.byIP.Allow(ip); err != nil {
		s.render(w, r, nil, "login", 429, map[string]any{"Title": "Sign in", "Error": err.Error()})
		return
	}
	reauth := s.OIDC.Reauth(r)
	sub, err := s.OIDC.Finish(w, r)
	if reauth {
		s.reauthDone(w, r, sub, err)
		return
	}
	if err != nil {
		s.byIP.Fail(ip)
		s.Store.Audit("system", "sso-failed", err.Error())
		s.signin(r, "single sign-on", false, "Single sign-on failed")
		s.render(w, r, nil, "login", 401, map[string]any{"Title": "Sign in", "Error": "Single sign-on failed: " + err.Error()})
		return
	}
	name := "oidc:" + sub
	u, err := s.Store.UserByName(name)
	if err != nil {
		salt, hash := make([]byte, 16), make([]byte, 32)
		rand.Read(salt)
		rand.Read(hash) // unusable password: this account signs in through the provider only
		u = &store.User{Name: name, Salt: salt, Hash: hash, MemKiB: auth.Default.MemKiB, Iters: auth.Default.Time}
		if err := s.Store.CreateUser(u); err != nil {
			s.render(w, r, nil, "login", 500, map[string]any{"Title": "Sign in", "Error": err.Error()})
			return
		}
	}
	// the provider already enforced its own second check
	if _, err := s.newSession(w, r, u.ID, "full", s.sessionTTL()); err != nil {
		s.render(w, r, nil, "login", 500, map[string]any{"Title": "Sign in", "Error": err.Error()})
		return
	}
	s.Store.Audit(name, "login", "from "+ip+" with single sign-on")
	s.signin(r, name, true, "Signed in with single sign-on")
	redirect(w, r, "/")
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.Store.DeleteSession(ses.S.ID)
	s.clearCookie(w)
	s.Store.Audit(ses.User.Name, "logout", "")
	redirect(w, r, "/login")
}

var _ = context.Background
