package web

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/faithbhasi/homelab-dashboard/internal/auth"
	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/notify"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

type card struct {
	T       *store.Target
	R       *store.ResultRow
	Spec    Spec
	Status  string // ok, updates, failed, unchecked
	Pending int
	Group   string
	// which resource columns have anything to show, so empty columns are left out
	HasCPU, HasMem, HasDisk, HasUp bool
	Wide                           bool // a wide table: give the card the full row
	Compact                        bool // the person chose a small tile: headline numbers only
	Hidden                         bool
	Initial                        string
	Up, Down                       int // resources running/stopped
	AvgCPU                         float64
	Size                           string
	Every                          string // when this system refreshes, in words
	Checking                       bool   // being checked again after a change: its numbers are about to change
}

// cardGroup is a run of cards under one heading. Systems with no group are shown first.
type cardGroup struct {
	Name  string
	Cards []card
}

func groupCards(cs []card) []cardGroup {
	idx := map[string]int{}
	var out []cardGroup
	for _, c := range cs {
		i, ok := idx[c.Group]
		if !ok {
			i = len(out)
			idx[c.Group] = i
			out = append(out, cardGroup{Name: c.Group})
		}
		out[i].Cards = append(out[i].Cards, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Name == "") != (out[j].Name == "") {
			return out[i].Name == ""
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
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
		c := card{T: t, R: rs[t.ID], Spec: specs[t.Kind], Status: "unchecked", Group: t.Config["group"],
			Size: oneOf(t.Config["tile_size"], tileSizes, "auto"), Hidden: t.Config["tile_hide"] == "1"}
		if r := []rune(c.Spec.Title); len(r) > 0 {
			c.Initial = strings.ToUpper(string(r[:1]))
		}
		if c.R != nil {
			var cpuN int
			for _, x := range c.R.Resources {
				switch x.Status {
				case "running", "online", "ok", "ONLINE":
					c.Up++
				default:
					c.Down++
				}
				if x.CPUPct > 0 {
					c.AvgCPU += x.CPUPct
					cpuN++
				}
				c.HasCPU = c.HasCPU || x.CPUPct > 0
				c.HasMem = c.HasMem || x.MemMax > 0 || x.MemUsed > 0
				c.HasDisk = c.HasDisk || x.DiskMax > 0
				c.HasUp = c.HasUp || x.Uptime > 0
			}
			if m := t.Config["tile_cols"]; m != "" { // the person chose which columns this tile shows
				c.HasCPU = c.HasCPU && metricOn(m, "cpu")
				c.HasMem = c.HasMem && metricOn(m, "mem")
				c.HasDisk = c.HasDisk && metricOn(m, "disk")
				c.HasUp = c.HasUp && metricOn(m, "up")
			}
			n := 0
			for _, b := range []bool{c.HasCPU, c.HasMem, c.HasDisk, c.HasUp} {
				if b {
					n++
				}
			}
			c.Wide = n >= 2
			if c.Size == "wide" {
				c.Wide = true
			} else if c.Size == "compact" {
				c.Wide = false
			}
			if cpuN > 0 {
				c.AvgCPU /= float64(cpuN)
			}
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
		c.Every = everyLabel(int(runner.EveryFor(t, s.Store.Setting("scan_every", "0")).Minutes()), s.Store.Setting("scan_time", "00:00"))
		c.Checking = s.Checking(t.ID)
		c.Compact = c.Size == "compact"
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
	sortCards(cs)
	running := s.busy() // a check, a job or a re-check is under way: keep reloading until all are done
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	b := s.board()
	edit := r.URL.Query().Get("edit") == "1" && q == ""
	locked := s.boardLocked()
	items := s.boardItemsFor(cs, q, b)
	refresh, clock := 0, false
	for i := range items {
		items[i].Edit, items[i].Locked = edit, locked
		if items[i].Kind == "widget" {
			items[i].Widget.CSRF, items[i].Widget.EditMode = ses.S.CSRF, edit
			if items[i].Widget.Type == "syslist" {
				items[i].Widget.SL = s.sysListData(w, r, "sl_", "/", false)
				items[i].Widget.SL["CSRF"] = ses.S.CSRF
			}
			clock = clock || items[i].Widget.Type == "clock"
			if n, _ := strconv.Atoi(items[i].Widget.Opt["refresh"]); n > 0 && (refresh == 0 || n < refresh) {
				refresh = n
			}
		}
	}
	if refresh > 0 && !edit {
		s.kickLive(time.Duration(refresh) * time.Second) // a widget's Refresh option reads live status, not only the page
	}
	w.Header().Set("Cache-Control", "no-store") // a back button must not show the counts from before a check
	data := map[string]any{"B": b, "Items": items, "BoardCols": b.Cols, "Edit": edit, "Locked": locked, "Q": q,
		"Title": "Overview", "Flash": flashFrom(r), "Refresh": running && !edit,
		"RefreshSlow": clock && !running && refresh == 0 && !edit, "RefreshN": map[bool]int{true: 0, false: refresh}[edit],
	}
	if gp, gd, gt := s.guidePending(); gp && !edit {
		data["Guide"], data["GuideDone"], data["GuideTotal"] = true, gd, gt
	}
	if edit {
		data["Defs"], data["Presets"], data["SysOpts"], data["SizeSet"] = widgetDefs, presets, s.sysOptions(), sizeSet
	}
	s.render(w, r, ses, "dashboard", 200, data)
}

func (s *Server) scanAll(w http.ResponseWriter, r *http.Request, ses *Sess) {
	if !s.Runner.StartScanAll(s.actor(ses)) { // the scan is claimed before this returns, so the redirect shows "running"
		redirect(w, r, "/"+flashParam("scan-busy"))
		return
	}
	redirect(w, r, "/"+flashParam("scan-started"))
}

func (s *Server) scanOne(w http.ResponseWriter, r *http.Request, ses *Sess) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if !s.Runner.StartScanOne(s.actor(ses), id) {
		redirect(w, r, "/"+flashParam("scan-busy"))
		return
	}
	redirect(w, r, "/"+flashParam("scan-started"))
}

// ---- systems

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
	Found     *foundList // a Docker host being added: what runs on it, before it is saved
}

func hostOnly(a string) string {
	if h, _, err := net.SplitHostPort(a); err == nil {
		return h
	}
	return strings.Trim(a, "[]")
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
	// Lighthouse usually runs on the Docker host, so the address in the browser is that machine's
	if h := hostOnly(r.Host); spec.Kind == "docker" && net.ParseIP(h) != nil && !net.ParseIP(h).IsLoopback() {
		vals["host_addr"] = h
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
	f.Values["group"] = strings.TrimSpace(r.FormValue("group"))
	if existing != nil { // what other pages keep in here (the update address, the mode, the tile) stays
		for k, v := range existing.Config {
			if _, ok := f.Values[k]; !ok {
				f.Values[k] = v
			}
		}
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
	if !groupRe.MatchString(f.Values["group"]) {
		bad("The group can be up to 24 letters, numbers, spaces or . _ ( ) & ' -")
		return
	}
	for _, fld := range spec.Fields {
		if fld.Required && f.Values[fld.Key] == "" {
			bad(fld.Label + " is required.")
			return
		}
	}
	// turning on power control lets Lighthouse restart and stop things: it needs the password and a fresh code
	if f.Values["control"] == "1" && (existing == nil || existing.Config["control"] != "1") {
		if code, msg := s.guardStrict(r, ses, "control-enable"); code != 0 {
			f.Error = msg
			s.renderSystemForm(w, r, ses, f, code)
			return
		}
		s.Store.Audit(s.actor(ses), "control-enabled", f.Name)
	}
	if spec.Kind == "linux" && f.Values["host_key"] == "" {
		bad("Scan the host key first, so Lighthouse only ever talks to this exact host.")
		return
	}
	if existing == nil && secret == "" && spec.SecretLabel != "" {
		bad(spec.SecretLabel + " is required.")
		return
	}
	if secret != "" {
		if spec.Kind == "linux" {
			if _, err := ssh.ParsePrivateKey([]byte(secret)); err != nil {
				if strings.Contains(err.Error(), "passphrase") {
					bad("That key has a passphrase. Stored read-only keys must not have one: Lighthouse encrypts them itself. Create a dedicated key with -N ''.")
				} else {
					bad("That is not a valid private key: " + err.Error())
				}
				return
			}
		}
	}

	moved := existing != nil && store.CheckMoved(existing.Config, f.Values)
	if moved && existing.SecretSealed != "" && secret == "" {
		bad("The address or key changed, so the saved " + spec.SecretLabel + " is not sent there. Enter it again to save this change.")
		return
	}
	// an update address that came from the old address goes with it, and is read again below
	if existing != nil {
		was := guessAddr(existing)
		now := *existing
		now.Config = f.Values
		pinned := strings.TrimSuffix(strings.Trim(existing.Config["patch_addr"], "[]"), ":22")
		if pinned != "" && (was != guessAddr(&now) || (kind == "linux" && moved)) && (pinned == was || pinned == existing.Config["addr"]) {
			moved = true
			for _, k := range []string{"patch_addr", "patch_host_key", "ssh_cand_key"} {
				delete(f.Values, k)
			}
		}
	}

	picked := r.FormValue("picked") == "1"
	if existing == nil && kind == "docker" && r.FormValue("preview") == "1" && !picked {
		if l, err := s.previewFound(r.Context(), f.Values); err == nil {
			f.Found = l
			s.renderSystemForm(w, r, ses, f, 200)
			return
		} // not reachable: save it and say so, as for every other kind
	}

	var id int64
	var err error
	if existing == nil {
		if id, err = s.Store.CreateTarget(f.Name, kind, f.Values); err != nil {
			bad(err.Error())
			return
		}
		s.Store.Audit(s.actor(ses), "system-added", f.Name+" ("+kind+")")
		if kind == "docker" { // until the owner has seen what runs there
			s.Store.SetSetting(askTilesKey(id), "1")
		}
		go s.captureSSH(id) // remember where to connect for updates, from addresses already known
	} else {
		id = existing.ID
		if err = s.Store.UpdateTarget(id, f.Name, f.Values); err != nil {
			bad(err.Error())
			return
		}
		s.Store.Audit(s.actor(ses), "system-edited", f.Name)
		if moved {
			go s.captureSSH(id)
		}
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
		s.syncItems(r.Context(), t, res)
		if picked && existing == nil {
			s.applyPicks(id, r.Form["page"], r.Form["tile"])
		}
		n := len(res.Pending)
		if res.Available != "" {
			n++
		}
		f.Banner = "Saved. Connected successfully: " + plural(n, "update waiting", "updates waiting") + "."
		for _, nt := range res.Notes {
			f.Banner += " Note: " + nt + "."
		}
	}
	s.Runner.QueueScanOne(s.actor(ses), id) // records the baseline quietly, even if another scan is running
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
		if r.Method != "POST" || r.FormValue("confirm") != "1" {
			s.renderConfirm(w, r, ses, confirmPage{Title: "Remove " + t.Name + "?", Action: "/systems/" + strconv.FormatInt(id, 10) + "/delete", Next: "/systems/" + strconv.FormatInt(id, 10),
				Targets: []string{t.Name}, Lines: []string{"Lighthouse stops watching " + t.Name + " and erases every credential it saved for it.", "Jobs and schedules for it stop working. The machine itself is not touched."}, Button: "Remove " + t.Name}, "", 200)
			return
		}
		if code, msg := s.act(r, ses); code != 0 {
			s.fail(w, r, ses, code, msg)
			return
		}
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
	s.renderAlertsX(w, r, ses, ok, bad, status, nil)
}

// renderAlertsX is renderAlerts with extra page data (the new summary token, shown once).
func (s *Server) renderAlertsX(w http.ResponseWriter, r *http.Request, ses *Sess, ok, bad string, status int, extra map[string]any) {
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
	data := map[string]any{"Title": "Settings", "Tab": "alerts", "Rows": rows, "OK": ok, "Bad": bad,
		"HasSummary": s.Store.Setting(settingSummarySHA, "") != "", "SummaryAt": s.Store.Setting(settingSummaryAt, ""), "ExtURL": s.Store.Setting("external_url", "")}
	for k, v := range extra {
		data[k] = v
	}
	s.render(w, r, ses, "alerts", status, data)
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
		err = notify.Send(r.Context(), u, "Lighthouse", "Lighthouse test: this channel works.")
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
			err = notify.Send(r.Context(), string(u), "Lighthouse", "Lighthouse test: this channel works.")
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
		redirect(w, r, "/settings/alerts")
	}
}

// ---- history, audit

// historyData is the day-by-day table, shown on the Overview.
func (s *Server) historyData(skip map[int64]bool) map[string]any {
	rows, _ := s.Store.History(30)
	ts, _ := s.Store.Targets()
	names := map[int64]string{}
	var order []int64
	for _, t := range ts {
		if skip[t.ID] {
			continue
		}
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
	return map[string]any{"Heads": heads, "Table": table}
}

func (s *Server) auditPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	rows, _ := s.Store.AuditList(300)
	s.render(w, r, ses, "audit", 200, map[string]any{"Title": "Settings", "Tab": "audit", "Rows": rows})
}

// ---- settings

var hhmm = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)
var weekdays = map[string]bool{"Monday": true, "Tuesday": true, "Wednesday": true, "Thursday": true, "Friday": true, "Saturday": true, "Sunday": true}

func (s *Server) settingsData(ses *Sess, ok, bad string) map[string]any {
	d := map[string]any{
		"Title": "Settings", "ScanTime": s.Store.Setting("scan_time", "00:00"), "AlertMode": s.Store.Setting("alert_mode", "daily"),
		"WeeklyDay": s.Store.Setting("weekly_day", "Monday"), "ArmHours": s.Store.Setting("arm_hours", "24"),
		"Second": ses.User.Second, "PushTested": s.Store.Setting("ha_push_tested", "") == "1", "PushAvailable": s.Push != nil && s.Push.Enabled(), "BackupLeft": len(ses.User.BackupHashes),
		"OK": ok, "Bad": bad, "Days": []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"},
		"SSO":    strings.HasPrefix(ses.User.Name, "oidc:"),
		"Themes": themes, "DevAccents": devAccents, "ThemeName": themeName, "Accents": accents, "Densities": densities, "Sizes": sizes, "CornerSet": cornerSet, "AccentNow": s.appearance().Accent,
		"LiveSecs": s.Store.Setting("live_every", "60"), "LiveOpts": liveOpts(s.Store.Setting("live_every", "60")), "KeepOpts": keepOpts, "KeepDays": strconv.Itoa(s.Store.SampleKeepDays()), "HoldDays": s.Store.Setting("hold_days", "7"), "SessionHours": s.Store.Setting("session_hours", "12"),
		"ExternalURL": s.Store.Setting("external_url", ""), "Switches": secActions, "StoreLogins": s.Store.Setting(sched.SettingStoreCred, "0") == "1",
		"About": s.about(), "Registries": s.registryRows(),
	}
	d["EveryOn"], d["EveryN"], d["EveryUnit"] = splitEvery(s.Store.Setting("scan_every", "0"))
	return d
}

type aboutInfo struct {
	DataDir, DBSize, Memory string
	Backups                 []store.BackupInfo
}

func (s *Server) about() aboutInfo {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	a := aboutInfo{DataDir: s.DataDir, Memory: fmtBytes(int64(ms.HeapInuse + ms.StackInuse + ms.MSpanInuse)), Backups: store.ListBackups(filepath.Join(s.DataDir, "backups"))}
	if fi, err := os.Stat(filepath.Join(s.DataDir, "updmon.db")); err == nil {
		a.DBSize = fmtBytes(fi.Size())
	}
	return a
}

// Settings has one page per tab; the sub-navigation links them.
var settingsTabPath = map[string]string{"general": "", "security": "/security", "appearance": "/appearance", "backup": "/backup"}

func settingsTabFor(action string) string {
	switch action {
	case "codes", "session", "signout", "signoutothers", "newtotp", "confirmtotp", "second", "pushtest", "password", "backup":
		return "security"
	case "registryadd", "registrydel":
		return "credentials"
	case "appearance":
		return "appearance"
	case "download":
		return "backup"
	}
	return "general"
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request, ses *Sess) {
	d := s.settingsData(ses, flashFrom(r), "")
	d["Tab"] = "general"
	switch strings.TrimPrefix(r.URL.Path, "/settings") {
	case "/appearance":
		d["Tab"] = "appearance"
	case "/security":
		d["Tab"] = "security"
		s.securityData(d, ses, r.URL.Query().Get("s"))
	case "/backup":
		d["Tab"] = "backup"
	}
	s.render(w, r, ses, "settings", 200, d)
}

func (s *Server) settingsPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	tab := settingsTabFor(r.FormValue("action"))
	back := "/settings" + settingsTabPath[tab]
	if tab == "credentials" {
		back = "/systems/credentials"
	}
	show := func(status int, ok, bad string) {
		d := s.settingsData(ses, ok, bad)
		d["Tab"] = tab
		if tab == "security" {
			s.securityData(d, ses, securitySubFor(r.FormValue("action")))
		}
		if tab == "credentials" {
			d["Title"], d["Rows"], d["Days"] = "Systems", s.credRows(), int(rotateAfter.Hours()/24)
			s.render(w, r, ses, "credentials", status, d)
			return
		}
		s.render(w, r, ses, "settings", status, d)
	}
	switch r.FormValue("action") {
	case "general":
		s.fillGeneral(r)
		t, mode, day := strings.TrimSpace(r.FormValue("scan_time")), r.FormValue("alert_mode"), r.FormValue("weekly_day")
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
		live, hold := formInt(r, "live_every", 60), formInt(r, "hold_days", 7)
		ext := strings.TrimRight(strings.TrimSpace(r.FormValue("external_url")), "/")
		switch {
		case live != 0 && (live < 15 || live > 3600):
			show(400, "", "Refresh usage must be Off or between 15 and 3600 seconds.")
			return
		case r.FormValue("sample_days") != "" && !keepOK(r.FormValue("sample_days")):
			show(400, "", "Keep usage history for 24 hours or 7 days.")
			return
		case hold < 1 || hold > 30:
			show(400, "", "Hold time must be between 1 and 30 days.")
			return
		case !validExternalURL(ext):
			show(400, "", "The external URL must start with http:// or https:// and have no path, for example https://lighthouse.example.net.")
			return
		}
		s.Store.SetSetting("live_every", strconv.Itoa(live))
		if v := r.FormValue("sample_days"); v != "" {
			s.Store.SetSetting("sample_days", v)
		}
		s.Store.SetSetting("hold_days", strconv.Itoa(hold))
		s.Store.SetSetting("external_url", ext)
		every := "0"
		if r.FormValue("refresh") == "every" {
			m, err := parseEvery(r.FormValue("every_n"), r.FormValue("every_unit"))
			if err != nil || m == 0 {
				show(400, "", "Refresh interval: "+orDefault(err, "enter a number."))
				return
			}
			every = strconv.Itoa(m)
		}
		s.Store.SetSetting("scan_every", every)
		s.Store.SetSetting("scan_time", t)
		if c := r.FormValue("clock"); c == "12" || c == "24" {
			s.Store.SetSetting("clock", c)
		}
		s.Store.SetSetting("alert_mode", mode)
		s.Store.SetSetting("weekly_day", day)
		s.Store.SetSetting("arm_hours", strconv.Itoa(arm))
		s.Store.Audit(s.actor(ses), "settings", fmt.Sprintf("scan %s, alerts %s, unlock window %dh", t, mode, arm))
		redirect(w, r, back+flashParam("settings"))
	case "codes":
		s.saveCodes(w, r, ses, show)
	case "session":
		s.saveSessionLimits(w, r, ses, show)
	case "signout", "signoutothers":
		s.signOutDevice(w, r, ses, show)
	case "newtotp":
		s.newTOTP(w, r, ses, show)
	case "confirmtotp":
		s.confirmTOTP(w, r, ses)
	case "noticeok":
		s.Store.SetSetting(settingSecNotice, "0")
		redirect(w, r, localPath(r.FormValue("next"), "/settings/security"))
	case "registryadd":
		if code, msg := s.guard(r, ses, "registry-store", askSaveLogin); code != 0 {
			show(code, "", msg)
			return
		}
		host, user, tok := normaliseRegistry(r.FormValue("host")), strings.TrimSpace(r.FormValue("reg_user")), r.FormValue("reg_secret")
		if !registryHostRe.MatchString(host) || user == "" || tok == "" {
			show(400, "", "Enter the registry (for example ghcr.io or docker.io), the user name, and the access token.")
			return
		}
		sealed := s.Box.Seal([]byte(user+"\x00"+tok), store.CredAAD(registryKey(host)))
		if s.Store.SetCred(registryKey(host), sealed) != nil {
			show(500, "", "The login could not be stored.")
			return
		}
		s.Store.Audit(s.actor(ses), "registry-login-stored", host+" as "+user)
		redirect(w, r, back+flashParam("settings"))
	case "registrydel":
		if code, msg := s.act(r, ses); code != 0 {
			show(code, "", msg)
			return
		}
		host := normaliseRegistry(r.FormValue("host"))
		s.Store.SetCred(registryKey(host), "")
		s.Store.Audit(s.actor(ses), "registry-login-removed", host)
		redirect(w, r, back+flashParam("settings"))
	case "password":
		np := r.FormValue("new")
		switch {
		case strings.HasPrefix(ses.User.Name, "oidc:"):
			show(400, "", "A single sign-on account has no password here.")
		case auth.CheckPassword(np) != nil:
			show(400, "", auth.CheckPassword(np).Error())
		case np != r.FormValue("confirm"):
			show(400, "", "The two new passwords do not match.")
		default:
			if code, msg := s.guardStrict(r, ses, "password-change"); code != 0 {
				show(code, "", msg)
				return
			}
			salt, key := auth.Hash(np, auth.Default)
			s.Store.SetUserPassword(ses.User.ID, salt, key, auth.Default.MemKiB, auth.Default.Time)
			s.Store.DeleteUserSessions(ses.User.ID) // sign out everywhere, including here
			s.clearCookie(w)
			s.Store.Audit(s.actor(ses), "password-changed", "all sessions ended")
			redirect(w, r, "/login")
		}
	case "backup":
		if code, msg := s.guardStrict(r, ses, "backup-codes"); code != 0 {
			show(code, "", msg)
			return
		}
		codes, hashes := auth.NewBackupCodes(10)
		s.Store.SetUserBackup(ses.User.ID, hashes)
		s.Store.Audit(s.actor(ses), "backup-codes-regenerated", "")
		s.render(w, r, ses, "backup_codes", 200, map[string]any{"Title": "Your new backup codes", "Codes": codes})
	case "appearance":
		theme, accent, dens := r.FormValue("theme"), r.FormValue("accent"), r.FormValue("density")
		// "Match my device" is a checkbox; the older form value theme=auto means the same.
		match := r.FormValue("match") == "1" || theme == "auto"
		if theme == "auto" {
			theme = s.appearance().Pick
		}
		devAccent := r.FormValue("devaccent")
		if devAccent == "" {
			devAccent = s.appearance().DevAccent
		}
		brand := strings.TrimSpace(r.FormValue("title"))
		// Text size and corners are optional in the form: an older form that omits them keeps the saved value.
		cur := s.appearance()
		size, corners := r.FormValue("size"), r.FormValue("corners")
		if size == "" {
			size = cur.Size
		}
		if corners == "" {
			corners = cur.Corners
		}
		if brand == "" {
			brand = "Lighthouse"
		}
		navMode, navHover := cur.Nav, cur.NavHover
		if r.FormValue("navset") == "1" {
			navMode, navHover = r.FormValue("nav"), r.FormValue("navhover") == "1"
		}
		switch {
		case oneOf(navMode, navModes, "") == "":
			show(400, "", "Pick one of the listed options.")
			return
		case oneOf(devAccent, devAccents, "") == "" || oneOf(theme, themes, "") == "" || oneOf(accent, accents, "") == "" || oneOf(dens, densities, "") == "" || oneOf(size, sizes, "") == "" || oneOf(corners, cornerSet, "") == "":
			show(400, "", "Pick one of the listed options.")
			return
		case !brandRe.MatchString(brand):
			show(400, "", "The name can be up to 30 letters, numbers, spaces or . _ ( ) & ' -")
			return
		}
		s.Store.SetSetting("ui_theme", theme)
		s.Store.SetSetting("ui_match", map[bool]string{true: "1", false: "0"}[match])
		s.Store.SetSetting("ui_devaccent", devAccent)
		s.Store.SetSetting("ui_accent", accent)
		s.Store.SetSetting("ui_density", dens)
		s.Store.SetSetting("ui_title", brand)
		s.Store.SetSetting("ui_size", size)
		s.Store.SetSetting("ui_corners", corners)
		s.Store.SetSetting("ui_nav", navMode)
		s.Store.SetSetting("ui_nav_hover", map[bool]string{true: "1", false: "0"}[navHover])
		s.Store.Audit(s.actor(ses), "appearance", fmt.Sprintf("%s, %s, %s, %s, %s", theme, accent, dens, size, corners))
		redirect(w, r, back+flashParam("saved"))
	case "download":
		// The snapshot holds every setting and the encrypted credentials. It is written to a private file
		// that is removed straight after.
		if code, msg := s.guardStrict(r, ses, "backup-download"); code != 0 {
			show(code, "", msg)
			return
		}
		p, err := s.Store.BackupTemp(filepath.Join(s.DataDir, "backups"))
		if err != nil {
			show(500, "", "Could not make the snapshot: "+err.Error())
			return
		}
		defer os.Remove(p)
		f, err := os.Open(p)
		if err != nil {
			show(500, "", "Could not read the snapshot: "+err.Error())
			return
		}
		defer f.Close()
		s.Store.Audit(s.actor(ses), "backup-downloaded", "")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+store.BackupName(time.Now())+`"`)
		w.Header().Set("Cache-Control", "no-store")
		io.Copy(w, f)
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
		if code, msg := s.guardStrict(r, ses, "second-check"); code != 0 {
			show(code, "", msg)
			return
		}
		s.Store.SetUserSecond(ses.User.ID, v)
		s.Store.Audit(s.actor(ses), "second-check-changed", v)
		redirect(w, r, back+"?s=account&m="+flashCode("settings"))
	default:
		redirect(w, r, back)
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
		redirect(w, r, "/settings/security?s=account&m="+flashCode("pushok"))
	case "denied", "expired":
		s.Store.SetSessionExtra(ses.S.ID, "")
		d := s.settingsData(ses, "", "The test prompt was "+st+". Check the Home Assistant automation and try again.")
		d["Tab"] = "security"
		s.securityData(d, ses, "account")
		s.render(w, r, ses, "settings", 200, d)
	default:
		s.render(w, r, ses, "push_wait", 200, map[string]any{"Title": "Approve the test prompt", "Number": s.Push.Number(ch), "RefreshTo": "/settings/pushtest"})
	}
}

