package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
	"github.com/faithbhasi/lighthouse/internal/jobs"
	"github.com/faithbhasi/lighthouse/internal/patch"
	"github.com/faithbhasi/lighthouse/internal/sched"
	"github.com/faithbhasi/lighthouse/internal/secrets"
	"github.com/faithbhasi/lighthouse/internal/store"
	"github.com/faithbhasi/lighthouse/internal/updater"
)

// Update now. Pressing it never runs anything at once: it builds the jobs, shows the exact commands
// (the preview), and only a second press, with the SSH login typed for it when the system is in Manual
// mode, runs them. The jobs that run are the jobs that were shown.

func (s *Server) registerUpdateRoutes() {
	s.mux.HandleFunc("POST /systems/apply", s.protected(s.applySelected))
	s.mux.HandleFunc("POST /systems/{id}/update", s.protected(s.updateOne))
	s.mux.HandleFunc("POST /systems/{id}/lock", s.protected(s.lockChange))
	s.mux.HandleFunc("POST /systems/{id}/policy", s.protected(s.policyChange))
	s.mux.HandleFunc("GET /systems/{id}/updates", s.protected(s.updateSettings))
	s.mux.HandleFunc("POST /systems/{id}/access", s.protected(s.accessSave))
	s.mux.HandleFunc("POST /systems/{id}/login", s.protected(s.loginStore))
	s.mux.HandleFunc("POST /systems/{id}/window", s.protected(s.windowSave))
	s.mux.HandleFunc("POST /systems/{id}/snapshot-token", s.protected(s.snapshotToken))
	s.mux.HandleFunc("GET /updates/start", s.protected(s.updateStart))
	s.mux.HandleFunc("POST /updates/pending", s.protected(s.updatePending))
	s.mux.HandleFunc("GET /updates/{batch}", s.protected(s.previewPage))
	s.mux.HandleFunc("POST /updates/{batch}/run", s.protected(s.previewRun))
	s.mux.HandleFunc("POST /updates/{batch}/cancel", s.protected(s.previewCancel))
	s.mux.HandleFunc("POST /updates/{batch}/test", s.protected(s.previewTest))
	s.mux.HandleFunc("POST /jobs/{id}/rollback", s.protected(s.jobRollback))
}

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
	r.ParseForm()
	for _, v := range r.Form["sel"] {
		if it, ok := parseSel(strings.TrimSpace(v)); ok && !seen[it.Raw] {
			seen[it.Raw] = true
			out = append(out, it)
		}
	}
	return out
}

// ---- building jobs

// skipNote is something that was left out of a preview, and why. Override is the row to add it again
// with, when the person may still choose to (a container whose policy is Never).
type skipNote struct {
	What, Why, Override string
	TID                 int64 // set when the container is switched off: the dialog then offers to allow it right there
	CName               string
	Link                string // where to go instead (a system's own page)
}

