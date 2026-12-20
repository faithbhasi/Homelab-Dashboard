package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
	"github.com/faithbhasi/homelab-dashboard/internal/updater"
)

// Update mode per system and update policy per container. Every change is shown first, with exactly
// what it allows, and saved only after a second press. Switching a system to Armed or Scheduled, or a
// container to Auto, lets Lighthouse act without being asked, so those need the password and a fresh
// authenticator code. Going the other way never does.

type confirmPage struct {
	Title, Action, Next string
	Lines               []string
	Targets             []string
	Hidden              [][2]string
	StepUp              bool
	Warning             string
	Button              string
}

func (s *Server) renderConfirm(w http.ResponseWriter, r *http.Request, ses *Sess, c confirmPage, errMsg string, status int) {
	s.render(w, r, ses, "confirm", status, map[string]any{"Title": c.Title, "C": c, "Error": errMsg, "SSO": strings.HasPrefix(ses.User.Name, "oidc:")})
}

func hiddenSel(r *http.Request) [][2]string {
	var h [][2]string
	for _, v := range r.Form["sel"] {
		h = append(h, [2]string{"sel", v})
	}
	return h
}

// ---- mode

func (s *Server) modeChange(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	t, err := s.Store.Target(id)
	if err != nil {
		s.fail(w, r, ses, 404, "No such system.")
		return
	}
	s.changeModes(w, r, ses, []*store.Target{t}, jobs.Trust(r.FormValue("mode")), "/systems/"+itoa(id)+"/mode", nil)
}

// changeModes shows what a mode allows, then saves it for every system in ts.
func (s *Server) changeModes(w http.ResponseWriter, r *http.Request, ses *Sess, ts []*store.Target, to jobs.Trust, action string, hidden [][2]string) {
	next := localPath(r.FormValue("next"), "/systems")
	if !to.Valid() {
		s.fail(w, r, ses, 400, "That is not a mode Lighthouse knows. The modes are Notify only, Manual, Armed and Scheduled.")
		return
	}
	var change []*store.Target
	var names []string
	for _, t := range ts {
		if t.Mode() != to {
			change = append(change, t)
			names = append(names, t.Name+" ("+t.Mode().Label()+" to "+to.Label()+")")
		}
	}
	if len(change) == 0 {
		redirect(w, r, next)
		return
	}
	c := confirmPage{Title: "Switch to " + to.Label() + "?", Action: action, Next: next, Lines: to.Allows(), Targets: names, StepUp: to.NeedsStepUp(), Button: "Switch to " + to.Label(),
		Hidden: append([][2]string{{"mode", string(to)}}, hidden...)}
	for _, t := range change {
		if to.AtLeast(jobs.TrustArmed) && s.storedUser(t.ID) == "" {
			c.Warning = "No SSH login is stored yet for " + t.Name + ". Store one on its update settings, otherwise its updates cannot run in this mode."
		}
	}
	if r.FormValue("confirm") != "1" {
		s.renderConfirm(w, r, ses, c, "", 200)
		return
	}
	var code int
	var msg string
	if to.NeedsStepUp() {
		code, msg = s.stepUp(r, ses, "mode-"+string(to))
	} else {
		code, msg = s.act(r, ses)
	}
	if code != 0 {
		s.renderConfirm(w, r, ses, c, msg, code)
		return
	}
	for _, t := range change {
		from := t.Mode()
		if err := s.Store.SetMode(t.ID, to); err != nil {
			s.fail(w, r, ses, 500, err.Error())
			return
		}
		s.stepDown(t, from, to)
		s.Store.Audit(s.actor(ses), "mode-change", fmt.Sprintf("%s: %s to %s", t.Name, from.Label(), to.Label()))
		s.syncWindow(r, t, s.actor(ses))
	}
	redirect(w, r, next+flashSep(next)+"m=mode-saved")
}

func flashSep(p string) string {
	if strings.Contains(p, "?") {
		return "&"
	}
	return "?"
}

// stepDown takes back what a higher mode allowed. Leaving Armed erases the stored login; leaving
// Scheduled pauses the system's recurring update jobs.
func (s *Server) stepDown(t *store.Target, from, to jobs.Trust) {
	if from.AtLeast(jobs.TrustArmed) && !to.AtLeast(jobs.TrustArmed) {
		s.Store.SetCred(sched.SSHCredKey(t.ID), "")
	}
	if from.AtLeast(jobs.TrustScheduled) && !to.AtLeast(jobs.TrustScheduled) {
		js, _ := s.Store.JobsByKind(jobs.KindOS, jobs.KindContainer)
		for _, j := range js {
			if j.TargetID == t.ID && j.When.Recurring() && !j.Paused {
				j.Paused, j.Next = true, time.Time{}
				s.Store.SaveJob(j)
				s.Store.AddLog(j.ID, "info", "Paused because the system left Scheduled mode.")
			}
		}
	}
}

