package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"sort"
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

// Update now. Pressing it never runs anything at once: it builds the jobs, shows the exact commands
// (the preview), and only a second press, with the SSH login typed for it when the system is in Manual
// mode, runs them. The jobs that run are the jobs that were shown.

func (s *Server) registerUpdateRoutes() {
	s.mux.HandleFunc("POST /systems/apply", s.protected(s.applySelected))
	s.mux.HandleFunc("POST /systems/{id}/update", s.protected(s.updateOne))
	s.mux.HandleFunc("POST /systems/{id}/mode", s.protected(s.modeChange))
	s.mux.HandleFunc("POST /systems/{id}/policy", s.protected(s.policyChange))
	s.mux.HandleFunc("GET /systems/{id}/updates", s.protected(s.updateSettings))
	s.mux.HandleFunc("POST /systems/{id}/access", s.protected(s.accessSave))
	s.mux.HandleFunc("POST /systems/{id}/login", s.protected(s.loginStore))
	s.mux.HandleFunc("POST /systems/{id}/window", s.protected(s.windowSave))
	s.mux.HandleFunc("POST /systems/{id}/snapshot-token", s.protected(s.snapshotToken))
	s.mux.HandleFunc("POST /updates/pending", s.protected(s.updatePending))
	s.mux.HandleFunc("GET /updates/{batch}", s.protected(s.previewPage))
	s.mux.HandleFunc("POST /updates/{batch}/run", s.protected(s.previewRun))
	s.mux.HandleFunc("POST /updates/{batch}/cancel", s.protected(s.previewCancel))
	s.mux.HandleFunc("POST /jobs/{id}/rollback", s.protected(s.jobRollback))
}

// applyEnabled is true now that POST /systems/apply exists.
const applyEnabled = true

// localPath keeps a "go back to" address on this site.
func localPath(next, def string) string {
	if strings.HasPrefix(next, "/") && !strings.HasPrefix(next, "//") && !strings.ContainsAny(next, "\r\n\\") {
		return next
	}
	return def
}

// selItem is one row picked on the Systems page: "12" a system, "12:c:web" a container,
// "12:g:pve1:qemu:100" a VM or LXC.
type selItem struct {
	TID         int64
	Kind        string // host, container, guest
	Name        string
	Node, CType string
	VMID        int
	Raw         string
}

func parseSel(v string) (selItem, bool) {
	p := strings.Split(v, ":")
	tid, err := strconv.ParseInt(p[0], 10, 64)
	if err != nil || tid <= 0 {
		return selItem{}, false
	}
	it := selItem{TID: tid, Kind: "host", Raw: v}
	switch {
	case len(p) == 1:
	case len(p) >= 3 && p[1] == "c":
		it.Kind, it.Name = "container", strings.Join(p[2:], ":")
		if it.Name == "" {
			return selItem{}, false
		}
	case len(p) == 5 && p[1] == "g":
		n, err := strconv.Atoi(p[4])
		if err != nil || n <= 0 || (p[3] != "qemu" && p[3] != "lxc") {
			return selItem{}, false
		}
		it.Kind, it.Node, it.CType, it.VMID = "guest", p[2], p[3], n
	default:
		return selItem{}, false
	}
	return it, true
}

func (s *Server) selections(r *http.Request) []selItem {
	var out []selItem
	seen := map[string]bool{}
	for _, v := range r.Form["sel"] {
		if it, ok := parseSel(strings.TrimSpace(v)); ok && !seen[it.Raw] {
			seen[it.Raw] = true
			out = append(out, it)
		}
	}
	return out
}

// ---- building jobs

type skipNote struct{ What, Why string }

