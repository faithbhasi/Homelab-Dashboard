package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Saved scripts. A script is shell text that runs as root over SSH on a system that is already set up for
// patching (it has a pinned host key). Saving, editing or running one needs the signed-in person's password
// and a fresh authenticator code, and a running one needs an SSH login typed for that run. By default that
// login lives in memory only and is wiped as soon as the run has signed in.

func (s *Server) registerScriptRoutes() {
	s.mux.HandleFunc("POST /scripts", s.protected(s.scriptSave))
	s.mux.HandleFunc("POST /scripts/{id}/edit", s.protected(s.scriptSave))
	s.mux.HandleFunc("POST /scripts/{id}/delete", s.protected(s.scriptDelete))
	s.mux.HandleFunc("POST /scripts/{id}/run", s.protected(s.scriptRun))
}

type scriptRow struct {
	S    *store.Script
	Runs []*store.ScriptRun
}

// scriptSystems are the systems a script may run on: patching is switched on and a host key is saved.
func (s *Server) scriptSystems() []*store.Target {
	ts, _ := s.Store.Targets()
	var out []*store.Target
	for _, t := range ts {
		if patchable[t.Kind] && t.Kind != "docker" {
			if _, _, err := sched.ScriptEndpoint(t); err == nil {
				out = append(out, t)
			}
		}
	}
	return out
}

func (s *Server) renderScripts(w http.ResponseWriter, r *http.Request, ses *Sess, errMsg string, status int) {
	s.renderAutomation(w, r, ses, errMsg, status)
}

// scriptData is the scripts half of the Automation page.
func (s *Server) scriptData() map[string]any {
	scripts, _ := s.Store.Scripts()
	var rows []scriptRow
	running := false
	for _, sc := range scripts {
		runs, _ := s.Store.ScriptRuns(sc.ID, 5)
		for _, x := range runs {
			if x.State == "running" {
				running = true
			}
		}
		rows = append(rows, scriptRow{sc, runs})
	}
	return map[string]any{"ScriptRows": rows, "ScriptSystems": s.scriptSystems(), "Refresh": running, "MaxKB": store.MaxScriptBytes >> 10}
}

func sshCredFromForm(r *http.Request) (patch.Cred, error) { return sshCredFrom(r, "") }

// sshCredFrom reads an SSH login from the form. suffix lets one form carry several (ssh_user_12, ssh_password_12 ...).
func sshCredFrom(r *http.Request, suffix string) (patch.Cred, error) {
	c := patch.Cred{User: strings.TrimSpace(r.FormValue("ssh_user" + suffix))}
	pw, key, pass := r.FormValue("ssh_password"+suffix), normalisePEM(r.FormValue("ssh_key"+suffix)), r.FormValue("ssh_passphrase"+suffix)
	if !patch.ValidUser(c.User) {
		return c, errString("The SSH user must be a plain login name such as root.")
	}
	switch {
	case pw != "" && key != "":
		return c, errString("Enter either an SSH password or a key, not both.")
	case pw != "":
		c.Password = []byte(pw)
	case key != "":
		c.Key = []byte(key)
		if pass != "" {
			c.Passphrase = []byte(pass)
		}
	default:
		return c, errString("Enter the SSH password or key.")
	}
	return c, nil
}

type errString string

func (e errString) Error() string { return string(e) }

// confirmScripts is guard, answering on the Scripts page.
func (s *Server) confirmScripts(w http.ResponseWriter, r *http.Request, ses *Sess, what string, asks ...string) bool {
	if code, msg := s.guard(r, ses, what, asks...); code != 0 {
		s.renderScripts(w, r, ses, msg, code)
		return false
	}
	return true
}

func (s *Server) scriptSave(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	name := clean(r.FormValue("name"), 60)
	body := strings.ReplaceAll(r.FormValue("body"), "\r\n", "\n")
	if id != 0 {
		if _, err := s.Store.Script(id); err != nil {
			s.fail(w, r, ses, 404, "No such script.")
			return
		}
	}
	if name == "" || strings.TrimSpace(body) == "" {
		s.renderScripts(w, r, ses, "Give the script a name and some commands. Nothing was changed.", 400)
		return
	}
	if len(body) > store.MaxScriptBytes {
		s.renderScripts(w, r, ses, "That script is longer than 16 KB.", 400)
		return
	}
	asks := []string{askScript}
	if len(s.scriptTasks(id)) > 0 {
		asks = append(asks, askSchedule) // the new commands would run on that schedule
	}
	if !s.confirmScripts(w, r, ses, "script-save", asks...) {
		return
	}
	newID, err := s.Store.SaveScript(id, name, body)
	if err != nil {
		s.renderScripts(w, r, ses, err.Error(), 400)
		return
	}
	s.Store.Audit(s.actor(ses), "script-save", name+" (#"+strconv.FormatInt(newID, 10)+", "+strconv.Itoa(len(body))+" bytes)")
	redirect(w, r, "/automation?view=scripts&m="+flashCode("script-saved"))
}

// scriptTasks are the schedules that run a saved script.
func (s *Server) scriptTasks(id int64) []*store.Task {
	var out []*store.Task
	tasks, _ := s.Store.Tasks()
	for _, t := range tasks {
		if t.Kind == "script" && t.Subject == strconv.FormatInt(id, 10) {
			out = append(out, t)
		}
	}
	return out
}

func (s *Server) scriptDelete(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	sc, err := s.Store.Script(id)
	if err != nil {
		s.fail(w, r, ses, 404, "No such script.")
		return
	}
	if !s.confirmScripts(w, r, ses, "script-delete") {
		return
	}
	// its scheduled tasks go with it, so wipe their held logins first
	for _, t := range s.scriptTasks(id) {
		s.Vault.Wipe(sched.VaultKey(t.ID))
	}
	s.Store.DeleteScript(id)
	s.Store.Audit(s.actor(ses), "script-delete", sc.Name)
	redirect(w, r, "/automation?view=scripts&m="+flashCode("script-deleted"))
}

// scriptRun starts a run and returns at once: the run goes on in the background and the page refreshes
// while it is running. The SSH login is used for that one run and wiped.
func (s *Server) scriptRun(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	sc, err := s.Store.Script(id)
	if err != nil {
		s.fail(w, r, ses, 404, "No such script.")
		return
	}
	tid, _ := strconv.ParseInt(r.FormValue("system"), 10, 64)
	tg, terr := s.Store.Target(tid)
	if terr != nil {
		s.renderScripts(w, r, ses, "Choose a system to run it on.", 400)
		return
	}
	if _, _, e := sched.ScriptEndpoint(tg); e != nil {
		s.renderScripts(w, r, ses, e.Error(), 403)
		return
	}
	cred, cerr := sshCredFromForm(r)
	if cerr != nil {
		s.renderScripts(w, r, ses, cerr.Error()+" Nothing was run.", 400)
		return
	}
	if code, msg := s.guard(r, ses, "script-run", askScript); code != 0 {
		zeroCred(&cred)
		s.renderScripts(w, r, ses, msg, code)
		return
	}
	runID, err := s.Store.BeginScriptRun(sc.ID, tg.ID, tg.Name, s.actor(ses))
	if err != nil {
		zeroCred(&cred)
		s.renderScripts(w, r, ses, err.Error(), 500)
		return
	}
	s.Store.Audit(s.actor(ses), "script-run", sc.Name+" on "+tg.Name+" as "+cred.User)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sched.ScriptTimeout+time.Minute)
		defer cancel()
		s.Sched.RunScript(ctx, runID, tg, sc, cred)
	}()
	redirect(w, r, "/automation?view=scripts&m="+flashCode("script-started"))
}
