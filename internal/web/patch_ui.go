package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// PatchUI is the opt-in update feature. Nothing here runs unless a system is switched on for patching,
// and each job needs an admin credential typed for that job only.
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

// storedPlan is what is kept in the runs table for a handed-off job.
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

// Reconcile closes handed-off runs whose time has passed. The target did the work by itself, so the
// dashboard only notes that it is time to look at the result.
func (p *PatchUI) Reconcile() {
	runs, err := p.st.RunsInState("handed-off")
	if err != nil {
		return
	}
	for _, r := range runs {
		var sp storedPlan
		if json.Unmarshal([]byte(r.Plan), &sp) != nil || sp.Ends.IsZero() || time.Now().Before(sp.Ends) {
			continue
		}
		p.st.UpdateRun(r.ID, "done", r.Plan, appendLog(r.Log, "The job's time has passed. The machine ran it on its own. Check the Overview for the result."), true)
	}
}

func appendLog(cur, line string) string {
	var l []string
	json.Unmarshal([]byte(cur), &l)
	l = append(l, time.Now().Format("15:04:05")+" "+line)
	b, _ := json.Marshal(l)
	return string(b)
}

func (s *Server) registerPatchRoutes() {
	s.mux.HandleFunc("GET /patch", s.protected(s.patchHome))
	s.mux.HandleFunc("POST /patch/{id}/enable", s.protected(s.patchEnable))
	s.mux.HandleFunc("GET /patch/{id}", s.protected(s.patchJobForm))
	s.mux.HandleFunc("POST /patch/{id}", s.protected(s.patchJobPost))
	s.mux.HandleFunc("POST /patch/runs/{rid}/cancel", s.protected(s.patchCancel))
}

var patchable = map[string]bool{"linux": true, "proxmox": true, "docker": true}

func (s *Server) patchHome(w http.ResponseWriter, r *http.Request, ses *Sess) {
	d := s.patchData(nil)
	d["Title"], d["Flash"] = "Patching", flashFrom(r)
	s.render(w, r, ses, "patch", 200, d)
}

// patchData is the per-system patching switches and recent jobs, shown on the Overview.
func (s *Server) patchData(skip map[int64]bool) map[string]any {
	ts, _ := s.Store.Targets()
	type row struct {
		T       *store.Target
		Spec    Spec
		Support bool
	}
	var rows []row
	for _, t := range ts {
		if skip[t.ID] {
			continue
		}
		rows = append(rows, row{t, specs[t.Kind], patchable[t.Kind]})
	}
	runs, _ := s.Store.Runs(15)
	type runRow struct {
		R    *store.Run
		P    storedPlan
		Logs []string
		Live bool
	}
	var rr []runRow
	for _, x := range runs {
		var sp storedPlan
		json.Unmarshal([]byte(x.Plan), &sp)
		var logs []string
		json.Unmarshal([]byte(x.Log), &logs)
		rr = append(rr, runRow{x, sp, logs, x.State == "handed-off"})
	}
	return map[string]any{"Rows": rows, "Runs": rr}
}

func (s *Server) patchEnable(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	t, err := s.Store.Target(id)
	if err != nil || !patchable[t.Kind] {
		s.fail(w, r, ses, 404, "That system cannot be patched from here.")
		return
	}
	on := r.FormValue("on") == "1"
	s.Store.SetPatchEnabled(id, on)
	s.Store.Audit(s.actor(ses), "patching-"+map[bool]string{true: "enabled", false: "disabled"}[on], t.Name)
	redirect(w, r, "/#patching")
}

type jobForm struct {
	T        *store.Target
	Addr     string
	HostKey  string
	User     string
	Delay    string // minutes
	Reboot   string
	Compose  string
	Gap      string // minutes
	Mode     patch.Mode
	Held     bool // credential is in memory, waiting for confirmation
	Preview  string
	Warnings []string
	Fires    time.Time
	Banner   string
	Error    string
	MaxHours int
	HostFpr  string
	JobID    string
}