func newBatch() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// buildUpdates makes preview jobs for the picked rows. explicit is true when a person picked each row
// (Apply to selected, a row's own button): a container on Manual policy is then included. It is false
// for "Update all pending", which takes Auto containers only.
func (s *Server) buildUpdates(ctx context.Context, sel []selItem, explicit bool, actor, reboot string) (batch string, out []*jobs.Job, skipped []skipNote) {
	batch = newBatch()
	targets := map[int64]*store.Target{}
	get := func(id int64) *store.Target {
		if t, ok := targets[id]; ok {
			return t
		}
		t, err := s.Store.Target(id)
		if err != nil {
			t = nil
		}
		targets[id] = t
		return t
	}
	done := map[string]bool{}
	for _, it := range sel {
		tg := get(it.TID)
		if tg == nil {
			continue
		}
		if it.Kind == "guest" {
			// a VM or LXC is updated as the Linux system that represents it
			want := fmt.Sprintf("%d:%s:%s:%d", it.TID, it.Node, it.CType, it.VMID)
			var link *store.Target
			all, _ := s.Store.Targets()
			for _, t := range all {
				if t.Config["pve_guest"] == want {
					link = t
				}
			}
			if link == nil {
				skipped = append(skipped, skipNote{"VM or LXC " + strconv.Itoa(it.VMID), "it is updated like any Linux machine: add it under Systems as a Linux system (with its own IP address and mode), and link it to this guest in its update settings"})
				continue
			}
			it, tg = selItem{TID: link.ID, Kind: "host", Raw: strconv.FormatInt(link.ID, 10)}, link
		}
		if done[it.Raw] {
			continue
		}
		done[it.Raw] = true
		if !tg.Mode().AtLeast(jobs.TrustManual) {
			skipped = append(skipped, skipNote{tg.Name, "updates are off (Notify only). Change its mode on its update settings first"})
			continue
		}
		switch it.Kind {
		case "container":
			p, err := s.Sched.PlanContainer(ctx, tg, it.Name)
			if err != nil {
				skipped = append(skipped, skipNote{it.Name, err.Error()})
				continue
			}
			switch {
			case p.Manual != "":
				skipped = append(skipped, skipNote{it.Name, "update manually: " + p.Manual})
				continue
			case p.Policy == jobs.PolicyNever:
				skipped = append(skipped, skipNote{it.Name, "its policy is Never"})
				continue
			case !explicit && p.Policy != jobs.PolicyAuto:
				skipped = append(skipped, skipNote{it.Name, "its policy is Manual, so only its own Update now button updates it"})
				continue
			}
			j := &jobs.Job{Name: "Update " + it.Name, Kind: jobs.KindContainer, TargetID: tg.ID, Action: "update", Subject: it.Name,
				Label: "Update container " + it.Name + " on " + tg.Name, Trust: tg.Mode(), State: jobs.Preview, Actor: actor, Batch: batch,
				When: jobs.When{Mode: jobs.ModeNow}, Params: p.Params(), Guard: jobs.Guardrails{DiskCheck: true, HealthCheck: true}}
			if err := s.Store.SaveJob(j); err != nil {
				skipped = append(skipped, skipNote{it.Name, err.Error()})
				continue
			}
			out = append(out, j)
		default: // host: OS packages
			idb := make([]byte, 4)
			rand.Read(idb)
			p, err := sched.PlanOS(tg, patch.Reboot(reboot), hex.EncodeToString(idb))
			if err != nil {
				skipped = append(skipped, skipNote{tg.Name, err.Error()})
				continue
			}
			j := &jobs.Job{Name: "OS update on " + tg.Name, Kind: jobs.KindOS, TargetID: tg.ID, Action: "update", Subject: tg.Name,
				Label: "Update the operating system of " + tg.Name, Trust: tg.Mode(), State: jobs.Preview, Actor: actor, Batch: batch,
				When: jobs.When{Mode: jobs.ModeNow}, Guard: jobs.Guardrails{DiskCheck: true},
				Params: map[string]string{"job_id": p.Job.ID, "reboot": string(p.Job.Reboot), "commands": p.Commands, "target_name": tg.Name, "mode": string(p.Mode)}}
			if err := s.Store.SaveJob(j); err != nil {
				skipped = append(skipped, skipNote{tg.Name, err.Error()})
				continue
			}
			out = append(out, j)
		}
	}
	jobs.Order(out)
	for _, j := range out {
		s.Store.SaveJob(j)
	}
	return batch, out, skipped
}

