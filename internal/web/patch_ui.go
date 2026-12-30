package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// What is left of the older patching pages: the machine-side timer of a hand-off job (cancelling it
// signs in to the machine), and the helpers the update dialog shares. The pages themselves moved into the
// update dialog; their old addresses redirect (see registerPatchRoutes).

// PatchUI holds what the machine-side timer needs.
type PatchUI struct {
	st    *store.Store
	box   *secrets.Box
	vault *secrets.Vault
	rn    *runner.Runner
	// Dial is replaceable in tests.
	Dial func(ctx context.Context, addr string, hk ssh.PublicKey, c patch.Cred) (patch.Executor, error)
}

func NewPatchUI(st *store.Store, box *secrets.Box, v *secrets.Vault, rn *runner.Runner) *PatchUI {
	return &PatchUI{st: st, box: box, vault: v, rn: rn, Dial: patch.DialSSH}
}

// storedPlan is the view of a handed-off patch job that the Automation page draws.
type storedPlan struct {
	Target   string    `json:"target"`
	TargetID int64     `json:"target_id"`
	Addr     string    `json:"addr"`
	JobID    string    `json:"job_id"`
	Mode     string    `json:"mode"`
	Starts   time.Time `json:"starts"`
	Ends     time.Time `json:"ends"` // when the job should be finished, with margin
	Compose  string    `json:"compose,omitempty"`
	Reboot   string    `json:"reboot"`
	Armed    string    `json:"armed_by"`
}

// patchable are the kinds Lighthouse can update: over SSH, and Home Assistant through its API.
var patchable = map[string]bool{"linux": true, "proxmox": true, "docker": true, "homeassistant": true}

func (s *Server) registerPatchRoutes() {
	s.mux.HandleFunc("POST /jobs/{id}/cancel-timer", s.protected(s.timerCancel))
	// the older patching pages: everything they did is in the update dialog now
	s.mux.HandleFunc("GET /patch/{id}", s.protected(func(w http.ResponseWriter, r *http.Request, ses *Sess) {
		redirect(w, r, "/updates/start?sel="+r.PathValue("id"))
	}))
	for _, p := range []string{"POST /patch/{id}", "POST /patch/{id}/enable"} {
		s.mux.HandleFunc(p, s.protected(func(w http.ResponseWriter, r *http.Request, ses *Sess) {
			redirect(w, r, "/updates/start?sel="+r.PathValue("id"))
		}))
	}
	s.mux.HandleFunc("POST /patch/runs/{rid}/cancel", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/jobs/"+r.PathValue("rid")+"/cancel-timer", http.StatusTemporaryRedirect)
	})
}

func hostPort(a string) string {
	if _, _, err := net.SplitHostPort(a); err == nil {
		return a
	}
	return net.JoinHostPort(strings.Trim(a, "[]"), "22")
}

func credFromForm(r *http.Request) (patch.Cred, error) {
	c := patch.Cred{User: strings.TrimSpace(r.FormValue("user"))}
	pw, key, pass := r.FormValue("password"), normalisePEM(r.FormValue("key")), r.FormValue("passphrase")
	switch {
	case pw != "" && key != "":
		return c, fmt.Errorf("enter either a password or a key, not both")
	case pw != "":
		c.Password = []byte(pw)
	case key != "":
		c.Key = []byte(key)
		if pass != "" {
			c.Passphrase = []byte(pass)
		}
	default:
		return c, fmt.Errorf("enter the admin password or key for this job")
	}
	return c, nil
}

func zeroCred(c *patch.Cred) {
	secrets.Zero(c.Password)
	secrets.Zero(c.Key)
	secrets.Zero(c.Passphrase)
}

// withExec opens an SSH session using the held credential, runs f, and always closes the session.
func (s *Server) withExec(ctx context.Context, vkey, addr string, pk ssh.PublicKey, f func(patch.Executor) ([]string, error)) (out []string, err error) {
	err = s.Vault.With(vkey, func(blob []byte) error {
		var c struct {
			U       string
			P, K, F []byte
		}
		if e := json.Unmarshal(blob, &c); e != nil {
			return e
		}
		cred := patch.Cred{User: c.U, Password: c.P, Key: c.K, Passphrase: c.F}
		cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		ex, e := s.Patch.Dial(cctx, hostPort(addr), pk, cred)
		zeroCred(&cred)
		if e != nil {
			return e
		}
		defer ex.Close()
		out, e = f(ex)
		return e
	})
	return out, err
}

