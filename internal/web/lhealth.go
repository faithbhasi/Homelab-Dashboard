package web

import (
	"fmt"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/runner"
)

// startedAt is when this process started, for the health widget.
var startedAt = time.Now()

// healthRow is one line of the Lighthouse health widget: what it says about Lighthouse itself, not about the
// systems it watches. Tone is ok, warn or bad.
type healthRow struct{ Label, Value, Tone, Hint string }

func (s *Server) healthRows() []healthRow {
	var out []healthRow
	add := func(label, value, tone, hint string) { out = append(out, healthRow{label, value, tone, hint}) }
	add("Version", s.Version, "ok", "")
	add("Started", fmtAgo(startedAt), "ok", "")
	if last := s.Runner.LastScan(); last.IsZero() {
		add("Last check", "not yet", "warn", "Press Check now on the Overview.")
	} else {
		tone := "ok"
		if time.Since(last) > 36*time.Hour {
			tone = "bad"
		}
		add("Last check", fmtAgo(last), tone, "")
	}
	add("Next check", runner.NextRun(time.Now(), s.Store.Setting("scan_time", "00:00")).Format("Mon 15:04"), "ok", "")
	n := 0
	if chans, err := s.Store.Channels(); err == nil {
		n = len(chans)
	}
	if n == 0 {
		add("Alert channels", "none", "warn", "Nobody is told when something needs attention. Add one in Settings, Alerts.")
	} else {
		add("Alert channels", fmt.Sprint(n), "ok", "")
	}
	if u := s.Runner.UndeliveredAlerts(); u > 0 {
		add("Undelivered alerts", fmt.Sprint(u), "bad", "A failed-check alert could not be sent. It is tried again at the next check.")
	}
	if s.Store.Setting("external_url", "") == "" {
		add("Alert links", "off", "warn", "Set the external URL in Settings, General so alerts link to the update dialog.")
	} else {
		add("Alert links", "on", "ok", "")
	}
	if s.busy() {
		add("Working", "a check or job is running", "ok", "")
	}
	return out
}
