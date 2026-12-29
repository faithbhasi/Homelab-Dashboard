package web

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
)

// The order and filter a person can choose for a widget, and which groups an Apps widget shows.

type choice struct{ Key, Label string }

// widgetSorts are the orders a widget offers. The first is what it does without a choice, so it is not saved.
var widgetSorts = map[string][]choice{
	"containers": {{"", "As found"}, {"name", "Name"}, {"status", "State"}, {"cpu", "Most CPU"}, {"mem", "Most memory"}},
	"guests":     {{"", "As found"}, {"name", "Name"}, {"status", "State"}, {"cpu", "Most CPU"}, {"mem", "Most memory"}},
	"resources":  {{"", "Most CPU"}, {"mem", "Most memory"}},
	"apps":       {{"", "My own order"}, {"name", "Name"}},
}

var rowFilter = []choice{{"", "All"}, {"running", "Running"}, {"stopped", "Not running"}}

var widgetShows = map[string][]choice{"containers": rowFilter, "guests": rowFilter}

func (d wdef) Sorts() []choice { return widgetSorts[d.Key] }
func (d wdef) Shows() []choice { return widgetShows[d.Key] }

// listOpts copies the order and the filter of a widget to o when its kind has them.
func listOpts(typ string, get func(string) string, o map[string]string) {
	for k, from := range map[string]map[string][]choice{"sort": widgetSorts, "show": widgetShows} {
		if v := get(k); v != "" && slices.ContainsFunc(from[typ], func(c choice) bool { return c.Key == v }) {
			o[k] = v
		}
	}
}

func arrangeRows(rows []ctrRow, o map[string]string) []ctrRow {
	if o["show"] != "" {
		rows = slices.DeleteFunc(rows, func(r ctrRow) bool { return (r.Status == "running") != (o["show"] == "running") })
	}
	name := func(a, b ctrRow) int { return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) }
	switch o["sort"] {
	case "name":
		slices.SortStableFunc(rows, name)
	case "status":
		slices.SortStableFunc(rows, func(a, b ctrRow) int { return cmp.Or(cmp.Compare(a.Status, b.Status), name(a, b)) })
	case "cpu":
		slices.SortStableFunc(rows, func(a, b ctrRow) int { return cmp.Or(cmp.Compare(b.CPU, a.CPU), name(a, b)) })
	case "mem":
		slices.SortStableFunc(rows, func(a, b ctrRow) int { return cmp.Or(cmp.Compare(b.Mem, a.Mem), name(a, b)) })
	}
	return rows
}

// groupsOf is the list of app groups chosen for an Apps widget ("" is the tiles without a group), and whether there is one.
func groupsOf(w Widget) ([]string, bool) {
	var gs []string
	ok := w.Type == "apps" && json.Unmarshal([]byte(w.Opt["groups"]), &gs) == nil
	return gs, ok
}

func cleanGroups(gs []string) []string {
	out := []string{}
	for _, g := range gs {
		if g = clipRunes(g, 40); !slices.Contains(out, g) && len(out) < 60 {
			out = append(out, g)
		}
	}
	return out
}

// splitApps deals the groups out to the Apps widgets, by widget id. The first widget without a choice of its own has
// every group no other widget shows. A chosen group without apps is kept, to drop tiles in, except in a search.
func splitApps(ws []Widget, groups []appGroup, search bool) map[int][]appGroup {
	out, taken, rest := map[int][]appGroup{}, map[string]bool{}, 0
	for _, w := range ws {
		gs, ok := groupsOf(w)
		if !ok && w.Type == "apps" && rest == 0 {
			rest = w.ID
		}
		var empty []appGroup
		for _, g := range gs {
			if taken[g] {
				continue
			}
			taken[g] = true
			if i := slices.IndexFunc(groups, func(x appGroup) bool { return x.Name == g }); i >= 0 {
				out[w.ID] = append(out[w.ID], groups[i])
			} else if !search {
				empty = append(empty, appGroup{Name: g, Size: "m"})
			}
		}
		out[w.ID] = append(out[w.ID], empty...)
	}
	for _, g := range groups {
		if !taken[g.Name] && rest != 0 {
			out[rest] = append(out[rest], g)
		}
	}
	return out
}

// groupPick is one tick box in the settings of an Apps widget.
type groupPick struct {
	Name  string
	On    bool
	Other string // the widget that shows this group now
}

// groupPicks lists every group there is, also the ones that have no apps yet.
func (s *Server) groupPicks(ws []Widget, id int) []groupPick {
	var out []groupPick
	add := func(g string) int {
		if i := slices.IndexFunc(out, func(p groupPick) bool { return p.Name == g }); i >= 0 {
			return i
		}
		out = append(out, groupPick{Name: g})
		return len(out) - 1
	}
	for _, a := range s.loadApps() {
		add(a.Group)
	}
	for _, w := range ws {
		gs, _ := groupsOf(w)
		for _, g := range gs {
			if i := add(g); w.ID == id {
				out[i].On = true
			} else {
				out[i].Other = orStr(w.Title, "another widget")
			}
		}
	}
	return out
}