// scanErr explains a failed host key scan in plain words.
func scanErr(addr string, err error) string {
	msg := err.Error()
	h := strings.Trim(strings.TrimSuffix(addr, ":22"), "[]")
	if net.ParseIP(h) == nil && !strings.Contains(h, ".") && h != "" {
		msg += " Note: \"" + h + "\" is a bare name. If it is a container name (like a Docker socket proxy), it is not a machine you can SSH into. Use the IP address or hostname of the machine itself."
	}
	return msg
}

func guessAddr(t *store.Target) string {
	if h := strings.TrimSpace(t.Config["host_addr"]); h != "" {
		return h
	}
	a := t.Config["addr"]
	if a == "" {
		a = t.Config["url"]
	}
	if a == "" {
		a = t.Config["host"]
	}
	a = strings.TrimPrefix(strings.TrimPrefix(a, "https://"), "http://")
	if i := strings.IndexAny(a, "/"); i >= 0 {
		a = a[:i]
	}
	if h, _, err := net.SplitHostPort(a); err == nil {
		a = h
	}
	a = strings.Trim(a, "[]")
	// A Docker system's address is its socket proxy, usually a bare container
	// name such as docker-proxy. That is not a machine you can SSH into.
	if t.Kind == "docker" && net.ParseIP(a) == nil && !strings.Contains(a, ".") {
		return ""
	}
	return a
}

func planOf(j *jobs.Job) storedPlan {
	p := storedPlan{Target: j.P("target_name"), TargetID: j.TargetID, Addr: j.P("addr"), JobID: j.P("job_id"), Mode: j.P("mode"),
		Starts: j.When.At, Compose: j.P("compose"), Reboot: j.P("reboot"), Armed: j.Actor}
	if t, err := time.Parse(time.RFC3339, j.P("ends")); err == nil {
		p.Ends = t
	}
	return p
}

// timerCancel removes the timer of a hand-off job from the machine itself. It needs the admin login
// typed again, because it signs in to the machine.
func (s *Server) timerCancel(w http.ResponseWriter, r *http.Request, ses *Sess) {
	rid, _ := strconv.ParseInt(r.PathValue("rid"), 10, 64)
	if rid == 0 {
		rid, _ = strconv.ParseInt(r.PathValue("id"), 10, 64)
	}
	run, err := s.Store.Job(rid)
	if err != nil || run.Kind != jobs.KindOS || run.State.Terminal() {
		s.fail(w, r, ses, 404, "That job is not armed.")
		return
	}
	if run.P("handoff") != "1" { // Lighthouse starts it itself, so there is no timer on the machine
		s.jobCancel(w, r, ses)
		return
	}
	if run.State != jobs.Armed || !time.Now().Before(run.When.At) {
		s.fail(w, r, ses, 409, "The machine has already started this update, so it cannot be cancelled.")
		return
	}
	if code, msg := s.act(r, ses); code != 0 {
		s.fail(w, r, ses, code, msg)
		return
	}
	sp := planOf(run)
	t, err := s.Store.Target(sp.TargetID)
	if err != nil {
		s.fail(w, r, ses, 404, "The system was removed.")
		return
	}
	pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(t.Config["patch_host_key"]))
	cred, cerr := credFromForm(r)
	if err != nil || cerr != nil {
		msg := "Enter the admin credential to cancel."
		if cerr != nil {
			msg = cerr.Error()
		}
		s.fail(w, r, ses, 400, msg)
		return
	}
	vkey := s.vaultKey(ses, t.ID)
	blob, _ := json.Marshal(struct {
		U       string
		P, K, F []byte
	}{cred.User, cred.Password, cred.Key, cred.Passphrase})
	zeroCred(&cred)
	s.Vault.Put(vkey, blob, 2*time.Minute)
	secrets.Zero(blob)
	defer s.Vault.Wipe(vkey)
	job := patch.Job{ID: sp.JobID}
	_, err = s.withExec(r.Context(), vkey, sp.Addr, pk, func(ex patch.Executor) ([]string, error) { return nil, patch.Cancel(r.Context(), ex, job) })
	if err != nil {
		s.fail(w, r, ses, 502, "Could not cancel: "+err.Error())
		return
	}
	if err := s.Sched.Engine.Cancel(run, s.actor(ses), "The timer was removed from the machine."); err != nil {
		s.fail(w, r, ses, 409, err.Error())
		return
	}
	s.Store.Audit(s.actor(ses), "patch-cancelled", sp.Target+" job "+sp.JobID)
	redirect(w, r, "/automation?view=updates&"+strings.TrimPrefix(flashParam("cancelled"), "?"))
}

func (s *Server) vaultKey(ses *Sess, id int64) string { return fmt.Sprintf("job:%s:%d", ses.S.ID, id) }