// pendingSelection lists what "Update all pending" covers: hosts with pending OS packages, and Docker
// containers with a pending image update.
func (s *Server) pendingSelection() []selItem {
	ts, _ := s.Store.Targets()
	rs, _ := s.Store.Results()
	var out []selItem
	for _, t := range ts {
		r := rs[t.ID]
		if r == nil || len(r.Pending) == 0 || !t.Mode().AtLeast(jobs.TrustManual) {
			continue
		}
		if t.Kind == "docker" {
			var names []string
			for n := range pendingContainers(r) {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				out = append(out, selItem{TID: t.ID, Kind: "container", Name: n, Raw: fmt.Sprintf("%d:c:%s", t.ID, n)})
			}
			continue
		}
		if t.Kind == "linux" || t.Kind == "proxmox" {
			out = append(out, selItem{TID: t.ID, Kind: "host", Raw: strconv.FormatInt(t.ID, 10)})
		}
	}
	return out
}

// store the skip notes with the batch, so the preview page can show them
func (s *Server) startPreview(w http.ResponseWriter, r *http.Request, ses *Sess, sel []selItem, explicit bool) {
	if code, msg := s.act(r, ses); code != 0 {
		s.fail(w, r, ses, code, msg)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	batch, js, skipped := s.buildUpdates(ctx, sel, explicit, s.actor(ses), r.FormValue("reboot"))
	if len(js) == 0 {
		s.renderPreview(w, r, ses, batch, nil, skipped, "", 200)
		return
	}
	s.Store.Audit(s.actor(ses), "update-preview", fmt.Sprintf("%d job(s) previewed", len(js)))
	notes := ""
	for _, k := range skipped {
		notes += k.What + "\x1f" + k.Why + "\x1e"
	}
	if notes != "" {
		s.Store.SetSetting("preview_skips:"+batch, notes)
	}
	to := "/updates/" + batch
	if n := localPath(r.FormValue("next"), ""); n != "" {
		to += "?next=" + urlQuery(n)
	}
	redirect(w, r, to)
}

func urlQuery(v string) string {
	return strings.NewReplacer("%", "%25", "&", "%26", "#", "%23", "+", "%2B", " ", "%20", "?", "%3F").Replace(v)
}

func (s *Server) updateOne(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	raw := strconv.FormatInt(id, 10)
	if item := strings.TrimSpace(r.FormValue("item")); item != "" {
		raw += ":" + item
	}
	it, ok := parseSel(raw)
	if !ok {
		s.fail(w, r, ses, 400, "That is not something Lighthouse can update.")
		return
	}
	if _, err := s.Store.Target(id); err != nil {
		s.fail(w, r, ses, 404, "No such system.")
		return
	}
	s.startPreview(w, r, ses, []selItem{it}, true)
}

func (s *Server) updatePending(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.startPreview(w, r, ses, s.pendingSelection(), false)
}

// ---- preview and run

type loginNeed struct {
	TID    int64
	Name   string
	Manual bool   // the login is typed now
	Stored string // the user name of the stored login, in Armed and Scheduled mode
	Mode   string
	NoAddr bool
}

type previewJob struct {
	J        *jobs.Job
	System   string
	Commands string
	Policy   string
}

func (s *Server) renderPreview(w http.ResponseWriter, r *http.Request, ses *Sess, batch string, js []*jobs.Job, skipped []skipNote, errMsg string, status int) {
	var rows []previewJob
	needs := map[int64]*loginNeed{}
	var order []int64
	names := s.targetNames()
	for _, j := range js {
		rows = append(rows, previewJob{J: j, System: names[j.TargetID], Commands: j.P("commands"), Policy: s.policyNote(j)})
		if needs[j.TargetID] == nil {
			tg, err := s.Store.Target(j.TargetID)
			if err != nil {
				continue
			}
			n := &loginNeed{TID: tg.ID, Name: tg.Name, Mode: tg.Mode().Label(), Manual: tg.Mode() == jobs.TrustManual}
			_, _, aerr := sched.SSHEndpoint(tg)
			n.NoAddr = aerr != nil
			if !n.Manual {
				n.Stored = s.storedUser(tg.ID)
			}
			needs[tg.ID] = n
			order = append(order, tg.ID)
		}
	}
	var nl []*loginNeed
	for _, id := range order {
		nl = append(nl, needs[id])
	}
	if raw := s.Store.Setting("preview_skips:"+batch, ""); raw != "" && len(skipped) == 0 {
		for _, rec := range strings.Split(raw, "\x1e") {
			if a, b, ok := strings.Cut(rec, "\x1f"); ok {
				skipped = append(skipped, skipNote{a, b})
			}
		}
	}
	busy := s.Sched.Engine.Current() != 0
	s.render(w, r, ses, "updates_preview", status, map[string]any{"Title": "Update now: check the commands", "Batch": batch, "Rows": rows, "Skipped": skipped,
		"Needs": nl, "Error": errMsg, "Busy": busy, "MFA": s.Store.Setting(SettingMFAUpdateNow, "0") == "1", "Next": localPath(r.URL.Query().Get("next"), "/systems"),
		"SSO": strings.HasPrefix(ses.User.Name, "oidc:")})
}

func (s *Server) policyNote(j *jobs.Job) string {
	if j.Kind != jobs.KindContainer {
		return ""
	}
	p := s.Store.ContainerPolicy(j.TargetID, j.Subject, j.P("image"))
	return j.Subject + " policy: " + p.Allows()
}

// storedUser is the user name of the stored encrypted SSH login of a system, or "".
func (s *Server) storedUser(tid int64) string {
	sealed := s.Store.Cred(sched.SSHCredKey(tid))
	if sealed == "" {
		return ""
	}
	b, err := s.Box.Open(sealed, store.CredAAD(sched.SSHCredKey(tid)))
	if err != nil {
		return ""
	}
	defer secrets.Zero(b)
	c, err := sched.DecodeCred(b)
	if err != nil {
		return ""
	}
	return c.User
}

func (s *Server) batchJobs(batch string, state jobs.State) []*jobs.Job {
	all, _ := s.Store.JobsInBatch(batch)
	var out []*jobs.Job
	for _, j := range all {
		if j.State == state {
			out = append(out, j)
		}
	}
	return out
}

func (s *Server) previewPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	batch := r.PathValue("batch")
	js := s.batchJobs(batch, jobs.Preview)
	if len(js) == 0 {
		all, _ := s.Store.JobsInBatch(batch)
		if len(all) > 0 {
			redirect(w, r, "/jobs/"+strconv.FormatInt(all[0].ID, 10))
			return
		}
		s.fail(w, r, ses, 404, "That preview is gone. Start the update again.")
		return
	}
	s.renderPreview(w, r, ses, batch, js, nil, "", 200)
}

