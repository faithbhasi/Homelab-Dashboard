package web

import (
	"fmt"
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
		switch c.Status {
		case "failed":
			txt := "The last check failed."
			if c.R != nil && c.R.Err != "" {
				txt = c.R.Err
			}
			attn = append(attn, attnItem{Kind: "failed", ID: c.T.ID, Name: c.T.Name, Text: txt})
		case "updates":
			pendingSystems++
			attn = append(attn, attnItem{Kind: "updates", ID: c.T.ID, Name: c.T.Name, Text: plural(c.Pending, "update", "updates") + " waiting", Patchable: patchable[c.T.Kind], PatchOn: c.T.PatchEnabled})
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