func (s *Server) vaultKey(ses *Sess, id int64) string { return fmt.Sprintf("job:%s:%d", ses.S.ID, id) }

func guessAddr(t *store.Target) string {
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

// scanErr explains a failed host key scan in plain words.
func scanErr(addr string, err error) string {
	msg := err.Error()
	h := strings.Trim(strings.TrimSuffix(addr, ":22"), "[]")
	if net.ParseIP(h) == nil && !strings.Contains(h, ".") && h != "" {
		msg += " Note: \"" + h + "\" is a bare name. If it is a container name (like a Docker socket proxy), it is not a machine you can SSH into. Use the IP address or hostname of the machine itself."
	}
	return msg
}

func (s *Server) loadJobTarget(w http.ResponseWriter, r *http.Request, ses *Sess) *store.Target {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	t, err := s.Store.Target(id)
	if err != nil || !patchable[t.Kind] {
		s.fail(w, r, ses, 404, "No such system.")
		return nil
	}
	if !t.PatchEnabled {
		s.fail(w, r, ses, 403, "Patching is switched off for this system. Switch it on from the Patching page first.")
		return nil
	}
	return t
}

func (s *Server) jobDefaults(t *store.Target) jobForm {
	f := jobForm{T: t, Addr: t.Config["patch_addr"], HostKey: t.Config["patch_host_key"], User: t.Config["patch_user"], Delay: "30", Reboot: "if-needed", Gap: "30"}
	if f.Addr == "" {
		f.Addr = guessAddr(t)
	}
	if f.User == "" {
		f.User = "root"
	}
	f.Mode = patch.Debian
	if t.Kind == "proxmox" {
		f.Mode = patch.Proxmox
	}
	f.MaxHours, _ = strconv.Atoi(s.Store.Setting("arm_hours", "24"))
	return f
}

func (s *Server) renderJob(w http.ResponseWriter, r *http.Request, ses *Sess, f jobForm, status int) {
	if f.HostKey != "" && f.HostFpr == "" {
		if pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(f.HostKey)); err == nil {
			f.HostFpr = ssh.FingerprintSHA256(pk)
		}
	}
	s.render(w, r, ses, "patch_job", status, map[string]any{"Title": "Arm an update for " + f.T.Name, "F": f})
}

func (s *Server) patchJobForm(w http.ResponseWriter, r *http.Request, ses *Sess) {
	t := s.loadJobTarget(w, r, ses)
	if t == nil {
		return
	}
	s.renderJob(w, r, ses, s.jobDefaults(t), 200)
}

func hostPort(a string) string {
	if _, _, err := net.SplitHostPort(a); err == nil {
		return a
	}
	return net.JoinHostPort(strings.Trim(a, "[]"), "22")
}

