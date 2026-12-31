package web

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/lighthouse/internal/auth"
	"github.com/faithbhasi/lighthouse/internal/secrets"
	"github.com/faithbhasi/lighthouse/internal/store"
)

type idleOpt struct{ Mins, Label string }

var idleOpts = []idleOpt{{"15", "15 minutes"}, {"30", "30 minutes"}, {"60", "1 hour"}, {"240", "4 hours"}, {"0", "Never"}}

func validIdle(v string) bool {
	for _, o := range idleOpts {
		if o.Mins == v {
			return true
		}
	}
	return false
}

// idleLimit is how long a session may go unused. 0 means it never ends for that reason.
func (s *Server) idleLimit() time.Duration {
	v := s.Store.Setting("idle_minutes", "30")
	if !validIdle(v) {
		v = "30"
	}
	n, _ := strconv.Atoi(v)
	return time.Duration(n) * time.Minute
}

// byItself is true for the requests a page makes without anyone using it: fetching itself, event streams,
// the refresh without JavaScript with the pictures and styles it loads, and asking how long the session has left.
func byItself(r *http.Request) bool {
	return r.Header.Get("X-Live") != "" || strings.Contains(r.Header.Get("Accept"), "text/event-stream") ||
		strings.HasSuffix(r.URL.Path, "/stream") || r.URL.Path == "/live/events" ||
		(r.Method == http.MethodGet && (r.URL.Query().Get("auto") == "1" || r.URL.Path == "/alive" || r.URL.Path == "/board.css" ||
			strings.HasPrefix(r.URL.Path, "/board/img/") || strings.HasPrefix(r.URL.Path, "/logos/")))
}

// touchSession notes real use, at most every 15 seconds to spare the disk.
func (s *Server) touchSession(r *http.Request, ses *Sess) {
	if !byItself(r) && time.Since(ses.S.LastSeen) > 15*time.Second {
		s.Store.TouchSession(ses.S.ID, time.Now())
	}
}

// sessionLeft is how long this session lasts if nobody uses it from now on.
func (s *Server) sessionLeft(x *store.Session) time.Duration {
	left := time.Until(x.Expires)
	if idle := s.idleLimit(); idle > 0 {
		left = min(left, time.Until(x.LastSeen.Add(idle)))
	}
	return left
}

// stillIn is asked by open streams, which outlive the check at the start of their request.
func (s *Server) stillIn(ses *Sess) bool {
	x, err := s.Store.Session(ses.S.ID)
	return err == nil && s.sessionLeft(x) > 0
}

// alive answers how many seconds are left. A POST is the "Stay signed in" button or real input on the page.
func (s *Server) alive(w http.ResponseWriter, r *http.Request, ses *Sess) {
	x, err := s.Store.Session(ses.S.ID)
	if err != nil {
		redirect(w, r, "/login")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"left": int(s.sessionLeft(x).Seconds()), "fixed": int(time.Until(x.Expires).Seconds())})
}

// signin records one attempt to sign in.
func (s *Server) signin(r *http.Request, user string, ok bool, result string) {
	s.Store.AddSignin(store.Signin{User: user, IP: s.clientIP(r), UA: userAgent(r), OK: ok, Result: result})
}

func userAgent(r *http.Request) string {
	ua := r.UserAgent()
	if len(ua) > 200 {
		ua = ua[:200]
	}
	return strings.ToValidUTF8(ua, "")
}

// browserName turns a user agent into "Firefox on Linux".
func browserName(ua string) string {
	find := func(pairs [][2]string) string {
		for _, p := range pairs {
			if strings.Contains(ua, p[0]) {
				return p[1]
			}
		}
		return ""
	}
	// order matters: Edge and Opera also say Chrome, Chrome also says Safari, Android also says Linux
	b := find([][2]string{{"Edg", "Edge"}, {"OPR/", "Opera"}, {"SamsungBrowser", "Samsung Internet"}, {"Firefox", "Firefox"}, {"FxiOS", "Firefox"}, {"CriOS", "Chrome"}, {"Chrome", "Chrome"}, {"Safari", "Safari"}, {"curl", "curl"}})
	o := find([][2]string{{"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Android", "Android"}, {"Windows", "Windows"}, {"Mac OS X", "Mac"}, {"CrOS", "ChromeOS"}, {"Linux", "Linux"}})
	switch {
	case b != "" && o != "":
		return b + " on " + o
	case b+o != "":
		return b + o
	}
	return "Unknown browser"
}

