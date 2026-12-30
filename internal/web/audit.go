package web

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

// The audit log, by day. The page opens with the last 7 days; everything older is loaded when it is opened.

type auditGroup struct {
	Label    string
	From, To time.Time // To is the first moment after it
}

// auditGroups divides the days that are kept, so that every date is in exactly one group: the last 7 days, then the
// weeks (Monday first) up to three back, then calendar months.
func auditGroups(now time.Time, days int) []auditGroup {
	day := func(back int) time.Time { // midnight, on days of 23 and 25 hours too
		return time.Date(now.Year(), now.Month(), now.Day()-back, 0, 0, 0, 0, now.Location())
	}
	gs := []auditGroup{{"Last 7 days", day(6), day(-1)}}
	mon := (int(now.Weekday()) + 6) % 7 // days since Monday
	for i := 7; i <= days+1; i++ {
		d := day(i)
		weeks := (i - mon + 6) / 7
		months := (now.Year()-d.Year())*12 + int(now.Month()) - int(d.Month())
		var l string
		switch {
		case weeks <= 1:
			l = "Last week"
		case weeks <= 3:
			l = strconv.Itoa(weeks) + " weeks ago"
		case months == 0:
			l = "Earlier this month"
		case months == 1:
			l = "Last month"
		default:
			l = strconv.Itoa(months) + " months ago"
		}
		if g := &gs[len(gs)-1]; g.Label == l {
			g.From = d
		} else {
			gs = append(gs, auditGroup{l, d, day(i - 1)})
		}
	}
	return gs
}

var auditFilters = []struct{ Key, Label string }{{"all", "All"}, {"checks", "Checks"}, {"updates", "Updates"}, {"signins", "Sign-ins"}, {"changes", "Changes"}, {"failed", "Failed"}}

type auditDay struct {
	Label, Date, Sum string
}

type auditEntry struct {
	TS        time.Time
	Who, What string
	Detail    string
	Failed    bool
	Systems   []store.CheckSys
	Times     []string // when each of the checks folded into this line ran
}

func (s *Server) auditPage(w http.ResponseWriter, r *http.Request, ses *Sess) {
	s.renderAudit(w, r, ses, 200, "")
}

// auditKeepPost sets how long the log is kept and removes what is older at once. A shorter time erases what
// happened, so it needs a code.
func (s *Server) auditKeepPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	was, k := s.Store.AuditKeep(), store.Keep{N: formInt(r, "keep_n", 0), Unit: r.FormValue("keep_unit")}
	if !k.Valid() {
		s.renderAudit(w, r, ses, 400, "Keep the log for at least 1 hour and at most 10 years.")
		return
	}
	guard := func() (int, string) { return s.guard(r, ses, "audit-keep") }
	if k.Time() < was.Time() {
		guard = func() (int, string) { return s.guardStrict(r, ses, "audit-keep") }
	}
	if code, msg := guard(); code != 0 {
		s.renderAudit(w, r, ses, code, msg)
		return
	}
	s.Store.SetSetting("audit_keep", k.String())
	s.Store.Prune(time.Now())
	s.Store.Audit(s.actor(ses), "audit-keep", k.String()+", was "+was.String())
	redirect(w, r, "/settings/audit"+flashParam("settings"))
}

func (s *Server) renderAudit(w http.ResponseWriter, r *http.Request, ses *Sess, status int, bad string) {
	now := time.Now()
	q := r.URL.Query()
	f := q.Get("f")
	if !slices.ContainsFunc(auditFilters, func(x struct{ Key, Label string }) bool { return x.Key == f }) {
		f = "all"
	}
	d := map[string]any{"Title": "Settings", "Tab": "audit", "F": f, "Filters": auditFilters, "Bad": bad, "Flash": flashFrom(r), "Keep": s.Store.AuditKeep(), "Units": store.KeepUnits}
	from, err1 := time.ParseInLocation("2006-01-02", q.Get("from"), time.Local)
	to, err2 := time.ParseInLocation("2006-01-02", q.Get("to"), time.Local)
	switch {
	case err1 != nil || err2 != nil: // the page itself
		gs := auditGroups(now, max(7, int(s.Store.AuditKeep().Time().Hours()/24)))
		d["Week"] = s.auditDays(gs[0].From, gs[0].To, f, now)
		var older []auditGroup
		for _, g := range gs[1:] {
			if s.Store.AuditAny(g.From, g.To) {
				g.To = g.To.AddDate(0, 0, -1) // its last day
				older = append(older, g)
			}
		}
		d["Older"] = older
	case from.Equal(to):
		d["Part"], d["Label"], d["Entries"] = true, dayLabel(from, now), auditEntries(s.auditOf(from, from.AddDate(0, 0, 1), f))
	default:
		if to.Sub(from) > 40*24*time.Hour { // a group is a month at most
			from = to.AddDate(0, 0, -40)
		}
		d["Part"], d["Days"] = true, s.auditDays(from, to.AddDate(0, 0, 1), f, now)
	}
	s.render(w, r, ses, "audit", status, d)
}