func (s *Server) patchJobPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	t := s.loadJobTarget(w, r, ses)
	if t == nil {
		return
	}
	f := s.jobDefaults(t)
	f.Addr = strings.TrimSpace(r.FormValue("addr"))
	f.HostKey = strings.TrimSpace(r.FormValue("host_key"))
	if ka := r.FormValue("key_addr"); f.HostKey != "" && ka != "" && ka != f.Addr {
		f.HostKey, f.HostFpr = "", "" // the pinned key belongs to another address
	}
	f.User = strings.TrimSpace(r.FormValue("user"))
	f.JobID = strings.TrimSpace(r.FormValue("job_id"))
	f.Delay, f.Reboot, f.Compose, f.Gap = r.FormValue("delay"), r.FormValue("reboot"), strings.TrimSpace(r.FormValue("compose")), r.FormValue("gap")
	bad := func(msg string) { f.Error = msg; s.renderJob(w, r, ses, f, 400) }
	vkey := s.vaultKey(ses, t.ID)

	switch r.FormValue("action") {
	case "scan":
		s.scanForJob(w, r, ses, &f, "")
		return
	case "forget":
		s.Vault.Wipe(vkey)
		f.Banner = "The admin credential was wiped from memory. Nothing was armed."
		s.renderJob(w, r, ses, f, 200)
		return
	}

	job, d, err := buildJob(&f, s.maxArm())
	if err != nil {
		bad(err.Error())
		return
	}
	pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(f.HostKey))
	if err != nil {
		if r.FormValue("action") == "preview" {
			// No key pinned yet: read it now and let the person confirm it.
			s.scanForJob(w, r, ses, &f, " Check it, retype the credential, then press Connect and preview again to trust it.")
			return
		}
		bad("Scan the host key first, so the dashboard only ever talks to that exact machine.")
		return
	}
	_ = d

	switch r.FormValue("action") {
	case "preview":
		cred, err := credFromForm(r)
		if err != nil {
			bad(err.Error())
			return
		}
		blob, _ := json.Marshal(struct {
			U       string
			P, K, F []byte
		}{cred.User, cred.Password, cred.Key, cred.Passphrase})
		zeroCred(&cred)
		s.Vault.Put(vkey, blob, 10*time.Minute)
		secrets.Zero(blob)
		warns, err := s.withExec(r.Context(), vkey, f.Addr, pk, func(ex patch.Executor) ([]string, error) { return patch.Preflight(r.Context(), ex, job) })
		if err != nil {
			s.Vault.Wipe(vkey) // a credential that did not work is not kept
			s.Store.Audit(s.actor(ses), "patch-preview-failed", t.Name+": "+err.Error())
			bad("Could not prepare: " + err.Error())
			return
		}
		f.Held, f.Warnings, f.Preview, f.Fires = true, warns, job.Script(), time.Now().Add(job.Delay)
		if job.Mode == patch.Proxmox && job.Reboot != patch.RebootNever {
			f.Preview += "\n---- second timer, " + job.RebootGap.String() + " later ----\n" + job.RebootScript()
		}
		f.Banner = "Connected. Nothing is armed yet. Read the script below, then arm it."
		s.renderJob(w, r, ses, f, 200)
	case "arm":
		_, err := s.withExec(r.Context(), vkey, f.Addr, pk, func(ex patch.Executor) ([]string, error) { return nil, patch.Arm(r.Context(), ex, job) })
		s.Vault.Wipe(vkey) // gone whatever happened
		if err != nil {
			s.Store.Audit(s.actor(ses), "patch-arm-failed", t.Name+": "+err.Error())
			bad(err.Error())
			return
		}
		cfg := map[string]string{}
		for k, v := range t.Config {
			cfg[k] = v
		}
		cfg["patch_addr"], cfg["patch_host_key"], cfg["patch_user"] = f.Addr, f.HostKey, f.User
		s.Store.UpdateTarget(t.ID, t.Name, cfg)
		starts := time.Now().Add(job.Delay)
		ends := starts.Add(45 * time.Minute)
		if job.Mode == patch.Proxmox {
			ends = starts.Add(job.RebootGap + 20*time.Minute)
		}
		plan, _ := json.Marshal(storedPlan{Target: t.Name, TargetID: t.ID, Addr: f.Addr, JobID: job.ID, Mode: string(job.Mode), Starts: starts, Ends: ends, Compose: job.Compose, Reboot: string(job.Reboot), Armed: s.actor(ses)})
		rid, _ := s.Store.CreateRun("manual", "handed-off", string(plan))
		s.Store.UpdateRun(rid, "handed-off", string(plan), appendLog("", "Armed on "+f.Addr+". Starts at "+starts.Format("15:04")+". The machine runs it by itself."), false)
		s.Store.Audit(s.actor(ses), "patch-armed", fmt.Sprintf("%s job %s starts %s", t.Name, job.ID, starts.Format(time.RFC3339)))
		redirect(w, r, "/"+flashParam("armed")+"#patching")
	default:
		redirect(w, r, "/#patching")
	}
}

