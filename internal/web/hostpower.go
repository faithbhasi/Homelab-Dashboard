package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
)

// hostPower is the reboot and shut down of a whole machine over SSH. The restart switch decides
// whether it asks for the password and a code, and the SSH login is typed for this one action and never kept.
var hostPowerCmds = map[string]struct{ cmd, class, label, done string }{
	"reboot":   {"systemctl reboot", "power_reboot", "Reboot", "is rebooting"},
	"shutdown": {"systemctl poweroff", "power_shutdown", "Shut down", "is shutting down"},
}

// canReboot: Home Assistant and TrueNAS are watched through their own API, so there is no SSH login to restart them with.
func canReboot(kind string) bool { return patchable[kind] && kind != "homeassistant" }

func (s *Server) registerHostPowerRoutes() {
	s.mux.HandleFunc("GET /systems/{id}/power/{action}", s.protected(s.hostPowerPage))
	s.mux.HandleFunc("POST /systems/{id}/power/{action}", s.protected(s.hostPowerRun))
}

func (s *Server) hostPowerRender(w http.ResponseWriter, r *http.Request, ses *Sess, msg string, status int) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	t, err := s.Store.Target(id)
	hp, ok := hostPowerCmds[r.PathValue("action")]
	if err != nil || !ok || !canReboot(t.Kind) {
		s.fail(w, r, ses, 404, "No such system or action.")
		return
	}
	s.render(w, r, ses, "hostpower", status, map[string]any{"Title": hp.label + " " + t.Name, "T": t, "SSHUser": orStr(s.lastUser(t.ID), "root"), "Action": r.PathValue("action"), "Label": hp.label,
		"Error": msg, "SSO": strings.HasPrefix(ses.User.Name, "oidc:"), "Next": localPath(r.FormValue("next"), "/systems")})
}

func (s *Server) hostPowerPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.hostPowerRender(w, r, ses, "", 200)
}

func (s *Server) hostPowerRun(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	hp, ok := hostPowerCmds[r.PathValue("action")]
	t, err := s.Store.Target(id)
	if err != nil || !ok || !canReboot(t.Kind) {
		s.fail(w, r, ses, 404, "No such system or action.")
		return
	}
	s.rememberUser(t.ID, r.FormValue("ssh_user"))
	if code, msg := s.guard(r, ses, hp.class, askPower); code != 0 {
		s.hostPowerRender(w, r, ses, msg, code)
		return
	}
	addr, hk, err := sched.SSHEndpoint(t)
	if err != nil {
		s.hostPowerRender(w, r, ses, err.Error(), 400)
		return
	}
	cred, err := sshCredFromForm(r)
	if err != nil {
		s.hostPowerRender(w, r, ses, err.Error()+" Nothing was changed.", 400)
		return
	}
	defer func() {
		secrets.Zero(cred.Password)
		secrets.Zero(cred.Key)
		secrets.Zero(cred.Passphrase)
	}()
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	ex, err := s.Sched.Dial(ctx, addr, hk, cred)
	failed := func(msg string) {
		s.Store.Audit(s.actor(ses), "host-"+r.PathValue("action")+"-failed", t.Name+": "+msg)
		s.hostPowerRender(w, r, ses, msg, 502)
	}
	if err != nil {
		failed("Could not sign in to " + addr + ": " + sched.Plain(err))
		return
	}
	defer ex.Close()
	// the connection ends when the machine goes down, so an error after the command was sent is expected
	_, cerr := ex.Root(ctx, hp.cmd)
	if cerr != nil && !strings.Contains(strings.ToLower(cerr.Error()), "eof") && !strings.Contains(strings.ToLower(cerr.Error()), "closed") && !strings.Contains(strings.ToLower(cerr.Error()), "reset") {
		failed("The command failed: " + sched.Plain(cerr))
		return
	}
	s.Store.Audit(s.actor(ses), "host-"+r.PathValue("action"), t.Name)
	if s.Store.Setting(restartKey(t.ID), "") == "yes" {
		s.Store.SetSetting(restartKey(t.ID), "") // read again at the next check
	}
	s.Store.SetSetting(bootKey(t.ID), "")
	redirect(w, r, "/systems"+flashParam("host-"+r.PathValue("action")))
}