// formInt reads a whole number from a form, or def when the field is absent. Junk gives -1 so validation fails.
func formInt(r *http.Request, name string, def int) int {
	v := strings.TrimSpace(r.FormValue(name))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return -1
	}
	return n
}

// validExternalURL accepts an empty value or an http(s) origin with no path, query or login.
func validExternalURL(v string) bool {
	if v == "" {
		return true
	}
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.Path == "" && u.RawQuery == "" && u.User == nil && u.Fragment == ""
}

// holdDays is the default time an armed task keeps its typed login in memory.
func (s *Server) holdDays() int {
	n, err := strconv.Atoi(s.Store.Setting("hold_days", "7"))
	if err != nil || n < 1 || n > 30 {
		return 7
	}
	return n
}

// generalGroups are the cards of the General tab. Each card saves on its own: the group field says which one was
// sent, and the fields of the others are filled in from what is stored, so one card never changes another.
var generalGroups = map[string][]string{
	"refresh": {"refresh", "every_n", "every_unit", "scan_time", "clock"},
	"alerts":  {"alert_mode", "weekly_day"},
	"limits":  {"live_every", "sample_days", "arm_hours", "hold_days"},
	"url":     {"external_url"},
}

func (s *Server) fillGeneral(r *http.Request) {
	r.ParseForm()
	g := r.FormValue("group")
	if g == "" {
		return // the old single form sends everything
	}
	mine := map[string]bool{}
	for _, f := range generalGroups[g] {
		mine[f] = true
	}
	cur := map[string]string{
		"scan_time": s.Store.Setting("scan_time", "00:00"), "clock": s.Store.Setting("clock", "24"), "alert_mode": s.Store.Setting("alert_mode", "daily"),
		"weekly_day": s.Store.Setting("weekly_day", "Monday"), "arm_hours": s.Store.Setting("arm_hours", "24"), "live_every": s.Store.Setting("live_every", "60"), "sample_days": s.Store.Setting("sample_days", "1"),
		"hold_days": s.Store.Setting("hold_days", "7"), "external_url": s.Store.Setting("external_url", ""),
	}
	if on, n, unit := splitEvery(s.Store.Setting("scan_every", "0")); on {
		cur["refresh"], cur["every_n"], cur["every_unit"] = "every", strconv.Itoa(n), unit
	} else {
		cur["refresh"] = "daily"
	}
	for k, v := range cur {
		if !mine[k] {
			r.Form.Set(k, v)
		}
	}
}