func newBatch() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// buildUpdates makes preview jobs for the picked rows. A person asked for each of them, so the policy
// (Auto, Manual, Never) is not applied: it only decides what an unattended run may touch. The one
// exception is a container with updates switched off, which is left out with a reason and a way to allow it.
func (s *Server) buildUpdates(ctx context.Context, sel []selItem, _ bool, actor, reboot string) (batch string, out []*jobs.Job, skipped []skipNote) {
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
	results, _ := s.Store.Results()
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
				skipped = append(skipped, skipNote{What: "VM or LXC " + strconv.Itoa(it.VMID), Why: "it is updated like any Linux machine: add it under Systems as a Linux system (with its own IP address and mode), and link it to this guest in its update settings"})
				continue
			}
			it, tg = selItem{TID: link.ID, Kind: "host", Raw: strconv.FormatInt(link.ID, 10)}, link
		}
		if done[it.Raw] {
			continue
		}
		done[it.Raw] = true
		if tg.NotifyOnly() {
			skipped = append(skipped, skipNote{What: tg.Name, Why: "it is locked to Notify only. Unlock it in its update settings first"})
			continue
		}
		switch it.Kind {
		case "container":
			p, err := s.Sched.PlanContainer(ctx, tg, it.Name)
			if err != nil {
				skipped = append(skipped, skipNote{What: it.Name, Why: err.Error()})
				continue
			}
			switch {
			case p.Manual != "":
				skipped = append(skipped, skipNote{What: it.Name, Why: "update manually: " + p.Manual})
				continue
			case p.Policy == jobs.PolicyNever:
				why := "updates are switched off for this container, so Lighthouse will not update it"
				if p.Self {
					why = "updating Lighthouse from here is off. When it is on, Lighthouse is away for about a minute while it replaces itself. It cannot go back to the old version by itself"
				}
				skipped = append(skipped, skipNote{What: it.Name, Why: why, Override: it.Raw, TID: tg.ID, CName: it.Name})
				continue
			}
			j := &jobs.Job{Name: "Update " + it.Name, Kind: jobs.KindContainer, TargetID: tg.ID, Action: "update", Subject: it.Name,
				Label: "Update container " + it.Name + " on " + tg.Name, Trust: tg.Mode(), State: jobs.Preview, Actor: actor, Batch: batch,
				When: jobs.When{Mode: jobs.ModeNow}, Params: p.Params(), Guard: jobs.Guardrails{DiskCheck: true, HealthCheck: true}}
			if err := s.Store.SaveJob(j); err != nil {
				skipped = append(skipped, skipNote{What: it.Name, Why: err.Error()})
				continue
			}
			out = append(out, j)
		default: // host: OS packages
			if !patchable[tg.Kind] {
				skipped = append(skipped, skipNote{What: tg.Name, Why: "Lighthouse only checks it. Install its updates from its own page", Link: tg.Config["url"]})
				continue
			}
			idb := make([]byte, 4)
			rand.Read(idb)
			var pending []string
			if r := results[tg.ID]; r != nil {
				pending = r.Pending
			}
			ha := tg.Kind == "homeassistant"
			p, err := sched.PlanSystem(tg, patch.Reboot(reboot), hex.EncodeToString(idb), pending)
			if err != nil {
				skipped = append(skipped, skipNote{What: tg.Name, Why: err.Error()})
				continue
			}
			p["self"] = s.Sched.Own(ctx, tg)
			j := &jobs.Job{Name: "OS update on " + tg.Name, Kind: jobs.KindOS, TargetID: tg.ID, Action: "update", Subject: tg.Name,
				Label: "Update the operating system of " + tg.Name, Trust: tg.Mode(), State: jobs.Preview, Actor: actor, Batch: batch,
				When: jobs.When{Mode: jobs.ModeNow}, Guard: jobs.Guardrails{DiskCheck: true}, Params: p}
			if ha {
				j.Name, j.Label = "Update "+tg.Name, "Update "+tg.Name
			}
			if err := s.Store.SaveJob(j); err != nil {
				skipped = append(skipped, skipNote{What: tg.Name, Why: err.Error()})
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
		if r == nil || len(r.Pending) == 0 || t.NotifyOnly() {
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
			if len(checks.Packages(r.Pending)) > 0 {
				out = append(out, selItem{TID: t.ID, Kind: "host", Raw: strconv.FormatInt(t.ID, 10)})
			}
			continue
		}
		if t.Kind == "linux" || t.Kind == "proxmox" || t.Kind == "homeassistant" {
			out = append(out, selItem{TID: t.ID, Kind: "host", Raw: strconv.FormatInt(t.ID, 10)})
		}
	}
	return out
}

