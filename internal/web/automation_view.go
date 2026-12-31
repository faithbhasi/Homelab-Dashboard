package web

import (
	"cmp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	jobspkg "github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

type autoItem struct {
	Kind   string // schedule, update, or found (a system that updates as soon as something is found)
	ID     int64
	Name   string
	Detail string
	Target string
	Next   time.Time
	Last   time.Time
	State  string // running, failed, ok, paused, never, armed
	Armed  string // "", armed, not-armed
	When   string // for an armed update: "Armed for Mon 2 Jan 15:04 (in 2 h)" or "Every Monday at 03:00"
	Job    *jobRow
}

var (
	// the filters of each view; every one is a link, so nothing needs a script
	autoFilters = map[string][]struct{ Key, Label string }{
		"updates":   {{"all", "All"}, {"pending", "Pending"}, {"failed", "Failed"}},
		"schedules": {{"all", "All"}, {"running", "Running"}, {"paused", "Paused"}, {"failed", "Failed"}},
		"jobs":      {{"all", "All"}, {"running", "Running"}, {"failed", "Failed"}, {"done", "Done"}},
		"scripts":   {{"all", "All"}},
	}
	autoSorts = []struct{ Key, Label string }{{"next", "Next run"}, {"last", "Last run"}, {"name", "Name"}}
)

func autoKeys(l []struct{ Key, Label string }) []string {
	var out []string
	for _, x := range l {
		out = append(out, x.Key)
	}
	return out
}

func (s *Server) autoItems(rows []taskRow) []autoItem {
	var out []autoItem
	for _, r := range rows {
		it := autoItem{Kind: "schedule", ID: r.T.ID, Name: r.T.Name, Detail: sentence(r.T.When.Text()), Target: r.System, Last: r.T.Last}
		if r.T.Enabled {
			it.Next = r.T.Next
		}
		switch {
		case !r.T.Enabled:
			it.State = "paused"
		case r.T.Last.IsZero():
			it.State = "never"
		case r.T.LastOK:
			it.State = "ok"
		default:
			it.State = "failed"
		}
		if r.T.Kind == "guest" || r.T.Kind == "script" {
			it.Armed = "not-armed"
			if r.Armed || r.Stored {
				it.Armed = "armed"
			}
		}
		out = append(out, it)
	}
	return out
}

func filterAuto(items []autoItem, f, sortBy string) []autoItem {
	var out []autoItem
	for _, it := range items {
		switch {
		case f == "running" && it.State != "running", f == "failed" && it.State != "failed", f == "paused" && it.State != "paused":
			continue
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch sortBy {
		case "name":
			return strings.ToLower(a.Name) < strings.ToLower(b.Name)
		case "last":
			return a.Last.After(b.Last)
		}
		if a.Next.IsZero() != b.Next.IsZero() {
			return !a.Next.IsZero()
		}
		return a.Next.Before(b.Next)
	})
	return out
}

type jobRow struct {
	ID       int64
	Target   string
	State    string
	Mode     string
	Starts   time.Time
	When     string // in words: "Armed for Mon 2 Jan 15:04 (in 2 h)" or "Every Mon and Thu at 03:00"
	Duration time.Duration
	Logs     []string
	Live     bool
	Addr     string
	JobID    string
	Machine  bool // an OS hand-off job: cancelling it removes the timer on the machine
	Next     time.Time
	Result   string
}

// updRow is one line of the Updates tab: a machine, VM, LXC or container.
type updRow struct {
	sysRow
	Failed bool // Lighthouse's last update of it failed
	Href   string
}

// updateRows is every machine and container, what waits first.
func (s *Server) updateRows(f string) (out []updRow, counts map[string]int) {
	last := map[string]bool{} // by system, or system/container: whether the newest update failed
	list, _ := s.Store.Jobs(200)
	for _, j := range list { // newest first
		k := itoa(j.TargetID)
		if j.Kind == jobspkg.KindContainer {
			k += ":c:" + j.Subject
		}
		if _, seen := last[k]; !seen && j.Action == "update" && (j.State.Terminal() || j.LastRun.After(time.Time{})) && j.State != jobspkg.Cancelled {
			last[k] = !j.LastOK
		}
	}
	cs, _ := s.cards()
	counts = map[string]int{}
	for _, g := range s.buildSystems(cs, nil) {
		for _, r := range append([]sysRow{g.Host}, g.Children...) {
			u := updRow{sysRow: r, Failed: last[r.Sel], Href: "/updates/start?sel=" + urlQuery(r.Sel)}
			if r.Kind == "host" && r.C.T.Kind == "docker" && r.UpdKind == "pending" { // its containers have rows of their own here
				own := checks.Packages(r.C.R.Pending)
				u.Pending, u.Sec = len(own), hasSecurity(own)
				u.HUpd.Title, u.HUpd.More = plural(len(own), "update", "updates")+" waiting", 0
				u.HUpd = u.HUpd.withItems(own)
				if len(own) == 0 {
					u.UpdKind = "current"
				}
			}
			failed := u.Failed || u.UpdKind == "failed"
			counts["all"]++
			if u.Pending > 0 {
				counts["pending"]++
			}
			if failed {
				counts["failed"]++
			}
			if f == "pending" && u.Pending == 0 || f == "failed" && !failed {
				continue
			}
			out = append(out, u)
		}
	}
	rank := func(u updRow) int {
		switch {
		case u.Failed || u.UpdKind == "failed":
			return 0
		case u.Pending > 0:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(out, func(a, b updRow) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(strings.ToLower(orStr(a.Show, a.Name)), strings.ToLower(orStr(b.Show, b.Name))))
	})
	return out, counts
}