func (s *Server) previewCancel(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if code, msg := s.act(r, ses); code != 0 {
		s.fail(w, r, ses, code, msg)
		return
	}
	for _, j := range s.batchJobs(r.PathValue("batch"), jobs.Preview) {
		s.Sched.Engine.Cancel(j, s.actor(ses), "Preview closed without running.")
	}
	redirect(w, r, localPath(r.FormValue("next"), "/systems"))
}

func (s *Server) previewRun(w http.ResponseWriter, r *http.Request, ses *Sess) {
	batch := r.PathValue("batch")
	js := s.batchJobs(batch, jobs.Preview)
	if len(js) == 0 {
		s.fail(w, r, ses, 404, "That preview is gone or was already started.")
		return
	}
	fail := func(code int, msg string) { s.renderPreview(w, r, ses, batch, js, nil, msg, code) }
	if code, msg := s.actUpdateNow(r, ses); code != 0 {
		fail(code, msg)
		return
	}
	if s.Sched.Engine.Current() != 0 {
		fail(http.StatusConflict, sched.ErrBusyText)
		return
	}
	// every system must still allow it, and every login must be there, before anything starts
	creds := map[int64]*patch.Cred{}
	defer func() {
		for _, c := range creds {
			secrets.Zero(c.Password)
			secrets.Zero(c.Key)
			secrets.Zero(c.Passphrase)
		}
	}()
	for _, j := range js {
		tg, err := s.Store.Target(j.TargetID)
		if err != nil || !tg.Mode().AtLeast(jobs.TrustManual) {
			fail(http.StatusForbidden, "Updates were switched off for "+j.Name+" since the preview. Nothing was started.")
			return
		}
		if _, _, err := sched.SSHEndpoint(tg); err != nil {
			fail(http.StatusBadRequest, err.Error()+" Nothing was started.")
			return
		}
		if tg.Mode() == jobs.TrustManual && creds[tg.ID] == nil {
			c, err := sshCredFrom(r, "_"+strconv.FormatInt(tg.ID, 10))
			if err != nil {
				fail(http.StatusBadRequest, tg.Name+": "+err.Error()+" Nothing was started.")
				return
			}
			creds[tg.ID] = &c
		} else if tg.Mode() != jobs.TrustManual && s.storedUser(tg.ID) == "" {
			fail(http.StatusBadRequest, tg.Name+" is in "+tg.Mode().Label()+" mode but has no stored SSH login. Store one in its update settings. Nothing was started.")
			return
		}
	}
	var ids []int64
	for _, j := range js {
		if c := creds[j.TargetID]; c != nil {
			s.Vault.Put(sched.JobKey(j.ID), sched.EncodeCred(*c), 2*time.Hour)
		}
		ids = append(ids, j.ID)
	}
	s.Store.Audit(s.actor(ses), "update-now", fmt.Sprintf("%d job(s) confirmed", len(ids)))
	actor := s.actor(ses)
	go s.runBatch(ids, actor)
	redirect(w, r, "/jobs/"+strconv.FormatInt(ids[0], 10))
}

