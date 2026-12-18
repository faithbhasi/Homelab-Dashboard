package web

import (
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/notify"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

type card struct {
	T       *store.Target
	R       *store.ResultRow
	Spec    Spec
	Status  string // ok, updates, failed, unchecked
	Pending int
}

func (s *Server) cards() ([]card, error) {
	ts, err := s.Store.Targets()
	if err != nil {
		return nil, err
	}
	rs, err := s.Store.Results()
	if err != nil {
		return nil, err
	}
	var out []card
	for _, t := range ts {
		c := card{T: t, R: rs[t.ID], Spec: specs[t.Kind], Status: "unchecked"}
		if c.R != nil {
			c.Pending = len(c.R.Pending)
			if c.R.Available != "" {
				c.Pending++
			}
			switch {
			case !c.R.OK:
				c.Status = "failed"
			case c.Pending > 0:
				c.Status = "updates"
			default:
				c.Status = "ok"
			}
		}
		out = append(out, c)
	}
	return out, nil
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request, ses *Sess) {
	cs, err := s.cards()
	if err != nil {
		s.fail(w, r, ses, 500, err.Error())
		return
	}
	var pending, failing, withUpdates int
	var last time.Time
	for _, c := range cs {
		pending += c.Pending
		switch c.Status {
		case "failed":
			failing++
		case "updates":
			withUpdates++
		}
		if c.R != nil && c.R.Checked.After(last) {
			last = c.R.Checked
		}
	}
	running := s.Runner.Running()
	s.render(w, r, ses, "dashboard", 200, map[string]any{
		"Title": "Overview", "Cards": cs, "Pending": pending, "Failing": failing, "WithUpdates": withUpdates,
		"Last": last, "Running": running, "Flash": flashFrom(r), "NextScan": runner.NextRun(time.Now(), s.Store.Setting("scan_time", "00:00")),
		"Refresh": running,
	})
}

func (s *Server) scanAll(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if s.Runner.Running() {
		redirect(w, r, "/"+flashParam("scan-busy"))
		return
	}
	go s.Runner.ScanAll(context.Background(), s.actor(ses))
	time.Sleep(150 * time.Millisecond) // let it start so the redirect shows "running"
	redirect(w, r, "/"+flashParam("scan-started"))
}

func (s *Server) scanOne(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if s.Runner.Running() {
		redirect(w, r, "/"+flashParam("scan-busy"))
		return
	}
	go s.Runner.ScanOne(context.Background(), s.actor(ses), id)
	time.Sleep(150 * time.Millisecond)
	redirect(w, r, "/"+flashParam("scan-started"))
}

// ---- systems

func (s *Server) systems(w http.ResponseWriter, r *http.Request, ses *Sess) {
	cs, _ := s.cards()
	s.render(w, r, ses, "systems", 200, map[string]any{"Title": "Systems", "Cards": cs, "Specs": specList, "Flash": flashFrom(r)})
}

type formState struct {
	ID        int64
	Kind      string
	Spec      Spec
	Name      string
	Values    map[string]string
	HasSecret bool
	Banner    string
	BannerBad bool
	Error     string
	Patch     bool
}

func (s *Server) renderSystemForm(w http.ResponseWriter, r *http.Request, ses *Sess, f formState, status int) {
	title := "Add " + f.Spec.Title
	if f.ID != 0 {
		title = "Edit " + f.Name
	}
	s.render(w, r, ses, "system_form", status, map[string]any{"Title": title, "F": f})
}

func (s *Server) systemForm(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if idStr := r.PathValue("id"); idStr != "" {
		id, _ := strconv.ParseInt(idStr, 10, 64)
		t, err := s.Store.Target(id)
		if err != nil {
			s.fail(w, r, ses, 404, "No such system.")
			return
		}
		s.renderSystemForm(w, r, ses, formState{ID: t.ID, Kind: t.Kind, Spec: specs[t.Kind], Name: t.Name, Values: t.Config, HasSecret: t.SecretSealed != "", Patch: t.PatchEnabled}, 200)
		return
	}
	spec, ok := specs[r.URL.Query().Get("kind")]
	if !ok {
		redirect(w, r, "/systems")
		return
	}
	vals := map[string]string{}
	for _, f := range spec.Fields {
		vals[f.Key] = f.Default
	}
	s.renderSystemForm(w, r, ses, formState{Kind: spec.Kind, Spec: spec, Values: vals}, 200)
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9 ._()-]{1,40}$`)

func normalisePEM(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\r\n", "\n")
	if s != "" {
		s += "\n"
	}
	return s
}

func (s *Server) systemSave(w http.ResponseWriter, r *http.Request, ses *Sess) {
	var existing *store.Target
	kind := r.FormValue("kind")
	if idStr := r.PathValue("id"); idStr != "" {
		id, _ := strconv.ParseInt(idStr, 10, 64)
		t, err := s.Store.Target(id)
		if err != nil {
			s.fail(w, r, ses, 404, "No such system.")
			return
		}
		existing, kind = t, t.Kind
	}
	spec, ok := specs[kind]
	if !ok {
		s.fail(w, r, ses, 400, "Unknown system type.")
		return
	}
	f := formState{Kind: kind, Spec: spec, Name: strings.TrimSpace(r.FormValue("name")), Values: map[string]string{}}
	if existing != nil {
		f.ID, f.HasSecret, f.Patch = existing.ID, existing.SecretSealed != "", existing.PatchEnabled
	}
	for _, fld := range spec.Fields {
		v := strings.TrimSpace(r.FormValue(fld.Key))
		if fld.Checkbox {
			v = ""
			if r.FormValue(fld.Key) == "1" {
				v = "1"
			} else {
				v = "0"
			}
		}
		f.Values[fld.Key] = v
	}
	secret := r.FormValue("secret")
	if spec.SecretArea {
		secret = normalisePEM(secret)
	} else {
		secret = strings.TrimSpace(secret)
	}

	// helper buttons re-render the form with a value filled in; nothing is saved
	switch r.FormValue("action") {
	case "fetch":
		s.fetchHelper(w, r, ses, &f)
		return
	}

	bad := func(msg string) { f.Error = msg; s.renderSystemForm(w, r, ses, f, 400) }
	if !nameRe.MatchString(f.Name) {
		bad("Give it a short name using letters, numbers, spaces, dots, dashes or brackets.")
		return
	}
	for _, fld := range spec.Fields {
		if fld.Required && f.Values[fld.Key] == "" {
			bad(fld.Label + " is required.")
			return
		}
	}
	if spec.Kind == "linux" && f.Values["host_key"] == "" {
		bad("Scan the host key first, so updmon only ever talks to this exact host.")
		return
	}
	if existing == nil && secret == "" && spec.SecretLabel != "" {
		bad(spec.SecretLabel + " is required.")
		return
	}
	if secret != "" {
		if err := auth.CheckLength(secret); err != nil {
			bad(spec.SecretLabel + ": " + err.Error())
			return
		}
		if spec.Kind == "linux" {
			if _, err := ssh.ParsePrivateKey([]byte(secret)); err != nil {
				if strings.Contains(err.Error(), "passphrase") {
					bad("That key has a passphrase. Stored read-only keys must not have one: updmon encrypts them itself. Create a dedicated key with -N ''.")
				} else {
					bad("That is not a valid private key: " + err.Error())
				}
				return
			}
		}
	}

	var id int64
	var err error
	if existing == nil {
		if id, err = s.Store.CreateTarget(f.Name, kind, f.Values); err != nil {
			bad(err.Error())
			return
		}
		s.Store.Audit(s.actor(ses), "system-added", f.Name+" ("+kind+")")
	} else {
		id = existing.ID
		if err = s.Store.UpdateTarget(id, f.Name, f.Values); err != nil {
			bad(err.Error())
			return
		}
		s.Store.Audit(s.actor(ses), "system-edited", f.Name)
	}
	t, _ := s.Store.Target(id)
	if secret != "" {
		if err := s.Store.SetTargetSecret(id, s.Box.Seal([]byte(secret), t.AAD())); err != nil {
			bad(err.Error())
			return
		}
		t, _ = s.Store.Target(id)
	}
	f.ID, f.HasSecret = id, t.SecretSealed != ""

	// Save and test: try the connection now and tell the person what happened.
	var plain []byte
	if t.SecretSealed != "" {
		plain, _ = s.Box.Open(t.SecretSealed, t.AAD())
	}
	// The page is written within the server's 60 s write timeout, so the test gets less than that.
	tctx, tcancel := context.WithTimeout(r.Context(), 45*time.Second)
	res := s.Runner.Check(tctx, kind, t.Config, plain)
	tcancel()
	secrets.Zero(plain)
	if res.Err != nil {
		f.Banner, f.BannerBad = "Saved, but the connection test failed: "+res.Err.Error(), true
	} else {
		n := len(res.Pending)
		if res.Available != "" {
			n++
		}
		f.Banner = "Saved. Connected successfully: " + plural(n, "update waiting", "updates waiting") + "."
		for _, nt := range res.Notes {
			f.Banner += " Note: " + nt + "."
		}
	}
	go s.Runner.ScanOne(context.Background(), s.actor(ses), id) // records the baseline quietly
	f.Name = t.Name
	s.renderSystemForm(w, r, ses, f, 200)
}

func (s *Server) fetchHelper(w http.ResponseWriter, r *http.Request, ses *Sess, f *formState) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	switch {
	case f.Spec.Pin:
		addr := strings.TrimSpace(f.Values[f.Spec.CertAddrKey])
		addr = strings.TrimPrefix(strings.TrimPrefix(addr, "https://"), "http://")
		addr = strings.TrimPrefix(strings.TrimPrefix(addr, "wss://"), "ws://")
		if i := strings.Index(addr, "/"); i >= 0 {
			addr = addr[:i]
		}
		if addr == "" {
			f.Error = "Enter the address first."
			break
		}
		if _, _, err := net.SplitHostPort(addr); err != nil {
			addr = net.JoinHostPort(strings.Trim(addr, "[]"), map[string]string{"proxmox": "8006"}[f.Kind]+map[bool]string{true: "", false: "443"}[f.Kind == "proxmox"])
		}
		fp, subj, until, err := checks.ScanCert(ctx, addr)
		if err != nil {
			f.Error = "Could not read the certificate: " + err.Error()
			break
		}
		f.Values["tls_pin"] = fp
		f.Banner = fmt.Sprintf("Fetched the certificate of %s (%s, valid until %s). Its SHA-256 fingerprint is filled in below. Compare it with the one your system shows before you save. Then enter the secret again.", addr, subj, until.Format("2006-01-02"))
	case f.Spec.HostKey:
		addr := strings.TrimSpace(f.Values[f.Spec.HostKeyAddrKey])
		if addr == "" {
			f.Error = "Enter the address first."
			break
		}
		if _, _, err := net.SplitHostPort(addr); err != nil {
			addr = net.JoinHostPort(strings.Trim(addr, "[]"), "22")
		}
		k, err := checks.ScanHostKey(ctx, addr)
		if err != nil {
			f.Error = err.Error()
			break
		}
		line, fpr := checks.HostKeyLine(k)
		f.Values["host_key"] = line
		f.Banner = "Found host key " + fpr + ". Compare it with the fingerprint on the host (ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub) before you save. Then enter the key again."
	}
	s.renderSystemForm(w, r, ses, *f, 200)
}

func (s *Server) systemDelete(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if t, err := s.Store.Target(id); err == nil {
		s.Store.DeleteTarget(id)
		s.Vault.Wipe(fmt.Sprintf("target:%d", id))
		s.Store.Audit(s.actor(ses), "system-removed", t.Name)
	}
	redirect(w, r, "/systems"+flashParam("deleted"))
}

// ---- alerts

func (s *Server) alerts(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.renderAlerts(w, r, ses, "", "", 200)
}

func (s *Server) renderAlerts(w http.ResponseWriter, r *http.Request, ses *Sess, ok, bad string, status int) {
	chans, _ := s.Store.Channels()
	type row struct {
		ID           int64
		Name, Scheme string
	}
	var rows []row
	for _, c := range chans {
		sch := "unknown"
		if u, err := s.Box.Open(c.URLSealed, c.AAD()); err == nil {
			sch = notify.Scheme(string(u))
			secrets.Zero(u)
		}
		rows = append(rows, row{c.ID, c.Name, sch})
	}
	s.render(w, r, ses, "alerts", status, map[string]any{"Title": "Alerts", "Rows": rows, "OK": ok, "Bad": bad})
}

func (s *Server) alertsPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	switch r.FormValue("action") {
	case "add":
		name, u := strings.TrimSpace(r.FormValue("name")), strings.TrimSpace(r.FormValue("url"))
		if !nameRe.MatchString(name) || u == "" {
			s.renderAlerts(w, r, ses, "", "Give the channel a short name and paste its URL.", 400)
			return
		}
		if err := notify.Validate(u); err != nil {
			s.renderAlerts(w, r, ses, "", "That URL is not valid for the service: "+err.Error(), 400)
			return
		}
		id, err := s.Store.CreateChannel(name)
		if err != nil {
			s.renderAlerts(w, r, ses, "", err.Error(), 500)
			return
		}
		c := store.Channel{ID: id}
		s.Store.SetChannelURL(id, s.Box.Seal([]byte(u), c.AAD()))
		s.Store.Audit(s.actor(ses), "alert-channel-added", name+" ("+notify.Scheme(u)+")")
		err = notify.Send(r.Context(), u, "updmon", "updmon test: this channel works.")
		if err != nil {
			s.renderAlerts(w, r, ses, "", "Saved, but the test message failed: "+err.Error(), 200)
			return
		}
		s.renderAlerts(w, r, ses, "Saved. A test message was sent.", "", 200)
	case "delete":
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		s.Store.DeleteChannel(id)
		s.Store.Audit(s.actor(ses), "alert-channel-removed", strconv.FormatInt(id, 10))
		s.renderAlerts(w, r, ses, "Removed.", "", 200)
	case "test":
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		chans, _ := s.Store.Channels()
		for _, c := range chans {
			if c.ID != id {
				continue
			}
			u, err := s.Box.Open(c.URLSealed, c.AAD())
			if err != nil {
				s.renderAlerts(w, r, ses, "", err.Error(), 500)
				return
			}
			err = notify.Send(r.Context(), string(u), "updmon", "updmon test: this channel works.")
			secrets.Zero(u)
			if err != nil {
				s.renderAlerts(w, r, ses, "", "Test failed: "+err.Error(), 200)
				return
			}
			s.renderAlerts(w, r, ses, "Test message sent to "+c.Name+".", "", 200)
			return
		}
		s.renderAlerts(w, r, ses, "", "No such channel.", 404)
	default:
		redirect(w, r, "/alerts")
	}
}

// ---- history, audit

func (s *Server) history(w http.ResponseWriter, r *http.Request, ses *Sess) {
	rows, _ := s.Store.History(30)
	ts, _ := s.Store.Targets()
	names := map[int64]string{}
	var order []int64
	for _, t := range ts {
		names[t.ID] = t.Name
		order = append(order, t.ID)
	}
	days := map[string]map[int64]store.HistoryRow{}
	var dayList []string
	for _, h := range rows {
		if days[h.Day] == nil {
			days[h.Day] = map[int64]store.HistoryRow{}
			dayList = append(dayList, h.Day)
		}
		days[h.Day][h.TargetID] = h
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dayList)))
	type cell struct {
		Text, Class string
	}
	type line struct {
		Day   string
		Cells []cell
	}
	var table []line
	for _, d := range dayList {
		l := line{Day: d}
		for _, id := range order {
			h, ok := days[d][id]
			switch {
			case !ok:
				l.Cells = append(l.Cells, cell{"-", ""})
			case !h.OK:
				l.Cells = append(l.Cells, cell{"check failed", "bad"})
			case h.Pending > 0 || h.Available != "":
				n := h.Pending
				if h.Available != "" {
					n++
				}
				l.Cells = append(l.Cells, cell{strconv.Itoa(n) + " waiting", "warn"})
			default:
				l.Cells = append(l.Cells, cell{"up to date", "ok"})
			}
		}
		table = append(table, l)
	}
	var heads []string
	for _, id := range order {
		heads = append(heads, names[id])
	}
	s.render(w, r, ses, "history", 200, map[string]any{"Title": "History", "Heads": heads, "Table": table})
}

func (s *Server) auditPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	rows, _ := s.Store.AuditList(300)
	s.render(w, r, ses, "audit", 200, map[string]any{"Title": "Audit log", "Rows": rows})
}

// ---- settings

var hhmm = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)
var weekdays = map[string]bool{"Monday": true, "Tuesday": true, "Wednesday": true, "Thursday": true, "Friday": true, "Saturday": true, "Sunday": true}

func (s *Server) settingsData(ses *Sess, ok, bad string) map[string]any {
	return map[string]any{
		"Title": "Settings", "ScanTime": s.Store.Setting("scan_time", "00:00"), "AlertMode": s.Store.Setting("alert_mode", "daily"),
		"WeeklyDay": s.Store.Setting("weekly_day", "Monday"), "ArmHours": s.Store.Setting("arm_hours", "24"),
		"Second": ses.User.Second, "PushTested": s.Store.Setting("ha_push_tested", "") == "1", "PushAvailable": s.Push != nil && s.Push.Enabled(), "BackupLeft": len(ses.User.BackupHashes),
		"OK": ok, "Bad": bad, "Days": []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"},
		"SSO": strings.HasPrefix(ses.User.Name, "oidc:"),
	}
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.render(w, r, ses, "settings", 200, s.settingsData(ses, flashFrom(r), ""))
}

func (s *Server) settingsPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	show := func(status int, ok, bad string) {
		s.render(w, r, ses, "settings", status, s.settingsData(ses, ok, bad))
	}
	checkPW := func() bool {
		return !strings.HasPrefix(ses.User.Name, "oidc:") && auth.Verify(r.FormValue("current"), ses.User.Salt, ses.User.Hash, auth.Params{MemKiB: ses.User.MemKiB, Time: ses.User.Iters})
	}
	switch r.FormValue("action") {
	case "general":
		t, mode, day := r.FormValue("scan_time"), r.FormValue("alert_mode"), r.FormValue("weekly_day")
		arm, _ := strconv.Atoi(r.FormValue("arm_hours"))
		switch {
		case !hhmm.MatchString(t):
			show(400, "", "Use the form 00:00 for the nightly check time.")
			return
		case mode != "daily" && mode != "weekly":
			show(400, "", "Pick daily or weekly alerts.")
			return
		case !weekdays[day]:
			show(400, "", "Pick a day of the week.")
			return
		case arm < 1 || arm > 72:
			show(400, "", "Unlock window must be between 1 and 72 hours.")
			return
		}
		s.Store.SetSetting("scan_time", t)
		s.Store.SetSetting("alert_mode", mode)
		s.Store.SetSetting("weekly_day", day)
		s.Store.SetSetting("arm_hours", strconv.Itoa(arm))
		s.Store.Audit(s.actor(ses), "settings", fmt.Sprintf("scan %s, alerts %s, unlock window %dh", t, mode, arm))
		redirect(w, r, "/settings"+flashParam("settings"))
	case "password":
		np := r.FormValue("new")
		switch {
		case !checkPW():
			s.Store.Audit(s.actor(ses), "password-change-failed", "wrong current password")
			show(401, "", "The current password is wrong.")
		case auth.CheckPassword(np) != nil:
			show(400, "", auth.CheckPassword(np).Error())
		case np != r.FormValue("confirm"):
			show(400, "", "The two new passwords do not match.")
		default:
			salt, key := auth.Hash(np, auth.Default)
			s.Store.SetUserPassword(ses.User.ID, salt, key, auth.Default.MemKiB, auth.Default.Time)
			s.Store.DeleteUserSessions(ses.User.ID) // sign out everywhere, including here
			s.clearCookie(w)
			s.Store.Audit(s.actor(ses), "password-changed", "all sessions ended")
			redirect(w, r, "/login")
		}
	case "backup":
		if !checkPW() {
			s.Store.Audit(s.actor(ses), "backup-regenerate-failed", "wrong password")
			show(401, "", "The password is wrong.")
			return
		}
		codes, hashes := auth.NewBackupCodes(10)
		s.Store.SetUserBackup(ses.User.ID, hashes)
		s.Store.Audit(s.actor(ses), "backup-codes-regenerated", "")
		s.render(w, r, ses, "backup_codes", 200, map[string]any{"Title": "Your new backup codes", "Codes": codes})
	case "pushtest":
		if s.Push == nil || !s.Push.Enabled() {
			show(400, "", "Phone approval is not configured.")
			return
		}
		if err := s.byUser.Allow("push:" + ses.User.Name); err != nil {
			show(429, "", err.Error())
			return
		}
		s.byUser.Fail("push:" + ses.User.Name)
		ch, err := s.Push.Start(r.Context(), ses.User.Name)
		if err != nil {
			show(502, "", "Could not send the prompt: "+err.Error())
			return
		}
		s.Store.SetSessionExtra(ses.S.ID, "pushtest:"+ch)
		redirect(w, r, "/settings/pushtest")
	case "second":
		v := r.FormValue("second")
		if v != "totp" && !(v == "push" && s.Push != nil && s.Push.Enabled() && s.Store.Setting("ha_push_tested", "") == "1") {
			show(400, "", "Test phone approval first. It stays off until a test prompt has worked.")
			return
		}
		s.Store.SetUserSecond(ses.User.ID, v)
		s.Store.Audit(s.actor(ses), "second-check-changed", v)
		redirect(w, r, "/settings"+flashParam("settings"))
	default:
		redirect(w, r, "/settings")
	}
}

var _ = rand.Reader

// pushTest waits for the test prompt. Only a prompt that was really approved turns phone approval on.
func (s *Server) pushTest(w http.ResponseWriter, r *http.Request, ses *Sess) {
	ch := strings.TrimPrefix(ses.S.Extra, "pushtest:")
	if s.Push == nil || ch == "" || ch == ses.S.Extra {
		redirect(w, r, "/settings")
		return
	}
	switch st := s.Push.Poll(r.Context(), ch); st {
	case "approved":
		s.Store.SetSessionExtra(ses.S.ID, "")
		s.Store.SetSetting("ha_push_tested", "1")
		s.Store.Audit(s.actor(ses), "push-test-ok", "phone approval tested")
		redirect(w, r, "/settings"+flashParam("pushok"))
	case "denied", "expired":
		s.Store.SetSessionExtra(ses.S.ID, "")
		s.render(w, r, ses, "settings", 200, s.settingsData(ses, "", "The test prompt was "+st+". Check the Home Assistant automation and try again."))
	default:
		s.render(w, r, ses, "push_wait", 200, map[string]any{"Title": "Approve the test prompt", "Number": s.Push.Number(ch), "RefreshTo": "/settings/pushtest"})
	}
}