// ---- container policy

type policyItem struct {
	TID  int64
	Name string
}

func (s *Server) policyChange(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if _, err := s.Store.Target(id); err != nil {
		s.fail(w, r, ses, 404, "No such system.")
		return
	}
	it, ok := parseSel(strconv.FormatInt(id, 10) + ":" + strings.TrimSpace(r.FormValue("item")))
	if !ok || it.Kind != "container" {
		s.fail(w, r, ses, 400, "Pick a container.")
		return
	}
	s.changePolicies(w, r, ses, []policyItem{{id, it.Name}}, r.FormValue("policy"), "/systems/"+itoa(id)+"/policy", [][2]string{{"item", "c:" + it.Name}})
}

func (s *Server) changePolicies(w http.ResponseWriter, r *http.Request, ses *Sess, items []policyItem, policy, action string, hidden [][2]string) {
	next := localPath(r.FormValue("next"), "/systems")
	p := jobs.Policy(policy)
	if policy != "default" && !p.Valid() {
		s.fail(w, r, ses, 400, "That is not a container policy. The policies are Auto, Manual and Never.")
		return
	}
	names := s.targetNames()
	var list []string
	for _, it := range items {
		list = append(list, it.Name+" on "+names[it.TID])
	}
	lines := []string{"Back to the default: Never for databases and DNS servers, Manual for everything else."}
	title := "Use the default policy?"
	if policy != "default" {
		lines, title = []string{p.Allows()}, "Set the policy to "+strings.Title(policy)+"?"
	}
	c := confirmPage{Title: title, Action: action, Next: next, Lines: lines, Targets: list, StepUp: p == jobs.PolicyAuto, Button: "Save",
		Hidden: append([][2]string{{"policy", policy}}, hidden...)}
	if r.FormValue("confirm") != "1" {
		s.renderConfirm(w, r, ses, c, "", 200)
		return
	}
	var code int
	var msg string
	if p == jobs.PolicyAuto {
		code, msg = s.stepUp(r, ses, "policy-auto")
	} else {
		code, msg = s.act(r, ses)
	}
	if code != 0 {
		s.renderConfirm(w, r, ses, c, msg, code)
		return
	}
	for _, it := range items {
		set := p
		if policy == "default" {
			set = ""
		}
		s.Store.SetContainerPolicy(it.TID, it.Name, set)
		s.Store.Audit(s.actor(ses), "policy-change", fmt.Sprintf("%s on %s: %s", it.Name, names[it.TID], policy))
		if t, err := s.Store.Target(it.TID); err == nil {
			s.syncWindow(r, t, s.actor(ses))
		}
	}
	redirect(w, r, next+flashSep(next)+"m=policy-saved")
}

// ---- Apply to selected

func (s *Server) applySelected(w http.ResponseWriter, r *http.Request, ses *Sess) {
	sel := s.selections(r)
	if len(sel) == 0 {
		redirect(w, r, localPath(r.FormValue("next"), "/systems"))
		return
	}
	switch r.FormValue("op") {
	case "update":
		s.startPreview(w, r, ses, sel, true)
	case "mode":
		var ts []*store.Target
		seen := map[int64]bool{}
		for _, it := range sel {
			if t, err := s.Store.Target(it.TID); err == nil && !seen[t.ID] {
				seen[t.ID] = true
				ts = append(ts, t)
			}
		}
		s.changeModes(w, r, ses, ts, jobs.Trust(r.FormValue("mode")), "/systems/apply", append([][2]string{{"op", "mode"}}, hiddenSel(r)...))
	case "policy":
		var items []policyItem
		for _, it := range sel {
			if it.Kind == "container" {
				items = append(items, policyItem{it.TID, it.Name})
			}
		}
		if len(items) == 0 {
			s.fail(w, r, ses, 400, "A container policy applies to containers. Select at least one container.")
			return
		}
		s.changePolicies(w, r, ses, items, r.FormValue("policy"), "/systems/apply", append([][2]string{{"op", "policy"}}, hiddenSel(r)...))
	default:
		s.fail(w, r, ses, 400, "Choose what to apply: Update now, Set mode or Set container policy.")
	}
}