// runBatch runs confirmed jobs one after another. The first failure stops the rest.
func (s *Server) runBatch(ids []int64, actor string) {
	defer func() {
		for _, id := range ids {
			s.Vault.Wipe(sched.JobKey(id))
		}
	}()
	for i, id := range ids {
		err := s.Sched.Engine.Run(s.Sched.Engine.Base, id, actor)
		stop := err != nil
		if err == nil {
			if j, e := s.Store.Job(id); e == nil && !j.LastOK {
				stop = true
			}
		}
		if stop {
			for _, rest := range ids[i+1:] {
				if j, e := s.Store.Job(rest); e == nil {
					s.Sched.Engine.Cancel(j, actor, "An earlier update in this run failed, so this one was not started.")
				}
			}
			return
		}
	}
}

func (s *Server) jobRollback(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	j, err := s.Store.Job(id)
	if err != nil || j.Kind != jobs.KindContainer {
		s.fail(w, r, ses, 404, "No such container update.")
		return
	}
	if code, msg := s.act(r, ses); code != 0 {
		s.renderJobs(w, r, ses, id, msg, code)
		return
	}
	tg, err := s.Store.Target(j.TargetID)
	if err != nil {
		s.fail(w, r, ses, 404, "The system is gone.")
		return
	}
	if tg.Mode() == jobs.TrustManual {
		c, cerr := sshCredFrom(r, "")
		if cerr != nil {
			s.renderJobs(w, r, ses, id, cerr.Error()+" Nothing was changed.", 400)
			return
		}
		s.Vault.Put(sched.JobKey(j.ID), sched.EncodeCred(c), 30*time.Minute)
		secrets.Zero(c.Password)
		secrets.Zero(c.Key)
		secrets.Zero(c.Passphrase)
		defer s.Vault.Wipe(sched.JobKey(j.ID))
	}
	if err := s.Sched.Engine.Rollback(r.Context(), id, s.actor(ses)); err != nil {
		s.renderJobs(w, r, ses, id, "Could not roll back: "+err.Error(), 502)
		return
	}
	redirect(w, r, "/jobs/"+strconv.FormatInt(id, 10)+flashParam("job-rolled-back"))
}

var _ = checks.IsSelf
var _ = updater.Lines