func (s *Server) auditOf(from, to time.Time, f string) (out []store.AuditRow) {
	rows, _ := s.Store.AuditBetween(from, to)
	for _, a := range rows {
		_, kind, failed := auditWords(a.Action)
		failed = failed || checkFailed(a)
		if f == "all" || f == kind || f == "failed" && failed {
			out = append(out, a)
		}
	}
	return out
}

// auditDays is one line for each day with entries, newest first.
func (s *Server) auditDays(from, to time.Time, f string, now time.Time) (out []auditDay) {
	rows := s.auditOf(from, to, f)
	for len(rows) > 0 {
		day := rows[0].TS.Format("2006-01-02")
		n := 0
		for n < len(rows) && rows[n].TS.Format("2006-01-02") == day {
			n++
		}
		out = append(out, auditDay{dayLabel(rows[0].TS, now), day, daySummary(rows[:n])})
		rows = rows[n:]
	}
	return out
}

func dayLabel(d, now time.Time) string {
	switch d.Format("2006-01-02") {
	case now.Format("2006-01-02"):
		return "Today"
	case now.AddDate(0, 0, -1).Format("2006-01-02"):
		return "Yesterday"
	}
	if d.Year() != now.Year() {
		return d.Format("Monday 2 January 2006")
	}
	return d.Format("Monday 2 January")
}

func daySummary(rows []store.AuditRow) string {
	n := map[string]int{}
	for _, a := range rows {
		_, kind, failed := auditWords(a.Action)
		if failed || checkFailed(a) {
			n["failed"]++
		}
		switch {
		case a.Action == "job-run" && strings.HasPrefix(a.Detail, "Update"):
			n["update"]++
		case a.Action == "job-run":
			n["other job"]++
		case kind == "checks":
			n["check"]++
		case a.Action == "login":
			n["sign-in"]++
		case kind == "changes":
			n["change"]++
		}
	}
	var parts []string
	for _, k := range []string{"check", "update", "other job", "sign-in", "change"} {
		if n[k] > 0 {
			parts = append(parts, plural(n[k], k, k+"s"))
		}
	}
	if n["failed"] > 0 {
		parts = append(parts, strconv.Itoa(n["failed"])+" failed")
	}
	if len(parts) == 0 {
		return plural(len(rows), "entry", "entries")
	}
	return strings.Join(parts, ", ")
}

// checkFailed: a check that did not reach every system. Rows from before each system was recorded have only totals.
func checkFailed(a store.AuditRow) bool {
	if a.Action != "scan" {
		return false
	}
	if a.Check == nil {
		return !strings.Contains(a.Detail, " 0 failed")
	}
	return a.Check.State != "" || slices.ContainsFunc(a.Check.Systems, func(x store.CheckSys) bool { return x.Err != "" })
}

func auditEntries(rows []store.AuditRow) (out []auditEntry) {
	quiet := func(a store.AuditRow) bool {
		return a.Action == "scan" && a.Actor == "schedule" && !checkFailed(a) && strings.HasSuffix(a.Detail, " 0 new")
	}
	n, first, times := 0, time.Time{}, []string{}
	for _, a := range rows {
		if quiet(a) {
			n, first, times = n+1, a.TS, append(times, a.TS.Format("15:04"))
		}
	}
	folded := false
	for _, a := range rows {
		what, _, failed := auditWords(a.Action)
		e := auditEntry{TS: a.TS, Who: auditWho(a.Actor), What: what, Detail: a.Detail, Failed: failed || checkFailed(a)}
		switch {
		case n > 1 && quiet(a):
			if folded {
				continue
			}
			folded = true
			e.What, e.Detail = fmt.Sprintf("Checked %d times, nothing new", n), "since "+first.Format("15:04")
			e.Times = times
		case a.Check != nil:
			e.What, e.Detail = checkWords(a.Check, a.Detail)
			e.Systems = a.Check.Systems
		}
		out = append(out, e)
	}
	return out
}