// store the skip notes with the batch, so the preview page can show them
func (s *Server) startPreview(w http.ResponseWriter, r *http.Request, ses *Sess, sel []selItem, extra ...skipNote) {
	if code, msg := s.act(r, ses); code != 0 {
		s.fail(w, r, ses, code, msg)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	batch, js, skipped := s.buildUpdates(ctx, sel, r.FormValue("force") == "1", s.actor(ses), r.FormValue("reboot"))
	skipped = append(skipped, extra...)
	if len(js) == 0 {
		s.renderPreview(w, r, ses, batch, nil, skipped, "", 200)
		return
	}
	s.Store.Audit(s.actor(ses), "update-preview", fmt.Sprintf("%d job(s) previewed", len(js)))
	notes := ""
	for _, k := range skipped {
		notes += k.What + "\x1f" + k.Why + "\x1f" + k.Override + "\x1f" + strconv.FormatInt(k.TID, 10) + "\x1f" + k.CName + "\x1f" + k.Link + "\x1e"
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

const noSelection = "Nothing is ticked. Tick the systems or containers you want to update, then press Update now."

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
	s.startPreview(w, r, ses, []selItem{it})
}

// updateStart opens the update popup page for one row from a plain link (an app tile badge, a Needs
// attention row, the Overview band): it only makes a preview, which changes and runs nothing.
func (s *Server) updateStart(w http.ResponseWriter, r *http.Request, ses *Sess) {
	sel := s.selections(r)
	if len(sel) == 0 {
		s.renderPreview(w, r, ses, "", nil, nil, noSelection, 200)
		return
	}
	s.cancelPreview(r.FormValue("from"), s.actor(ses)) // "also update the operating system" replaces the preview it came from
	s.startPreview(w, r, ses, sel)
}

// cancelPreview closes a preview that was replaced by another one, so it does not linger as a job.
func (s *Server) cancelPreview(batch, actor string) {
	if batch == "" {
		return
	}
	for _, j := range s.batchJobs(batch, jobs.Preview) {
		s.Sched.Engine.Cancel(j, actor, "Replaced by a new preview.")
		s.Vault.Wipe(sched.JobKey(j.ID))
	}
}

// pendingLeftOut lists the systems the Overview shows as having updates that the dialog cannot install
// by itself, each with why and where to go. The widget count and the dialog must agree.
func (s *Server) pendingLeftOut(sel []selItem) []skipNote {
	in := map[int64]bool{}
	for _, it := range sel {
		in[it.TID] = true
	}
	ts, _ := s.Store.Targets()
	rs, _ := s.Store.Results()
	var out []skipNote
	for _, t := range ts {
		r := rs[t.ID]
		if r == nil || len(r.Pending) == 0 || in[t.ID] {
			continue
		}
		why := "it updates from its own page"
		switch {
		case t.NotifyOnly() && patchable[t.Kind]:
			why = "it is locked to Notify only. Unlock it in its update settings first"
		case patchable[t.Kind]:
			why = "its updates are not something the dialog can install"
		}
		out = append(out, skipNote{What: t.Name, Why: why, Link: "/systems/" + strconv.FormatInt(t.ID, 10)})
	}
	return out
}

func (s *Server) updatePending(w http.ResponseWriter, r *http.Request, ses *Sess) {
	sel := s.pendingSelection()
	s.startPreview(w, r, ses, sel, s.pendingLeftOut(sel)...)
}

// ---- preview and run

type loginNeed struct {
	TID    int64
	Name   string
	Stored string // the user name of the stored login, or ""
	NoAddr bool
	User   string // the SSH user, prefilled from the last one used or the one saved for the system
	Addr   string // the machine address, prefilled
	Pinned bool   // its SSH host key is already pinned
	Fpr    string // the fingerprint of the pinned host key
	Cand   string // fingerprint of the host key read when the system was added, awaiting confirmation
	Helper bool   // the helper script is installed (a stored login may then run OS updates)
	HasOS  bool   // the update includes the operating system
	Locked bool   // locked to Notify only
	Token  bool   // Home Assistant: an update token instead of an SSH login
	Stop   bool   // it cannot go on without the helper script: this run needs a saved login
}

type previewGroup struct {
	Title string
	Rows  []previewJob
}

type previewJob struct {
	IsOS     bool
	ID       int64
	Items    []string
	More     int
	J        *jobs.Job
	System   string
	Commands string
	Policy   string
}

func (s *Server) renderPreview(w http.ResponseWriter, r *http.Request, ses *Sess, batch string, js []*jobs.Job, skipped []skipNote, errMsg string, status int, extra ...map[string]any) {
	var rows []previewJob
	needs := map[int64]*loginNeed{}
	var order []int64
	names := s.targetNames()
	results, _ := s.Store.Results()
	for _, j := range js {
		pj := previewJob{IsOS: j.Kind == jobs.KindOS, ID: j.ID, J: j, System: names[j.TargetID], Commands: j.P("commands"), Policy: s.policyNote(j)}
		if r := results[j.TargetID]; r != nil {
			lines := r.Pending
			if tg, err := s.Store.Target(j.TargetID); err == nil && tg.Kind == "docker" && j.Kind == jobs.KindOS {
				lines = checks.Packages(lines)
			}
			for _, p := range lines {
				if j.Kind == jobs.KindContainer && !strings.HasPrefix(p, j.Subject+":") {
					continue
				}
				if len(pj.Items) < 5 {
					pj.Items = append(pj.Items, p)
				} else {
					pj.More++
				}
			}
		}
		rows = append(rows, pj)
		if needs[j.TargetID] == nil {
			tg, err := s.Store.Target(j.TargetID)
			if err != nil {
				continue
			}
			needs[tg.ID] = s.loginNeed(tg)
			order = append(order, tg.ID)
		}
	}
	var nl []*loginNeed
	for _, id := range order {
		for _, j := range js {
			if j.TargetID == id && j.Kind == jobs.KindOS {
				needs[id].HasOS = true
			}
		}
		nl = append(nl, needs[id])
	}
	if raw := s.Store.Setting("preview_skips:"+batch, ""); raw != "" && len(skipped) == 0 {
		for _, rec := range strings.Split(raw, "\x1e") {
			if f := strings.Split(rec, "\x1f"); len(f) >= 2 {
				n := skipNote{What: f[0], Why: f[1]}
				if len(f) > 2 {
					n.Override = f[2]
				}
				if len(f) > 4 {
					n.TID, _ = strconv.ParseInt(f[3], 10, 64)
					n.CName = f[4]
				}
				if len(f) > 5 {
					n.Link = f[5]
				}
				skipped = append(skipped, n)
			}
		}
	}
	busy := s.Sched.Engine.Current() != 0
	// what is picked now, as rows again, so "also update the operating system" and "update anyway" can
	// build the next preview from it
	var cur []string
	hasOS := map[int64]bool{}
	for _, j := range js {
		if j.Kind == jobs.KindOS {
			hasOS[j.TargetID] = true
			cur = append(cur, strconv.FormatInt(j.TargetID, 10))
		} else {
			cur = append(cur, strconv.FormatInt(j.TargetID, 10)+":c:"+j.Subject)
		}
	}
	link := func(add string, force bool) string {
		q := "from=" + batch
		for _, c := range cur {
			q += "&sel=" + urlQuery(c)
		}
		if add != "" {
			q += "&sel=" + urlQuery(add)
		}
		if force {
			q += "&force=1"
		}
		if n := localPath(r.FormValue("next"), ""); n != "" {
			q += "&next=" + urlQuery(n)
		}
		return "/updates/start?" + q
	}
	type alsoOS struct{ Name, URL string }
	var also []alsoOS
	for _, n := range nl {
		if tg, err := s.Store.Target(n.TID); err == nil && !hasOS[n.TID] && patchable[tg.Kind] {
			also = append(also, alsoOS{n.Name, link(strconv.FormatInt(n.TID, 10), false)})
		}
	}
	for i := range skipped {
		if skipped[i].Override != "" {
			skipped[i].Override = link(skipped[i].Override, false)
		}
	}
	var cont, osr []previewJob
	for _, pj := range rows {
		if pj.IsOS {
			osr = append(osr, pj)
		} else {
			cont = append(cont, pj)
		}
	}
	groups := []previewGroup{{"Containers", cont}, {"Operating system", osr}}
	data := map[string]any{"Included": len(rows), "Asked": len(rows) + len(skipped), "Unticked": map[int64]bool{}, "Groups": groups, "Remember": r.FormValue("remember"), "AlsoOS": also, "Title": "Update now: check the commands", "Batch": batch, "Rows": rows, "Skipped": skipped,
		"Needs": nl, "Error": errMsg, "Busy": busy, "Back": localPath(r.FormValue("next"), "/systems"),
		"SSO": strings.HasPrefix(ses.User.Name, "oidc:"), "When": "now", "Days": dayBoxes(0x3e), "Start": "03:00", "Late": 10, "At": time.Now().Add(2 * time.Hour).Truncate(time.Hour).Format("2006-01-02T15:04")}
	for _, e := range extra {
		for k, v := range e {
			data[k] = v
		}
	}
	if v := r.FormValue("when"); v != "" {
		data["When"] = v
	}
	s.render(w, r, ses, "updates_preview", status, data)
}

func (s *Server) policyNote(j *jobs.Job) string {
	if j.Kind != jobs.KindContainer {
		return ""
	}
	p := s.Store.ContainerPolicy(j.TargetID, j.Subject, j.P("image"))
	note := ""
	if strings.HasPrefix(j.P("commands"), "git ") {
		note = "Built on this machine, so this gets the newest code with git, builds it again and restarts it. "
	}
	return note + j.Subject + ": " + p.Allows()
}

// loginNeed is what Lighthouse knows about signing in to a system.
// helperOK is true when a saved login may update the system itself: through the helper script, or the API of Home Assistant.
func helperOK(t *store.Target) bool {
	return t.Config["helper"] == "1" || t.Kind == "homeassistant"
}

func (s *Server) loginNeed(tg *store.Target) *loginNeed {
	n := &loginNeed{TID: tg.ID, Name: tg.Name, Locked: tg.NotifyOnly(), Helper: helperOK(tg), Token: tg.Kind == "homeassistant"}
	n.NoAddr = sched.Endpoint(tg) != nil
	n.Addr, n.User = s.guessLogin(tg)
	n.Pinned = tg.Config["patch_host_key"] != ""
	if pk, _, _, _, err := parseAuthorizedKey(tg.Config["patch_host_key"]); err == nil {
		n.Fpr = checksFingerprint(pk)
	}
	if !n.Pinned && tg.Config["ssh_cand_key"] != "" {
		if pk, _, _, _, err := parseAuthorizedKey(tg.Config["ssh_cand_key"]); err == nil {
			n.Cand = checksFingerprint(pk)
		}
	}
	n.Stored = s.storedUser(tg.ID)
	return n
}

// storedUser is the user name of the stored encrypted SSH login of a system, or "".
func (s *Server) storedUser(tid int64) string {
	c, err := s.storedLogin(tid)
	if err != nil {
		return ""
	}
	defer zeroCred(&c)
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
			s.renderBatchStatus(w, r, ses, batch, all)
			return
		}
		s.fail(w, r, ses, 404, "That preview is gone. Start the update again.")
		return
	}
	s.renderPreview(w, r, ses, batch, js, nil, "", 200)
}

