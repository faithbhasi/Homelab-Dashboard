package web

import (
	"fmt"
	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"sort"
	"strings"
)

// What the Overview shows besides the board: one health line, the things that need a person, big numbers
// with a fortnight of sparkline, and which systems are fine.

type attnItem struct {
	Kind      string // failed, updates
	ID        int64
	Name      string
	Text      string
	Patchable bool // patching can be armed from here
	PatchOn   bool // and its switch is on
}

type sparkSet struct{ Pending, Failing string }

func (s *Server) overviewExtras(cs []card, skip map[int64]bool) map[string]any {
	var attn []attnItem
	var healthy []card
	pendingSystems := 0
	for _, c := range cs {
		if skip[c.T.ID] {
			continue
		}
		for _, is := range containerIssues(c) {
			attn = append(attn, attnItem{Kind: "failed", ID: c.T.ID, Name: is.Name + " on " + c.T.Name, Text: is.Text})
		}
		switch c.Status {
		case "failed":
			txt := "The last check failed."
			if c.R != nil && c.R.Err != "" {
				txt = c.R.Err
			}
			attn = append(attn, attnItem{Kind: "failed", ID: c.T.ID, Name: c.T.Name, Text: txt})
		case "updates":
			pendingSystems++
			attn = append(attn, attnItem{Kind: "updates", ID: c.T.ID, Name: c.T.Name, Text: updateText(c), Patchable: patchable[c.T.Kind], PatchOn: c.T.PatchEnabled})
		default:
			healthy = append(healthy, c)
		}
	}
	taskAttn := s.taskAttention(skip)
	return map[string]any{"Attn": attn, "TaskAttn": taskAttn, "Healthy": healthy, "AttnCount": len(attn) + len(taskAttn), "PendingSystems": pendingSystems, "Spark": s.sparks(skip)}
}

// sparks totals pending updates and failed checks per night over the last two weeks.
func (s *Server) sparks(skip map[int64]bool) sparkSet {
	rows, _ := s.Store.History(14)
	pend, fail := map[string]int{}, map[string]int{}
	for _, h := range rows {
		if skip[h.TargetID] {
			continue
		}
		n := h.Pending
		if h.Available != "" {
			n++
		}
		pend[h.Day] += n
		if !h.OK {
			fail[h.Day]++
		}
	}
	var days []string
	for d := range pend {
		days = append(days, d)
	}
	sort.Strings(days)
	line := func(m map[string]int) string {
		if len(days) < 2 {
			return ""
		}
		max := 1
		for _, d := range days {
			if m[d] > max {
				max = m[d]
			}
		}
		var b strings.Builder
		for i, d := range days {
			fmt.Fprintf(&b, "%.1f,%.1f ", float64(i)/float64(len(days)-1)*100, 22-float64(m[d])/float64(max)*20)
		}
		return strings.TrimSpace(b.String())
	}
	return sparkSet{line(pend), line(fail)}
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

// updateText names what is waiting, not only how many: the names of the first few items.
func updateText(c card) string {
	n := plural(c.Pending, "update", "updates") + " waiting"
	if c.R == nil || len(c.R.Pending) == 0 {
		return n
	}
	var names []string
	for _, p := range c.R.Pending {
		names = append(names, strings.SplitN(p, ":", 2)[0])
	}
	if len(names) > 4 {
		names = append(names[:4], fmt.Sprintf("and %d more", len(names)-4))
	}
	return n + ": " + strings.Join(names, ", ")
}