func checkWords(c *store.CheckRun, why string) (what, detail string) {
	found, failed := 0, 0
	for _, x := range c.Systems {
		found += x.Found
		if x.Err != "" {
			failed++
		}
	}
	switch c.State {
	case "skipped":
		return "Skipped a check for updates", why
	case "stopped":
		if len(c.Systems) == 0 {
			return "A check for updates did not finish", why
		}
		return "A check for updates did not finish", "stopped before every system was checked"
	}
	detail = plural(found, "update waiting", "updates waiting")
	if c.New > 0 {
		detail += ", " + strconv.Itoa(c.New) + " new"
	}
	if failed > 0 {
		detail += ", " + strconv.Itoa(failed) + " failed"
	}
	return "Checked " + plural(len(c.Systems), "system", "systems") + " in " + max(time.Duration(c.Ms)*time.Millisecond, time.Second).Round(time.Second).String(), detail
}

func auditWho(actor string) string {
	switch {
	case actor == "schedule":
		return "On schedule"
	case actor == "system" || actor == "":
		return "Lighthouse"
	case strings.HasPrefix(actor, "schedule:"):
		return "Schedule " + strings.TrimSpace(strings.TrimPrefix(actor, "schedule:"))
	}
	return sentence(strings.TrimPrefix(actor, "oidc:"))
}

// auditText is the plain words for each action. The names are stored, so an old one stays here for a year after it is
// no longer written.
var auditText = map[string]string{
	"scan":      "Checked for updates",
	"job-armed": "Armed", "job-cancelled": "Cancelled", "job-run": "Started", "job-done": "Finished", "job-failed": "Failed", "job-skipped": "Skipped",
	"job-rolled-back": "Put the previous version back", "job-rollback": "Started putting the previous version back", "job-rollback-failed": "Could not put the previous version back",
	"update-preview": "Prepared an update", "update-now": "Confirmed an update", "update-at": "Armed an update for a time", "update-window": "Put an update on a schedule", "patch-cancelled": "Cancelled an update on the machine",
	"task-run": "Started now", "task-run-failed": "Could not start", "task-skipped": "Skipped a scheduled job", "script-run": "Ran a script",
	"task-create": "Made a schedule", "task-delete": "Removed a schedule", "task-pause": "Paused a schedule", "task-resume": "Resumed a schedule", "task-arm": "Armed a schedule",
	"task-storage-on": "Turned on saving every schedule's login", "task-storage-off": "Turned off saving every schedule's login, and erased the saved ones",
	"login": "Signed in", "logout": "Signed out", "login-failed": "Sign-in failed", "lockout": "Locked out", "second-check-failed": "Second sign-in step failed", "sso-failed": "Single sign-on failed",
	"push-prompt": "Sent a sign-in approval to the phone", "push-denied": "Sign-in approval refused", "push-failed": "Sign-in approval failed", "push-test-ok": "Tested phone approval", "device-signout": "Signed a device out",
	"reauth": "Confirmed with the identity provider", "reauth-failed": "Identity provider did not confirm",
	"password-changed": "Changed the password", "totp-changed": "Set up a new authenticator", "totp-enrolled": "Set up the authenticator", "backup-codes-regenerated": "Made new backup codes", "second-check-changed": "Changed the second sign-in step",
	"security-switches": "Changed when a code is asked", "session-limits": "Changed the sign-out times", "audit-keep": "Changed how long this log is kept", "setup": "Set up Lighthouse",
	"system-added": "Added a system", "system-edited": "Changed a system", "system-removed": "Removed a system", "access-saved": "Saved access", "control-enabled": "Allowed power actions", "notify-only": "Changed Notify only",
	"credential-tested": "Tested a check login", "credential-rotated": "Replaced a check login", "credential-forgotten": "Forgot a check login",
	"ssh-login-stored": "Saved an update login", "ssh-login-removed": "Forgot an update login", "ssh-login-tested": "Tested an update login", "login-forgotten": "Forgot saved logins", "helper-installed": "Installed the update helper",
	"snapshot-token-stored": "Saved a snapshot token", "snapshot-token-removed": "Forgot a snapshot token", "registry-login-stored": "Saved a registry login", "registry-login-removed": "Forgot a registry login",
	"summary-token-made": "Made the summary token", "summary-token-revoked": "Removed the summary token",
	"policy-change": "Changed how something is updated", "window-saved": "Saved an update window", "window-off": "Turned off an update window", "window-sync-failed": "Could not set an update window",
	"script-save": "Saved a script", "script-delete": "Removed a script",
	"settings": "Changed the settings", "appearance": "Changed the appearance", "board-settings": "Changed the overview", "board-layout": "Changed the overview layout", "board-layout-reset": "Reset the overview layout", "board-preset": "Used a ready-made layout",
	"layout-export": "Downloaded the layout", "layout-import": "Loaded a layout", "backup-downloaded": "Downloaded a backup", "backup-restored": "Restored a backup", "backup-unverified": "Backup without a valid signature",
	"apps-edited": "Changed the apps", "apps-reordered": "Reordered the apps", "tiles-chosen": "Chose the app tiles", "item-edited": "Changed something found", "item-removed": "Removed something found", "runs-on": "Changed what runs where",
	"logo-added": "Added a logo", "logo-removed": "Removed a logo", "widget-added": "Added a widget", "widget-duplicated": "Copied a widget", "widget-removed": "Removed a widget", "widget-settings": "Changed a widget", "widgets-edited": "Changed the widgets",
	"state-started": "Started", "state-stopped": "Stopped", "state-crashed": "Failed", "state-down": "Stopped answering", "state-up": "Answers again",
	"alerts-changed": "Changed what alerts are sent", "alert-channel-added": "Added an alert channel", "alert-channel-removed": "Removed an alert channel", "alert-failed": "Could not send an alert", "view-saved": "Saved a view",
}