// deviceRef is the short name of a session on the page: the page never carries a whole session id.
func deviceRef(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

type deviceRow struct {
	store.Session
	Ref, User, Browser string
	This               bool
}

func (s *Server) devices(ses *Sess) []deviceRow {
	var out []deviceRow
	for _, x := range s.Store.Sessions() {
		if s.sessionLeft(&x) <= 0 {
			continue
		}
		name := ""
		if u, err := s.Store.UserByID(x.UserID); err == nil {
			name = u.Name
		}
		out = append(out, deviceRow{x, deviceRef(x.ID), name, browserName(x.UA), x.ID == ses.S.ID})
	}
	return out
}

type signinRow struct {
	store.Signin
	Browser string
}

// securityData fills the Security tab. sub is "codes", "activity" or "account".
func (s *Server) securityData(d map[string]any, ses *Sess, sub string) {
	if sub != "activity" && sub != "account" {
		sub = "codes"
	}
	d["Sub"], d["IdleOpts"], d["Idle"] = sub, idleOpts, strconv.Itoa(int(s.idleLimit().Minutes()))
	if sub == "activity" {
		var rows []signinRow
		l, _ := s.Store.Signins(100)
		for _, x := range l {
			rows = append(rows, signinRow{x, browserName(x.UA)})
		}
		d["Signins"], d["Devices"] = rows, s.devices(ses)
	}
}

// securitySubFor is the sub-tab that shows the answer to an action.
func securitySubFor(action string) string {
	switch action {
	case "signout", "signoutothers":
		return "activity"
	case "password", "backup", "newtotp", "confirmtotp", "second", "pushtest":
		return "account"
	}
	return "codes"
}

// passwordMin is the fewest characters a new password may have. 1 is no limit.
func (s *Server) passwordMin() int {
	n, _ := strconv.Atoi(s.Store.Setting("password_min", "1"))
	return max(n, 1)
}

// saveSessionLimits stores the limits. A longer session or a shorter password is less strict, so it needs a code.
func (s *Server) saveSessionLimits(w http.ResponseWriter, r *http.Request, ses *Sess, show func(int, string, string)) {
	idle, hours := r.FormValue("idle_minutes"), formInt(r, "session_hours", 0)
	pwMin := s.passwordMin()
	if r.Form.Has("password_min") {
		pwMin = formInt(r, "password_min", 0)
	}
	if pwMin < 1 || pwMin > 64 {
		show(400, "", "The shortest password must be between 1 and 64 characters.")
		return
	}
	if !validIdle(idle) {
		show(400, "", "Pick one of the listed idle times.")
		return
	}
	if hours < 1 || hours > 168 {
		show(400, "", "The longest session must be between 1 and 168 hours.")
		return
	}
	n, _ := strconv.Atoi(idle)
	want, was := time.Duration(n)*time.Minute, s.idleLimit()
	weaker := pwMin < s.passwordMin() || time.Duration(hours)*time.Hour > s.sessionTTL() || (was != 0 && (want == 0 || want > was))
	var code int
	var msg string
	if weaker {
		code, msg = s.guardStrict(r, ses, "session-limits")
	} else {
		code, msg = s.guard(r, ses, "session-limits")
	}
	if code != 0 {
		show(code, "", msg)
		return
	}
	s.Store.SetSetting("idle_minutes", idle)
	s.Store.SetSetting("session_hours", strconv.Itoa(hours))
	s.Store.SetSetting("password_min", strconv.Itoa(pwMin))
	s.Store.Audit(s.actor(ses), "session-limits", "idle "+idle+" minutes (0 is never), longest "+strconv.Itoa(hours)+" hours, shortest password "+strconv.Itoa(pwMin))
	redirect(w, r, "/settings/security"+flashParam("settings"))
}

func (s *Server) signOutDevice(w http.ResponseWriter, r *http.Request, ses *Sess, show func(int, string, string)) {
	if code, msg := s.guard(r, ses, "device-signout"); code != 0 {
		show(code, "", msg)
		return
	}
	if r.FormValue("action") == "signoutothers" {
		s.Store.DeleteOtherSessions(ses.S.ID, 0)
		s.Store.Audit(s.actor(ses), "device-signout", "all other devices")
	} else {
		for _, d := range s.devices(ses) {
			if d.Ref == r.FormValue("device") {
				s.Store.DeleteSession(d.ID)
				s.Store.Audit(s.actor(ses), "device-signout", d.User+": "+d.Browser+" at "+d.IP)
			}
		}
	}
	redirect(w, r, "/settings/security?s=activity&m="+flashCode("signedout"))
}

// ---- a new authenticator: the secret waits in memory until a code from it proves it was scanned

func totpPendingKey(ses *Sess) string { return "totp-new:" + ses.S.ID }

func (s *Server) newTOTP(w http.ResponseWriter, r *http.Request, ses *Sess, show func(int, string, string)) {
	if strings.HasPrefix(ses.User.Name, "oidc:") {
		show(400, "", "A single sign-on account has no authenticator here. Its identity provider asks for the second check.")
		return
	}
	if code, msg := s.guardStrict(r, ses, "totp-change"); code != 0 {
		show(code, "", msg)
		return
	}
	raw, b32 := auth.NewTOTPSecret()
	secrets.Zero(raw)
	s.Vault.Put(totpPendingKey(ses), []byte(b32), 10*time.Minute)
	s.renderNewTOTP(w, r, ses, "", 200)
}

func (s *Server) renderNewTOTP(w http.ResponseWriter, r *http.Request, ses *Sess, errMsg string, status int) {
	var b32 string
	if s.Vault.With(totpPendingKey(ses), func(b []byte) error { b32 = string(b); return nil }) != nil {
		s.fail(w, r, ses, 400, "The new authenticator was not confirmed within 10 minutes. The old one still works. Start again from Settings, Security, Account.")
		return
	}
	png, err := auth.QRPNG(auth.ProvisioningURI("Lighthouse", ses.User.Name, b32))
	if err != nil {
		s.fail(w, r, ses, 500, err.Error())
		return
	}
	s.render(w, r, ses, "totp_setup", status, map[string]any{"Title": "Set up a new authenticator", "Secret": groupSecret(b32), "QR": template_dataURI(png), "Error": errMsg, "Replace": true})
}

func (s *Server) confirmTOTP(w http.ResponseWriter, r *http.Request, ses *Sess) {
	var b32 string
	var step int64
	ok, _, err := s.guess("2fa:"+ses.User.Name, "", func() (ok bool) {
		s.Vault.With(totpPendingKey(ses), func(b []byte) error {
			sec, err := auth.DecodeTOTPSecret(string(b))
			if err == nil {
				step, ok = auth.VerifyTOTP(sec, time.Now().Unix(), strings.ReplaceAll(strings.TrimSpace(r.FormValue("newcode")), " ", ""))
				b32 = string(b)
			}
			return err
		})
		return ok
	})
	if err != nil {
		s.renderNewTOTP(w, r, ses, err.Error(), 429)
		return
	}
	if !ok {
		s.renderNewTOTP(w, r, ses, "That code is not right. Check the time on your phone and try the next code.", 400)
		return
	}
	s.secondMu.Lock()
	defer s.secondMu.Unlock()
	u, err := s.Store.UserByID(ses.User.ID) // fresh: a backup code may have been used meanwhile
	if err == nil {
		err = s.Store.SetUserTOTP(u.ID, s.Box.Seal([]byte(b32), totpAAD(u.ID)), true, u.BackupHashes)
	}
	if err != nil {
		s.fail(w, r, ses, 500, "The new authenticator could not be saved, so the old one still works: "+err.Error())
		return
	}
	s.Store.SetUserTOTPStep(u.ID, step)
	s.Vault.Wipe(totpPendingKey(ses))
	s.Store.DeleteOtherSessions(ses.S.ID, u.ID)
	s.Store.Audit(s.actor(ses), "totp-changed", "new authenticator confirmed, other devices signed out")
	redirect(w, r, "/settings/security?s=account&m="+flashCode("settings"))
}
