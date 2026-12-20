package web

import (
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
)

// HC is the content of one hover card. The markup and the CSS are shared (template "hcard" and the
// .hc/.hcard rules in style.css), so a page only says what to show:
//
//	<span class="hc" tabindex="0" aria-describedby="h1">…the dot or pill…{{template "hcard" .Hov}}</span>
//
// The card opens on :hover and :focus-within (a tap focuses it on a touch screen). It repeats what the
// page can also show elsewhere: nothing is only available on hover.
type HC struct {
	ID, Title string
	Rows      []HCRow
	Items     []string
	More      int
	Foot      string
}

type HCRow struct{ K, V string }

// hcd builds a card from key, value pairs. A pair with an empty value is left out.
func hcd(id, title string, kv ...string) HC {
	h := HC{ID: id, Title: title}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			h.Rows = append(h.Rows, HCRow{kv[i], kv[i+1]})
		}
	}
	return h
}

// withItems adds the first five items and a "+N more".
func (h HC) withItems(items []string) HC {
	if len(items) > 5 {
		h.More = len(items) - 5
		items = items[:5]
	}
	h.Items = items
	return h
}

func (h HC) withFoot(f string) HC { h.Foot = f; return h }

func clock(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	if time.Since(t) < 20*time.Hour {
		return t.Format("15:04")
	}
	return t.Format("Mon 2 Jan 15:04")
}

// modeAllows is what each update mode lets Lighthouse do. It is shown on the mode badge.
var modeAllows = map[string]string{
	"notify":    "Tells you when an update is waiting. Never installs anything.",
	"manual":    "You press Update now. Nothing runs by itself.",
	"armed":     "One update job is armed to start at a time you chose, using a credential held in memory.",
	"scheduled": "Updates run on a schedule you set, using a credential you chose to keep.",
}

// failRun counts the failed checks in a row, newest first, and when the last good one was.
func (s *Server) failRun(id int64) (inARow int, lastOK string) {
	rows, _ := s.Store.History(30)
	counting := true
	for _, h := range rows { // newest day first
		if h.TargetID != id {
			continue
		}
		if h.OK {
			counting = false
			if lastOK == "" {
				if d, err := time.Parse("2006-01-02", h.Day); err == nil {
					lastOK = d.Format("Mon 2 Jan")
				}
			}
			break
		}
		if counting {
			inARow++
		}
	}
	return
}

// hoverFor fills the three hover cards of a Systems row.
func (s *Server) hoverFor(row *sysRow, c *card, res *checks.Resource, issues, items []string, next time.Time) {
	id := "h-" + row.Kind + "-" + strings.NewReplacer(":", "-", " ", "_", "/", "_").Replace(row.Sel)
	row.HState = hcd(id+"s", row.Name)
	switch {
	case row.Kind == "host" && c.Status == "failed":
		n, ok := s.failRun(c.T.ID)
		h := hcd(id+"s", "Last check failed", "When", clock(row.Checked), "Why", c.R.Err, "Last success", firstNonEmpty(ok, "not in the last 30 days"), "Next attempt", next.Format("Mon 15:04"))
		if n > 0 {
			h.Rows = append(h.Rows, HCRow{"In a row", plural(n, "failure", "failures") + " in the nightly checks"})
		}
		row.HState = h
	case row.Kind == "host":
		inst := ""
		if c.R != nil {
			inst = c.R.Installed
		}
		row.HState = hcd(id+"s", row.StateText, "Last checked", clock(row.Checked), "Next check", next.Format("Mon 15:04"), "Installed", inst, "Runs", c.Every)
	case res != nil:
		digest := "current"
		switch {
		case len(items) > 0:
			digest = "a newer image is available"
		case len(issues) > 0:
			digest = "could not check: " + issues[0]
		case row.UpdKind == "local":
			digest = "built locally, not checked"
		case row.UpdKind == "":
			digest = ""
		}
		up := ""
		if res.Uptime > 0 {
			up = fmtUptime(res.Uptime)
		}
		cpu, mem := "", ""
		if res.CPUPct > 0 {
			cpu = fmtPct(res.CPUPct)
		}
		if res.MemMax > 0 {
			mem = fmtBytes(res.MemUsed) + " of " + fmtBytes(res.MemMax)
		}
		kind := "Image"
		if row.Kind != "container" {
			kind = "Details"
		}
		row.HState = hcd(id+"s", row.Name, "State", res.Status, kind, res.Detail, "Image status", map[bool]string{true: digest, false: ""}[row.Kind == "container"], "Up for", up, "CPU", cpu, "Memory", mem, "Checked", clock(row.Checked))
	}
	if row.Pending > 0 || row.UpdKind == "failed" {
		switch {
		case row.Kind == "host" && c.R != nil && len(c.R.Pending) > 0:
			row.HUpd = hcd(id+"u", plural(row.Pending, "update", "updates")+" waiting").withItems(c.R.Pending).withFoot("From the " + c.Spec.Title + " check, " + clockWord(row.Checked))
		case len(items) > 0:
			row.HUpd = hcd(id+"u", "Newer image").withItems(items).withFoot("From the registry, " + clockWord(row.Checked))
		case len(issues) > 0:
			row.HUpd = hcd(id+"u", "Could not check for an update").withItems(issues).withFoot(clockWord(row.Checked))
		}
	}
	if row.Kind == "host" {
		row.HMode = hcd(id+"m", row.ModeLabel, "Allows", modeAllows[row.Mode])
	}
}

func clockWord(t time.Time) string {
	if t.IsZero() {
		return "not checked yet"
	}
	return "checked " + fmtAgo(t)
}

var uidN atomic.Int64

// uid gives each hover card on a page its own id.
func uid() string { return "u" + strconv.FormatInt(uidN.Add(1), 10) }

// sq is the hover card of a history square: the date, then the result ("2026-12-20: 3 waiting").
func sq(id, title string) HC {
	day, res, ok := strings.Cut(title, ": ")
	if !ok {
		return hcd(id, title)
	}
	return hcd(id, day, "Result", res)
}