// statusRow is one job of an update that has been confirmed: what it is, when, how it is going.
type statusRow struct {
	J           *jobs.Job
	System      string
	State       string
	Pill        string
	Summary     string // "Armed for Sat 21 Dec 03:00 (in 6 h 12 m)" or "Every Mon and Thu at 03:00"
	Log         []logRow
	Live        bool
	Stream      bool // the log is still growing, so the page follows it
	After       int64
	Commands    string
	NeedsReboot bool
}

// whenSummary says in words when a confirmed job runs.
func whenSummary(j *jobs.Job, now time.Time) string {
	switch {
	case j.When.Mode == jobs.ModeAt && j.State == jobs.Armed:
		in := time.Until(j.When.At).Round(time.Minute)
		return "Armed for " + j.When.At.Format("Mon 2 Jan 15:04") + " (in " + humanDur(in) + ")"
	case j.When.Mode == jobs.ModeWindow && j.State == jobs.Armed:
		if j.Paused {
			return sentence(j.When.Text()) + " (paused)"
		}
		return sentence(j.When.Text())
	}
	return ""
}

func humanDur(d time.Duration) string {
	if d < time.Minute {
		return "under a minute"
	}
	h, m := int(d.Hours()), int(d.Minutes())%60
	switch {
	case h == 0:
		return strconv.Itoa(m) + " m"
	case m == 0:
		return strconv.Itoa(h) + " h"
	}
	return strconv.Itoa(h) + " h " + strconv.Itoa(m) + " m"
}

