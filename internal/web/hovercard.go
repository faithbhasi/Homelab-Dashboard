package web

import (
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/faithbhasi/lighthouse/internal/checks"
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

// hoverFor fills the hover cards of a row of the systems table.
func (s *Server) hoverFor(row *sysRow, next time.Time) {
	id := "h-" + row.Kind + "-" + strings.NewReplacer(":", "-", " ", "_", "/", "_").Replace(row.Sel)
	c := row.C
	mem := ""
	if row.R.MemMax > 0 {
		mem = fmtBytes(row.R.MemUsed) + " of " + fmtBytes(row.R.MemMax)
	}
	up := ""
	if row.R.Uptime > 0 {
		up = fmtUptime(row.R.Uptime)
	}
	switch {
	case row.Kind == "host" && c.Status == "failed":
		n, ok := s.failRun(c.T.ID)
		row.HState = hcd(id+"s", "Last check failed", "When", clock(row.Checked), "Why", c.R.Err, "Last success", firstNonEmpty(ok, "not in the last 30 days"), "Next attempt", next.Format("Mon 15:04"))
		if n > 0 {
			row.HState.Rows = append(row.HState.Rows, HCRow{"In a row", plural(n, "failure", "failures") + " in the nightly checks"})
		}
	case row.Kind == "host":
		inst := ""
		if c.R != nil {
			inst = c.R.Installed
		}
		row.HState = hcd(id+"s", row.StateText, "Last checked", clock(row.Checked), "Next check", next.Format("Mon 15:04"), "Installed", inst, "Memory", mem, "Disk", diskText(row.R), "Up for", up)
	default:
		what := "Details"
		if row.Kind == "container" {
			what = "Image"
		}
		row.HState = hcd(id+"s", row.StateText, what, row.Sub, "Why", row.R.Failed, "Up for", up, "Memory", mem, "Disk", diskText(row.R), "Checked", clock(row.Checked))
	}
	switch {
	case row.Kind == "host" && c.R != nil && row.Pending > 0:
		items := c.R.Pending
		if c.T.Kind == "docker" { // its containers have rows of their own
			items = checks.Packages(items)
		}
		row.HUpd = hcd(id+"u", plural(row.Pending, "update", "updates")+" waiting", "New version", c.R.Available).withItems(items).withFoot("From the " + c.Spec.Title + " check, " + clockWord(row.Checked))
	case len(row.Items) > 0:
		row.HUpd = hcd(id+"u", "Newer image").withItems(row.Items).withFoot("From the registry, " + clockWord(row.Checked))
	case len(row.Issues) > 0:
		row.HUpd = hcd(id+"u", "Could not check for an update").withItems(row.Issues).withFoot(clockWord(row.Checked))
	}
	if row.Patched.IsZero() {
		if row.PatchedBy == "" {
			row.PatchedBy = "Lighthouse has not seen an update of it yet."
		}
		row.HPatch = hcd(id+"p", "Unknown").withFoot(row.PatchedBy)
	} else {
		row.HPatch = hcd(id+"p", row.Patched.Format("Mon 2 Jan 2006, 15:04")).withFoot("How this is known: " + row.PatchedBy + ".")
	}
}

// diskText is what something uses of its disk, or nothing when that is not known.
func diskText(r checks.Resource) string {
	switch {
	case r.DiskUsed == 0:
		return ""
	case r.DiskMax == 0:
		return fmtBytes(r.DiskUsed)
	}
	return fmtBytes(r.DiskUsed) + " of " + fmtBytes(r.DiskMax)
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
