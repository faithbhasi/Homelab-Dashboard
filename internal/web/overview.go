package web

import (
	"fmt"
	"github.com/faithbhasi/lighthouse/internal/checks"
	"strings"
)

// What the notifications say.

type attnItem struct {
	Kind string // failed, updates
	ID   int64
	Name string
	Text string
	Href string // where Update goes
}

// ctrIssue is a container whose update check could not finish: it is listed on its own because the host
// check itself succeeded, and the Systems table shows it as "check failed" on that container's row.
type ctrIssue struct{ Name, Text string }

func containerIssues(c card) []ctrIssue {
	if c.R == nil || c.Status == "failed" {
		return nil
	}
	var out []ctrIssue
	for _, res := range c.R.Resources {
		if k, _ := kindFor(res.Type); k != "container" {
			continue
		}
		pre := res.Name + ": "
		pending := false
		for _, p := range c.R.Pending {
			if strings.HasPrefix(p, pre) {
				pending = true
			}
		}
		if pending {
			continue
		}
		for _, nt := range c.R.Notes {
			if strings.HasPrefix(nt, pre) && strings.Contains(nt, "could not") && !strings.Contains(nt, checks.BuiltLocallyMark) {
				out = append(out, ctrIssue{res.Name, strings.TrimPrefix(nt, pre)})
				break
			}
		}
	}
	return out
}

// updateHref opens the update dialog with what waits on a system: its containers, the machine itself, or both.
func (s *Server) updateHref(tid int64) string {
	var q []string
	for _, it := range s.pendingSelection() {
		if it.TID == tid {
			q = append(q, "sel="+urlQuery(it.Raw))
		}
	}
	if q == nil {
		q = []string{"sel=" + itoa(tid)} // the dialog says why it cannot be updated here
	}
	return "/updates/start?" + strings.Join(q, "&")
}

// updateText names what is waiting, not only how many: the names of the first few items.
func updateText(c card) string {
	n := plural(c.Pending, "update", "updates") + " waiting"
	if c.R == nil || len(c.R.Pending) == 0 {
		return n
	}
	var names []string
	for _, p := range c.R.Pending {
		names = append(names, strings.SplitN(p, ": ", 2)[0])
	}
	if len(names) > 4 {
		names = append(names[:4], fmt.Sprintf("and %d more", len(names)-4))
	}
	return n + ": " + strings.Join(names, ", ")
}