// renderBatchStatus shows the same dialog after the person confirmed: the live log of an update that is
// running, the outcome of one that has finished, or "Armed for ..." / "Every ... at ..." for a later one.
func (s *Server) renderBatchStatus(w http.ResponseWriter, r *http.Request, ses *Sess, batch string, all []*jobs.Job) {
	names := s.targetNames()
	var rows []statusRow
	live := false
	for _, j := range all {
		row := statusRow{J: j, System: names[j.TargetID], State: stateWord(j), Pill: pillFor(j.State), Summary: whenSummary(j, time.Now()), Live: j.State.Live() || j.Waiting()}
		if row.Live {
			live = true
		}
		row.Commands = j.P("commands")
		row.Stream = !j.State.Terminal()
		ls, _ := s.Store.JobLog(j.ID, 0)
		for _, l := range ls {
			row.Log = append(row.Log, logRow{l.TS.Format("15:04:05"), l.Level, l.Line})
			if strings.Contains(strings.ToLower(l.Line), "reboot required") || strings.Contains(strings.ToLower(l.Line), "reboot is needed") {
				row.NeedsReboot = true
			}
		}
		if n := len(ls); n > 0 {
			row.After = ls[n-1].ID
		}
		rows = append(rows, row)
	}
	var rebootTID int64
	for _, r := range rows {
		if r.NeedsReboot && rebootTID == 0 {
			rebootTID = r.J.TargetID
		}
	}
	title := "Update"
	if len(rows) == 1 && rows[0].J.Action != "update" { // a restart, a script...
		title = rows[0].J.Label
	}
	data := map[string]any{"RebootTID": rebootTID, "Title": title, "Batch": batch, "Status": rows, "Back": localPath(r.FormValue("next"), "/systems"), "NoscriptRefresh": live || s.rescanPending()}
	s.render(w, r, ses, "updates_preview", 200, data)
}