var powerWords = map[string]string{"start": "Started", "stop": "Stopped", "restart": "Restarted", "reboot": "Restarted", "shutdown": "Shut down"}

// auditWords is the plain words for a stored action name, the filter it falls under, and whether it went wrong.
func auditWords(action string) (text, kind string, failed bool) {
	failed = strings.HasSuffix(action, "-failed") || strings.HasSuffix(action, "-denied") || action == "lockout" || action == "job-rolled-back" || action == "state-crashed" || action == "state-down"
	head, _, _ := strings.Cut(action, "-")
	switch head {
	case "scan":
		kind = "checks"
	case "job", "update", "patch", "guest", "container", "host", "state":
		kind = "updates"
	case "login", "logout", "lockout", "push", "reauth", "sso", "second", "device":
		kind = "signins"
	default:
		kind = "changes"
	}
	switch action {
	case "task-run", "task-run-failed", "task-skipped", "script-run":
		kind = "updates"
	case "login-forgotten", "second-check-changed", "push-test-ok":
		kind = "changes"
	}
	if text = auditText[action]; text != "" {
		return
	}
	if base, ok := strings.CutSuffix(action, "-denied"); ok {
		if t := auditText[base]; t != "" {
			return "Refused, wrong password or code: " + strings.ToLower(t[:1]) + t[1:], kind, true
		}
		return "Refused: " + strings.ReplaceAll(base, "-", " "), kind, true
	}
	verb, bad := strings.CutSuffix(strings.TrimPrefix(action, head+"-"), "-failed")
	if w := powerWords[verb]; w != "" && (head == "guest" || head == "container" || head == "host") {
		thing := map[string]string{"guest": "a VM or LXC", "container": "a container", "host": "a machine"}[head]
		if bad {
			return "Could not " + strings.Replace(verb, "shutdown", "shut down", 1) + " " + thing, kind, true
		}
		return w + " " + thing, kind, false
	}
	return sentence(strings.ReplaceAll(action, "-", " ")), kind, failed
}