// ---- update settings of one system

type modeOption struct {
	Value, Label string
	Allows       []string
	Current      bool
}

type updCtr struct {
	Name, Image, State, Class, Policy string
	Explicit                          bool
	Manual                            string
	Pending                           bool
}

func (s *Server) updateSettings(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	t, err := s.Store.Target(id)
	if err != nil {
		s.fail(w, r, ses, 404, "No such system.")
		return
	}
	s.renderUpdateSettings(w, r, ses, t, "", 200, nil)
}

func (s *Server) renderUpdateSettings(w http.ResponseWriter, r *http.Request, ses *Sess, t *store.Target, errMsg string, status int, over map[string]string) {
	var opts []modeOption
	for _, m := range []jobs.Trust{jobs.TrustNotify, jobs.TrustManual, jobs.TrustArmed, jobs.TrustScheduled} {
		opts = append(opts, modeOption{Value: string(m), Label: m.Label(), Allows: m.Allows(), Current: t.Mode() == m})
	}
	acc := map[string]string{"addr": t.Config["patch_addr"], "user": t.Config["patch_user"], "host_key": t.Config["patch_host_key"], "pve_guest": t.Config["pve_guest"], "helper": t.Config["helper"]}
	for k, v := range over {
		acc[k] = v
	}
	if acc["user"] == "" {
		acc["user"] = "lighthouse"
	}
	fpr := ""
	if acc["host_key"] != "" {
		if pk, _, _, _, err := parseAuthorizedKey(acc["host_key"]); err == nil {
			fpr = checksFingerprint(pk)
		}
	}
	var ctrs []updCtr
	var cerr string
	if t.Kind == "docker" {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		items, err := checks.DockerContainers(ctx, s.Sched.DockerClient(), t.Config["url"])
		cancel()
		if err != nil {
			cerr = err.Error()
		}
		rs, _ := s.Store.Results()
		pend := pendingContainers(rs[t.ID])
		for _, c := range items {
			row := updCtr{Name: c.Name, Image: c.Image, State: c.State, Class: string(jobs.Classify(c.Image, c.Name)), Policy: string(s.Store.ContainerPolicy(t.ID, c.Name, c.Image)),
				Explicit: s.Store.ExplicitPolicy(t.ID, c.Name), Pending: pend[c.Name]}
			switch {
			case checks.IsSelf(c):
				row.Manual = "this is Lighthouse itself"
			case checks.IsProxy(c):
				row.Manual = "this is the Docker socket proxy"
			default:
				if _, err := updater.ParseCompose(c.Labels); err != nil {
					row.Manual = err.Error()
				}
			}
			ctrs = append(ctrs, row)
		}
	}
	user := acc["user"]
	data := map[string]any{"Title": "Updates for " + t.Name, "T": t, "Info": s.updateInfo(t), "Modes": opts, "Acc": acc, "Fpr": fpr, "Stored": s.storedUser(t.ID),
		"Ctrs": ctrs, "CtrErr": cerr, "Error": errMsg, "Flash": flashFrom(r), "SSO": strings.HasPrefix(ses.User.Name, "oidc:"),
		"Sudoers": updater.Sudoers(user), "AuthKey": updater.AuthorizedKeyExample(user), "Helper": updater.HelperScript(), "IsDocker": t.Kind == "docker",
		"MFA": s.Store.Setting(SettingMFAUpdateNow, "0") == "1"}
	win := sched.WindowOf(t)
	data["SnapToken"] = false
	if g := s.Sched.GuestOf(t); g != nil {
		data["SnapToken"] = s.Store.Cred(sched.SnapshotCredKey(g.Proxmox.ID)) != ""
	}
	data["Win"], data["Days"] = win, dayBoxes(win.Days)
	data["WinAt"] = ""
	if win.Once {
		data["WinAt"] = win.At.Format("2006-01-02T15:04")
	}
	data["Guest"] = s.Sched.GuestOf(t) != nil
	s.render(w, r, ses, "system_updates", status, data)
}