func (s *Server) previewCancel(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if code, msg := s.act(r, ses); code != 0 {
		s.fail(w, r, ses, code, msg)
		return
	}
	for _, j := range s.batchJobs(r.PathValue("batch"), jobs.Preview) {
		s.Sched.Engine.Cancel(j, s.actor(ses), "Preview closed without running.")
		s.Vault.Wipe(sched.JobKey(j.ID))
	}
	redirect(w, r, localPath(r.FormValue("next"), "/systems"))
}

// startNow confirms jobs and runs them in the background, one after another. A job that was started or closed
// meanwhile (a second press, another tab) is left alone. It returns how many it starts.
func (s *Server) startNow(js []*jobs.Job, actor string) int {
	var ids []int64
	for _, j := range js {
		if s.Sched.Engine.Arm(j, actor) == nil {
			ids = append(ids, j.ID)
		} else if g, err := s.Store.Job(j.ID); err != nil || g.State.Terminal() {
			s.Vault.Wipe(sched.JobKey(j.ID)) // this press put its login back
		}
	}
	go s.runBatch(ids, actor)
	return len(ids)
}

// busyWait is how long a batch waits before it asks again whether another job has ended.
var busyWait = 2 * time.Second

// runBatch runs confirmed jobs one after another. The first failure stops the rest; a job that a person cancelled
// while it waited is passed over.
func (s *Server) runBatch(ids []int64, actor string) {
	defer func() {
		for _, id := range ids {
			s.Vault.Wipe(sched.JobKey(id))
		}
	}()
	for i, id := range ids {
		err := s.Sched.Engine.Run(s.Sched.Engine.Base, id, actor)
		for errors.Is(err, jobs.ErrBusy) { // a schedule or another update came in between
			time.Sleep(busyWait)
			err = s.Sched.Engine.Run(s.Sched.Engine.Base, id, actor)
		}
		j, e := s.Store.Job(id)
		if e != nil || j.State == jobs.Cancelled {
			continue
		}
		if err != nil {
			s.Sched.Engine.Cancel(j, actor, "It could not be started: "+err.Error())
		}
		if err != nil || !j.LastOK {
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
	if code, msg := s.guard(r, ses, "rollback", askUpdate); code != 0 {
		s.renderJobs(w, r, ses, id, msg, code)
		return
	}
	tg, err := s.Store.Target(j.TargetID)
	if err != nil {
		s.fail(w, r, ses, 404, "The system is gone.")
		return
	}
	s.rememberUser(tg.ID, r.FormValue("ssh_user"))
	if r.FormValue("ssh_password") != "" || r.FormValue("ssh_key") != "" || s.storedUser(tg.ID) == "" {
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
