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

const hostUnreadNote = "Could not read which system updates wait"

func restartKey(tid int64) string { return store.RestartPrefix + strconv.FormatInt(tid, 10) }

var dfRow = regexp.MustCompile(`(?m)\s(\d+%|-)\s+/\S*\s*$`)

// readHost asks a Docker host whether it waits for a restart and which system updates wait, with its saved update login.
// The owner allowed these two reads on 2026-12-29 and 2026-12-30; a check does nothing else with that login. df is used
// because the restricted SSH key already allows it: it prints a row for each path that is there.
func (s *Server) readHost(ctx context.Context, t *store.Target, res *checks.Result) {
	if t.Kind != "docker" || s.Store.Cred(sched.SSHCredKey(t.ID)) == "" || s.Store.Setting(restartKey(t.ID), "") == "refused" {
		return // a refused login is not tried again until it is saved again, or the machine may lock Lighthouse out
	}
	found := "unknown"
	defer func() { s.Store.SetSetting(restartKey(t.ID), found) }()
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
	if found == "unknown" { // not Debian or Ubuntu, or it stopped answering
		if ctx.Err() != nil {
			s.keepPackages(t, res)
		}
		return
	}
	// shortcut: apt answers from the lists the machine fetched last, run apt-get update first if they turn out too old
	out, err = patch.Run(ctx, ex, false, "env", "LC_ALL=C", "apt", "list", "--upgradable")
	switch {
	case err == nil:
		res.Pending = append(res.Pending, checks.ParseAptList(out)...)
	case ctx.Err() != nil:
		s.keepPackages(t, res)
	case strings.Contains(out, "refused"):
		res.Notes = append(res.Notes, hostUnreadNote+": the restricted SSH key does not allow it yet. Copy lighthouse-ssh-gate to the machine again, from its update settings.")
	default:
		res.Notes = append(res.Notes, hostUnreadNote+": "+sched.Plain(err))
	}
}

// hostUnread says that the last check of a Docker host saw its containers only: "up to date" would be a guess about
// the machine. Without a saved login, or when the machine did not let Lighthouse in, readHost learned nothing.
func (s *Server) hostUnread(c *card) bool {
	if c.T.Kind != "docker" || c.R == nil || !c.R.OK {
		return false
	}
	if r := s.Store.Setting(restartKey(c.T.ID), ""); s.Store.Cred(sched.SSHCredKey(c.T.ID)) == "" || (r != "yes" && r != "no") {
		return true
	}
	return slices.ContainsFunc(c.R.Notes, func(n string) bool { return strings.HasPrefix(n, hostUnreadNote) })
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
