package web

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/patch"
	"github.com/faithbhasi/homelab-dashboard/internal/sched"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
)

const restartNote = "reboot required" // what the check of a Debian or Ubuntu system writes too

func restartKey(tid int64) string { return store.RestartPrefix + strconv.FormatInt(tid, 10) }

func bootKey(tid int64) string { return store.BootPrefix + strconv.FormatInt(tid, 10) }

var dfRow = regexp.MustCompile(`(?m)\s(\d+%|-)\s+/\S*\s*$`)

// readHost asks a Docker host whether it waits for a restart, how long it is up, which system updates wait and when the last ones were installed, with
// its saved update login. The owner allowed these reads on 2026-12-29 and 2026-12-30; a check does nothing else with that login. df is used
// because the restricted SSH key already allows it: it prints a row for each path that is there.
func (s *Server) readHost(ctx context.Context, t *store.Target, res *checks.Result) {
	if t.Kind != "docker" || s.Store.Cred(sched.SSHCredKey(t.ID)) == "" || s.Store.Setting(restartKey(t.ID), "") == "refused" {
		return // a refused login is not tried again until it is saved again, or the machine may lock Lighthouse out
	}
	found, boot := "unknown", ""
	defer func() { s.Store.SetSetting(restartKey(t.ID), found); s.Store.SetSetting(bootKey(t.ID), boot) }()
	addr, hk, err := sched.SSHEndpoint(t)
	if err != nil {
		return
	}
	cred, err := s.storedLogin(t.ID)
	if err != nil {
		return
	}
	defer zeroCred(&cred)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ex, err := s.Sched.Dial(ctx, addr, hk, cred)
	if err != nil {
		if strings.HasPrefix(sched.Plain(err), "login refused") {
			found = "refused"
			return
		}
		s.keepPackages(t, res)
		return
	}
	defer ex.Close()
	out, err := patch.Run(ctx, ex, false, "df", "-Pk", "/", "/etc/debian_version", "/run/reboot-required")
	switch rows := len(dfRow.FindAllString(out, -1)); {
	case err == nil && rows == 3:
		found = "yes"
	case err != nil && rows == 2:
		found = "no"
	}
	// tail is allowed by the restricted SSH key too. The start is kept, not the uptime: that grows until the next check
	if out, err := patch.Run(ctx, ex, false, "tail", "-n", "1", "/proc/uptime"); err == nil {
		up, _, _ := strings.Cut(out, ".")
		if n, err := strconv.ParseInt(up, 10, 64); err == nil && n > 0 {
			boot = strconv.FormatInt(time.Now().Unix()-n, 10)
		}
	}
	if found == "unknown" { // not Debian or Ubuntu, or it stopped answering
		if ctx.Err() != nil {
			s.keepPackages(t, res)
		}
		return
	}
	// a restricted SSH key refuses this one, and then only updates made by Lighthouse have a date
	if out, err := patch.Run(ctx, ex, false, "sh", "-c", checks.AptHistory); err == nil {
		res.Patched = checks.HistoryTime(out)
	}
	// shortcut: apt answers from the lists the machine fetched last, run apt-get update first if they turn out too old
	out, err = patch.Run(ctx, ex, false, "env", "LC_ALL=C", "apt", "list", "--upgradable")
	switch {
	case err == nil:
		res.Pending = append(res.Pending, checks.ParseAptList(out)...)
	case ctx.Err() != nil:
		s.keepPackages(t, res)
	case strings.Contains(out, "refused"):
		res.Notes = append(res.Notes, "Could not read which system updates wait: the restricted SSH key does not allow it yet. Copy lighthouse-ssh-gate to the machine again, from its update settings.")
	default:
		res.Notes = append(res.Notes, "Could not read which system updates wait: "+sched.Plain(err))
	}
}

// keepPackages repeats the system updates of the last check when the machine did not answer this time, so they are
// neither gone nor new again at the next one.
func (s *Server) keepPackages(t *store.Target, res *checks.Result) {
	rs, _ := s.Store.Results()
	if r := rs[t.ID]; r != nil {
		res.Pending = append(res.Pending, checks.Packages(r.Pending)...)
	}
}

// restartText is the line about a restart in the details of a system.
func (s *Server) restartText(c *card) string {
	if c.R == nil {
		return "Not known. Not checked yet."
	}
	if slices.Contains(c.R.Notes, restartNote) {
		return "Needed"
	}
	switch c.T.Kind {
	case "linux":
		if c.R.OK {
			return "Not needed"
		}
		return "Not known. The last check failed."
	case "docker":
		if s.Store.Cred(sched.SSHCredKey(c.T.ID)) == "" {
			return "Not known. To see it and the system updates that wait, save an update login under Credentials."
		}
		switch s.Store.Setting(restartKey(c.T.ID), "") {
		case "no":
			return "Not needed"
		case "refused":
			return "Not known. The machine refused the saved update login. Save it again under Credentials."
		case "":
			return "Not known. It is read at the next check."
		}
		return "Not known. The machine did not answer over SSH, or is not Debian or Ubuntu."
	}
	return "Not known. " + c.Spec.Title + " does not tell Lighthouse."
}
