package web

import (
	"net/http"
	"strings"

	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// The switches of Settings > Security: which actions ask for the password and an authenticator code.
const (
	askSignIn    = "signin"
	askUpdate    = "update"
	askArm       = "arm"
	askSchedule  = "schedule"
	askScript    = "script"
	askSaveLogin = "savelogin"
	askPower     = "power"
)

// settingSecNotice is "1" while people who upgraded have not seen the note about the Security tab.
const settingSecNotice = "security_notice"

type secAction struct {
	Key, Label string
	Default    bool
}

var secActions = []secAction{
	{askSignIn, "Signing in", true},
	{askUpdate, "Updating now", false},
	{askArm, "Arming an update", false},
	{askSchedule, "Creating or changing a schedule", false},
	{askScript, "Running a script", false},
	{askSaveLogin, "Saving a login", false},
	{askPower, "Restarting, stopping or shutting down", true},
}

func askKey(action string) string { return "ask_code:" + action }

// asks is true when the switch of this action is on. An action nobody knows always asks.
func (s *Server) asks(action string) bool {
	def := "1"
	for _, a := range secActions {
		if a.Key == action && !a.Default {
			def = "0"
		}
	}
	return s.Store.Setting(askKey(action), def) != "0"
}

func (s *Server) asksAny(actions ...string) bool {
	for _, a := range actions {
		if s.asks(a) {
			return true
		}
	}
	return false
}

// guard is the one check in front of every action. The rate limit always applies; the password and a code
// are asked for when the switch of any of the named actions is on. Naming none means the action never asks.
// It returns status 0 when the action may go on.
func (s *Server) guard(r *http.Request, ses *Sess, what string, actions ...string) (int, string) {
	if code, msg := s.act(r, ses); code != 0 {
		return code, msg
	}
	if s.asksAny(actions...) {
		return s.stepUp(r, ses, what)
	}
	return 0, ""
}

// guardStrict is guard for what has no switch: making anything less strict, and the account itself.
func (s *Server) guardStrict(r *http.Request, ses *Sess, what string) (int, string) {
	if code, msg := s.act(r, ses); code != 0 {
		return code, msg
	}
	return s.stepUp(r, ses, what)
}

// powerAsk adds the restart switch when the action cuts or restarts something.
func powerAsk(action string, more ...string) []string {
	switch action {
	case "restart", "stop", "shutdown", "reboot":
		more = append(more, askPower)
	}
	return more
}

// codeAsk is what the shared "code" template draws: the password and code fields, or nothing.
type codeAsk struct {
	Show, SSO, Req bool
}

// needCode is used in templates: {{template "code" (needCode $ "schedule" "power")}}.
func (s *Server) needCode(data map[string]any, actions ...string) codeAsk {
	user, _ := data["User"].(string)
	return codeAsk{Show: s.asksAny(actions...), SSO: strings.HasPrefix(user, "oidc:"), Req: true}
}

// maybeCode is needCode for a form where only one of the choices asks, so the fields cannot be required.
func (s *Server) maybeCode(data map[string]any, actions ...string) codeAsk {
	c := s.needCode(data, actions...)
	c.Req = false
	return c
}

// alwaysCode is needCode for the actions that have no switch.
func (s *Server) alwaysCode(data map[string]any) codeAsk {
	c := s.needCode(data)
	c.Show = true
	return c
}

// taskCode is what the buttons of one scheduled task ask for.
func (s *Server) taskCode(data map[string]any, t *store.Task, actions ...string) codeAsk {
	return s.maybeCode(data, taskAsks(t, actions...)...)
}

// saveCodes stores the switches. Turning any of them off needs the password and a code; turning off the
// sign-in code also needs the risk accepted.
func (s *Server) saveCodes(w http.ResponseWriter, r *http.Request, ses *Sess, show func(int, string, string)) {
	var on, off []string
	want := map[string]string{}
	for _, a := range secActions {
		v := r.FormValue("ask_"+a.Key) == "1"
		want[a.Key] = map[bool]string{true: "1", false: "0"}[v]
		switch was := s.asks(a.Key); {
		case v && !was:
			on = append(on, a.Key)
		case !v && was:
			off = append(off, a.Key)
		}
	}
	if len(on)+len(off) == 0 {
		redirect(w, r, "/settings/security"+flashParam("settings"))
		return
	}
	if s.asks(askSignIn) && want[askSignIn] == "0" && r.FormValue("risk") != "1" {
		show(400, "", "Anyone who learns your password can sign in and run updates. Tick \"I accept the risk\" to turn the sign-in code off. Nothing was changed.")
		return
	}
	check := s.guard
	if len(off) > 0 {
		check = func(r *http.Request, ses *Sess, what string, _ ...string) (int, string) {
			return s.guardStrict(r, ses, what)
		}
	}
	if code, msg := check(r, ses, "security-switches"); code != 0 {
		show(code, "", msg)
		return
	}
	for k, v := range want {
		if err := s.Store.SetSetting(askKey(k), v); err != nil {
			show(500, "", "The switches could not be saved: "+err.Error())
			return
		}
	}
	s.Store.Audit(s.actor(ses), "security-switches", "turned on: "+orNone(on)+"; turned off: "+orNone(off))
	redirect(w, r, "/settings/security"+flashParam("settings"))
}

func orNone(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	return strings.Join(l, ", ")
}
