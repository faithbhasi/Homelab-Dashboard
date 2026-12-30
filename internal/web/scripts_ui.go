package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// Saved scripts. A script is shell text that runs as root over SSH on a system that is already set up for
// patching (it has a pinned host key). Saving, editing or running one needs the signed-in person's password
// and a fresh authenticator code, and a running one needs an SSH login typed for that run. By default that
// login lives in memory only and is wiped as soon as the run has signed in.

func (s *Server) registerScriptRoutes() {
	s.mux.HandleFunc("GET /scripts/new", s.protected(s.scriptPage))
	s.mux.HandleFunc("GET /scripts/{id}", s.protected(s.scriptPage))
	s.mux.HandleFunc("POST /scripts", s.protected(s.scriptSave))
	s.mux.HandleFunc("POST /scripts/{id}/edit", s.protected(s.scriptSave))
	s.mux.HandleFunc("POST /scripts/{id}/delete", s.protected(s.scriptDelete))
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
		if patchable[t.Kind] && t.Kind != "docker" && t.Kind != "homeassistant" {
			if _, _, err := sched.ScriptEndpoint(t); err == nil {
				out = append(out, t)
			}
		}
	}
	return out
}

func (s *Server) scriptRows() (rows []scriptRow) {
	scripts, _ := s.Store.Scripts()
	for _, sc := range scripts {
		runs, _ := s.Store.ScriptRuns(sc.ID, 1)
		rows = append(rows, scriptRow{sc, runs})
	}
	return rows
}

// scriptPage is the form to write or change a script. It opens in a popup.
func (s *Server) scriptPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	sc := &store.Script{}
	if r.PathValue("id") != "" {
		var err error
		if sc, err = s.Store.Script(id); err != nil {
			s.fail(w, r, ses, 404, "No such script.")
			return
		}
	}
	s.renderScript(w, r, ses, sc, "", 200)
}

func (s *Server) renderScript(w http.ResponseWriter, r *http.Request, ses *Sess, sc *store.Script, errMsg string, status int) {
	runs, _ := s.Store.ScriptRuns(sc.ID, 5)
	asks := []string{askScript}
	var runBy []string
	for _, t := range s.scriptTasks(sc.ID) {
		runBy = append(runBy, t.Name)
	}
	if len(runBy) > 0 {
		asks = append(asks, askSchedule)
	}
	s.render(w, r, ses, "script", status, map[string]any{"Title": orStr(sc.Name, "New script"), "S": sc, "Runs": runs, "Flow": r.FormValue("flow") == "1", "Error": errMsg,
		"MaxKB": store.MaxScriptBytes >> 10, "Schedules": len(runBy), "RunBy": runBy, "Code": s.needCode(map[string]any{"User": ses.User.Name}, asks...)})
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
	typed := &store.Script{ID: id, Name: name, Body: body}
	if name == "" || strings.TrimSpace(body) == "" {
		s.renderScript(w, r, ses, typed, "Give the script a name and some commands. Nothing was changed.", 400)
		return
	}
	if len(body) > store.MaxScriptBytes {
		s.renderScript(w, r, ses, typed, "That script is longer than 16 KB.", 400)
		return
	}
	asks := []string{askScript}
	if len(s.scriptTasks(id)) > 0 {
		asks = append(asks, askSchedule) // the new commands would run on that schedule
	}
	if code, msg := s.guard(r, ses, "script-save", asks...); code != 0 {
		s.renderScript(w, r, ses, typed, msg, code)
		return
	}
	newID, err := s.Store.SaveScript(id, name, body)
	if err != nil {
		s.renderScript(w, r, ses, typed, err.Error(), 400)
		return
	}
	s.Store.Audit(s.actor(ses), "script-save", name+" (#"+strconv.FormatInt(newID, 10)+", "+strconv.Itoa(len(body))+" bytes)")
	if r.FormValue("flow") == "1" { // written on the way to running it: go back to the steps with it picked
		redirect(w, r, "/automation/new?what=script&script="+strconv.FormatInt(newID, 10))
		return
	}
	m := "script-saved"
	if len(asks) > 1 {
		m = "script-in-use"
	}
	redirect(w, r, "/automation?view=scripts&m="+flashCode(m))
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
	if !s.confirm(w, r, ses, "script-delete") {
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