func (s *Server) scanForJob(w http.ResponseWriter, r *http.Request, ses *Sess, f *jobForm, then string) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	pk, err := checks.ScanHostKey(ctx, hostPort(f.Addr))
	if err != nil {
		f.Error = scanErr(f.Addr, err)
		s.renderJob(w, r, ses, *f, 400)
		return
	}
	line, fpr := checks.HostKeyLine(pk)
	f.HostKey, f.HostFpr = line, fpr
	f.Banner = "Found host key " + fpr + ". Compare it with the fingerprint on the machine (ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub) before you go on." + then
	s.renderJob(w, r, ses, *f, 200)
}

func (s *Server) maxArm() time.Duration {
	h, _ := strconv.Atoi(s.Store.Setting("arm_hours", "24"))
	if h < 1 {
		h = 24
	}
	return time.Duration(h) * time.Hour
}

var jobIDRe = regexp.MustCompile(`^[0-9a-f]{8}$`)

func buildJob(f *jobForm, maxArm time.Duration) (patch.Job, time.Duration, error) {
	id := f.JobID
	if !jobIDRe.MatchString(id) { // the preview and the armed job must be the same job
		b := make([]byte, 4)
		rand.Read(b)
		id = hex.EncodeToString(b)
	}
	f.JobID = id
	mins, err := strconv.Atoi(f.Delay)
	if err != nil {
		return patch.Job{}, 0, fmt.Errorf("start in how many minutes? Enter a whole number")
	}
	gap, _ := strconv.Atoi(f.Gap)
	j := patch.Job{ID: id, Mode: f.Mode, Delay: time.Duration(mins) * time.Minute, Compose: f.Compose,
		Reboot: patch.Reboot(f.Reboot), RebootGap: time.Duration(gap) * time.Minute}
	if !patch.ValidUser(f.User) {
		return j, 0, fmt.Errorf("the SSH user must be a plain login name such as root")
	}
	if _, _, err := net.SplitHostPort(hostPort(f.Addr)); err != nil || strings.ContainsAny(f.Addr, " \t/'\"") {
		return j, 0, fmt.Errorf("that address is not valid")
	}
	return j, j.Delay, j.Validate(maxArm)
}

func credFromForm(r *http.Request) (patch.Cred, error) {
	c := patch.Cred{User: strings.TrimSpace(r.FormValue("user"))}
	pw, key, pass := r.FormValue("password"), normalisePEM(r.FormValue("key")), r.FormValue("passphrase")
	switch {
	case pw != "" && key != "":
		return c, fmt.Errorf("enter either a password or a key, not both")
	case pw != "":
		if err := auth.CheckLength(pw); err != nil {
			return c, fmt.Errorf("admin password: %w", err)
		}
		c.Password = []byte(pw)
	case key != "":
		c.Key = []byte(key)
		if pass != "" {
			if err := auth.CheckLength(pass); err != nil {
				return c, fmt.Errorf("key passphrase: %w", err)
			}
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

// patchCancel stops an armed job. It needs the admin credential again.
func (s *Server) patchCancel(w http.ResponseWriter, r *http.Request, ses *Sess) {
	rid, _ := strconv.ParseInt(r.PathValue("rid"), 10, 64)
	run, err := s.Store.Run(rid)
	if err != nil || run.State != "handed-off" {
		s.fail(w, r, ses, 404, "That job is not armed.")
		return
	}
	var sp storedPlan
	json.Unmarshal([]byte(run.Plan), &sp)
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
	s.Store.UpdateRun(rid, "aborted", run.Plan, appendLog(run.Log, "Cancelled by "+s.actor(ses)+"."), true)
	s.Store.Audit(s.actor(ses), "patch-cancelled", sp.Target+" job "+sp.JobID)
	redirect(w, r, "/"+flashParam("cancelled")+"#patching")
}