// accessSave pins the machine Lighthouse connects to: its address and its SSH host key.
func (s *Server) accessSave(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	t, err := s.Store.Target(id)
	if err != nil {
		s.fail(w, r, ses, 404, "No such system.")
		return
	}
	if code, msg := s.act(r, ses); code != 0 {
		s.renderUpdateSettings(w, r, ses, t, msg, code, nil)
		return
	}
	addr, user, key := strings.TrimSpace(r.FormValue("addr")), strings.TrimSpace(r.FormValue("user")), strings.TrimSpace(r.FormValue("host_key"))
	over := map[string]string{"addr": addr, "user": user, "host_key": key, "helper": r.FormValue("helper")}
	if !patch.ValidUser(user) {
		s.renderUpdateSettings(w, r, ses, t, "The SSH user must be a plain login name such as lighthouse.", 400, over)
		return
	}
	if strings.ContainsAny(addr, " \t/'\"") || addr == "" {
		s.renderUpdateSettings(w, r, ses, t, "Enter the IP address or host name of the machine itself, for example 192.168.1.20.", 400, over)
		return
	}
	if r.FormValue("action") == "scan" {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		pk, err := checks.ScanHostKey(ctx, hostPort(addr))
		if err != nil {
			s.renderUpdateSettings(w, r, ses, t, scanErr(addr, err), 400, over)
			return
		}
		over["host_key"], _ = checks.HostKeyLine(pk)
		s.renderUpdateSettings(w, r, ses, t, "", 200, over)
		return
	}
	if _, _, _, _, err := parseAuthorizedKey(key); err != nil {
		s.renderUpdateSettings(w, r, ses, t, "Scan the host key first, so Lighthouse only ever talks to that exact machine.", 400, over)
		return
	}
	cfg := map[string]string{}
	for k, v := range t.Config {
		cfg[k] = v
	}
	cfg["patch_addr"], cfg["patch_user"], cfg["patch_host_key"] = addr, user, key
	if r.FormValue("helper") == "1" {
		cfg["helper"] = "1"
	} else {
		delete(cfg, "helper")
	}
	if g := strings.TrimSpace(r.FormValue("pve_guest")); g != "" {
		cfg["pve_guest"] = g
	} else {
		delete(cfg, "pve_guest")
	}
	if err := s.Store.UpdateTarget(t.ID, t.Name, cfg); err != nil {
		s.renderUpdateSettings(w, r, ses, t, err.Error(), 500, over)
		return
	}
	s.Store.Audit(s.actor(ses), "access-saved", t.Name+": "+user+"@"+addr+" host key pinned")
	redirect(w, r, "/systems/"+itoa(t.ID)+"/updates"+flashParam("access-saved"))
}

// loginStore keeps (or erases) the encrypted SSH login of a system in Armed or Scheduled mode. Storing
// or replacing it needs the password and a fresh code. The login is sealed with the master key.
func (s *Server) loginStore(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	t, err := s.Store.Target(id)
	if err != nil {
		s.fail(w, r, ses, 404, "No such system.")
		return
	}
	if r.FormValue("action") == "remove" {
		if code, msg := s.act(r, ses); code != 0 {
			s.renderUpdateSettings(w, r, ses, t, msg, code, nil)
			return
		}
		s.Store.SetCred(sched.SSHCredKey(t.ID), "")
		s.Store.Audit(s.actor(ses), "ssh-login-removed", t.Name)
		redirect(w, r, "/systems/"+itoa(t.ID)+"/updates"+flashParam("login-removed"))
		return
	}
	if !t.Mode().AtLeast(jobs.TrustArmed) {
		s.renderUpdateSettings(w, r, ses, t, "A login is stored only for a system in Armed or Scheduled mode. Switch the mode first.", 400, nil)
		return
	}
	cred, err := sshCredFrom(r, "")
	if err != nil {
		s.renderUpdateSettings(w, r, ses, t, err.Error()+" Nothing was stored.", 400, nil)
		return
	}
	defer func() { secrets.Zero(cred.Password); secrets.Zero(cred.Key); secrets.Zero(cred.Passphrase) }()
	if code, msg := s.stepUp(r, ses, "ssh-login-store"); code != 0 {
		s.renderUpdateSettings(w, r, ses, t, msg, code, nil)
		return
	}
	blob := sched.EncodeCred(cred)
	sealed := s.Box.Seal(blob, store.CredAAD(sched.SSHCredKey(t.ID)))
	secrets.Zero(blob)
	if err := s.Store.SetCred(sched.SSHCredKey(t.ID), sealed); err != nil {
		s.renderUpdateSettings(w, r, ses, t, err.Error(), 500, nil)
		return
	}
	s.Store.Audit(s.actor(ses), "ssh-login-stored", t.Name+": user "+cred.User+" (encrypted)")
	redirect(w, r, "/systems/"+itoa(t.ID)+"/updates"+flashParam("login-stored"))
}

var _ = url.QueryEscape
