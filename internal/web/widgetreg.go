package web

import (
	"encoding/json"
	"strconv"
	"strings"
)

// The widget registry. Everything on the Overview is a widget in one grid: the health summary, the
// attention list, system tiles, apps, the clock. This list is the one place that says what types
// exist, how big they start, what they are for (the gallery shows it) and which settings they have.
type wdef struct {
	Key, Label, Desc string
	W, H             int
	Multi            bool     // may be added more than once
	Sys              bool     // can be limited to one system
	Figs             []string // the figures it can show or hide
	Prev             string   // the picture in the gallery: a CSS class
	Cat              string   // group in the gallery
}

var widgetDefs = []wdef{
	{Key: "health", Label: "Health", Desc: "How many hosts, VMs, LXCs and containers are up to date, wait for an update or have a problem, and the next scheduled job.", W: 28, H: 8, Prev: "gauge", Cat: "Status"},
	{Key: "attention", Label: "Notifications", Desc: "Failed checks, waiting updates and tasks that did not run, each with its next step, and Update all for everything waiting.", W: 20, H: 8, Sys: true, Prev: "list", Cat: "Status"},
	{Key: "lhealth", Label: "Lighthouse health", Desc: "Whether Lighthouse itself is healthy: version, how long it has run, the last and next check, alert channels and any alert that could not be sent.", W: 16, H: 12, Prev: "list", Cat: "Status"},
	{Key: "strip", Label: "Systems status strip", Desc: "Every system as one dot: green, amber or red.", W: 24, H: 4, Sys: true, Prev: "dots", Cat: "Status"},
	{Key: "systile", Label: "System tile", Desc: "One system, as on the old overview: status, updates and a link. Adding it makes one for each system.", W: 12, H: 8, Multi: true, Sys: true, Prev: "tile", Cat: "Systems"},
	{Key: "history", Label: "Update history", Desc: "What was updated and when, and what failed, with the reason.", W: 48, H: 12, Prev: "list", Cat: "Systems"},
	{Key: "historyfull", Label: "Full history", Desc: "30 days of checks and a week of trends for every system.", W: 48, H: 20, Prev: "squares", Cat: "Systems"},
	{Key: "syslist", Label: "All systems", Desc: "Every system, VM, LXC and container in one list: state, host, CPU, RAM, updates and when it was last checked. Rows open in place and groups collapse.", W: 48, H: 40, Prev: "list", Cat: "Systems"},
	{Key: "containers", Label: "Containers", Desc: "Docker containers with state, CPU and memory.", W: 24, H: 16, Multi: true, Sys: true, Prev: "list", Cat: "Systems"},
	{Key: "guests", Label: "VMs and LXCs", Desc: "Proxmox virtual machines and containers with state, CPU and memory.", W: 24, H: 16, Multi: true, Sys: true, Prev: "list", Cat: "Systems"},
	{Key: "resources", Label: "Resources", Desc: "The containers, VMs and LXCs using the most CPU and memory right now, as bars.", W: 24, H: 16, Sys: true, Prev: "gauge", Cat: "Systems"},
	{Key: "gauges", Label: "Resource gauges", Desc: "CPU, memory and storage per host, with a trend, average and peak over the history you keep (Settings).", W: 24, H: 12, Multi: true, Sys: true, Figs: []string{"cpu", "mem", "disk"}, Prev: "gauge", Cat: "Systems"},
	{Key: "apps", Label: "Apps and bookmarks", Desc: "Your apps and links as tiles. Point at one to see how its system is doing. Add it again to keep some groups in a widget of their own.", W: 48, H: 16, Multi: true, Prev: "tiles", Cat: "Launcher"},
	{Key: "search", Label: "Search box", Desc: "Filters your apps by name.", W: 24, H: 4, Prev: "bar", Cat: "Launcher"},
	{Key: "clock", Label: "Clock and date", Desc: "The time and date, in the time zone you choose.", W: 12, H: 8, Multi: true, Prev: "clock", Cat: "Extras"},
	{Key: "weather", Label: "Weather", Desc: "Temperature and outlook for a place you set.", W: 12, H: 8, Multi: true, Prev: "clock", Cat: "Extras"},
	{Key: "note", Label: "Note", Desc: "A short plain-text note.", W: 12, H: 8, Multi: true, Prev: "text", Cat: "Extras"},
	{Key: "text", Label: "Text or Markdown", Desc: "A note with headings, bold, lists and links.", W: 16, H: 12, Multi: true, Prev: "text", Cat: "Extras"},
}

func widgetDef(key string) (wdef, bool) {
	for _, d := range widgetDefs {
		if d.Key == key {
			return d, true
		}
	}
	return wdef{}, false
}

const maxWidgets = 80

const settingLastWidget = "last_id:widgets"

// nextWidgetID is a number that no widget had before, so a tab that still shows a removed one cannot change another.
func (s *Server) nextWidgetID(ws []Widget) int {
	n, _ := strconv.Atoi(s.Store.Setting(settingLastWidget, "0"))
	for _, x := range ws {
		n = max(n, x.ID)
	}
	return n + 1
}

// ---- presets: a list of widgets with places

type presetItem struct {
	Type       string
	X, Y, W, H int
}

type preset struct {
	Key, Label, Desc string
	Items            []presetItem
}

var presets = []preset{
	{"default", "Default", "Health and notifications, your apps, check history, and all systems at the bottom.", []presetItem{
		{"health", 0, 0, 28, 8}, {"attention", 28, 0, 20, 8}, {"apps", 0, 8, 48, 16}, {"history", 0, 24, 48, 12}, {"syslist", 0, 36, 48, 40}}},
	{"compact", "Compact", "The same information in less space.", []presetItem{
		{"health", 0, 0, 28, 8}, {"attention", 28, 0, 20, 8}, {"strip", 0, 8, 48, 4}, {"apps", 0, 12, 48, 12}}},
	{"wall", "Monitoring wall", "Gauges, containers, VMs and history for a screen on the wall.", []presetItem{
		{"strip", 0, 0, 48, 4}, {"gauges", 0, 4, 24, 16}, {"containers", 24, 4, 24, 16}, {"guests", 0, 20, 24, 16}, {"attention", 24, 20, 24, 16}, {"history", 0, 36, 48, 12}}},
	{"apps", "Apps first", "Search and your apps on top, health below.", []presetItem{
		{"search", 0, 0, 48, 4}, {"apps", 0, 4, 48, 16}, {"health", 0, 20, 28, 8}, {"attention", 28, 20, 20, 8}}},
}

func presetFor(key string) (preset, bool) {
	for _, p := range presets {
		if p.Key == key {
			return p, true
		}
	}
	return preset{}, false
}

// build turns a preset into widgets, numbered from first, and their places.
func (p preset) build(first int) ([]Widget, map[string]Place) {
	var ws []Widget
	pl := map[string]Place{}
	for i, it := range p.Items {
		ws = append(ws, Widget{ID: first + i, Type: it.Type})
		pl["w"+strconv.Itoa(first+i)] = Place{it.X, it.Y, it.W, it.H}
	}
	return ws, pl
}

func (s *Server) savePlaces(m map[string]Place) {
	j, _ := json.Marshal(m)
	s.Store.SetSetting("board_layout", string(j))
}

// ---- boards saved by an older version

const (
	boardVersion       = "4"
	settingBoardBefore = "board_before" // the widgets and places migrateBoard replaced
)

type boardCopy struct {
	Widgets []Widget
	Places  map[string]Place
	Fine    bool // the places are in small squares already
}

// toSquares scales places from the grid of cols large columns that boards had before version 4.
func toSquares(m map[string]Place, cols int) map[string]Place {
	out := map[string]Place{}
	at := func(x int) int { return (x*boardCols + cols/2) / cols }
	for k, p := range m {
		out[k] = Place{at(p.X), p.Y * boardScale, at(p.X+p.W) - at(p.X), p.H * boardScale}
	}
	return out
}

// migrateBoard runs once. The places become small squares. In a board from before version 3 the default order also
// replaces what was saved: a standard widget keeps its settings, one the
// person added goes between the check history and the table, and the old board is kept as a preset.
func (s *Server) migrateBoard() {
	was := s.Store.Setting("board_v", "")
	if was == boardVersion {
		return
	}
	cols := atoiIn(s.Store.Setting("board_cols", ""), 4, 24, 12)
	s.Store.SetSetting("board_cols", "")
	old := boardCopy{Places: toSquares(s.savedPlaces(), cols), Fine: true}
	if was == "3" {
		var c boardCopy
		if json.Unmarshal([]byte(s.Store.Setting(settingBoardBefore, "")), &c) == nil && !c.Fine {
			c.Places, c.Fine = toSquares(c.Places, cols), true
			j, _ := json.Marshal(c)
			s.Store.SetSetting(settingBoardBefore, string(j))
		}
		s.savePlaces(old.Places)
		s.Store.SetSetting("board_v", boardVersion)
		return
	}
	_ = json.Unmarshal([]byte(s.Store.Setting("widgets", "[]")), &old.Widgets)
	if len(old.Widgets) > 0 {
		j, _ := json.Marshal(old)
		s.Store.SetSetting(settingBoardBefore, string(j))
	}
	def, _ := presetFor("default")
	ws, places := def.build(1)
	table, last := ws[len(ws)-1], places["w"+strconv.Itoa(len(ws))]
	ws = ws[:len(ws)-1]
	have := map[string]*Widget{}
	for i := range ws {
		have[ws[i].Type] = &ws[i]
	}
	var extra []Widget
	id, top, bottom := table.ID+1, boardMaxRows, last.Y
	for _, w := range tidyWidgets(old.Widgets) {
		if n := have[w.Type]; n != nil && w.Opt["sys"] == "" {
			n.Title, n.Opt = w.Title, w.Opt
			continue
		}
		if w.Type == "syslist" || w.Type == "search" { // the search box was put there by Lighthouse; the top bar has one
			continue
		}
		if p, ok := old.Places["w"+strconv.Itoa(w.ID)]; ok {
			places["w"+strconv.Itoa(id)] = p
			top = min(top, p.Y)
		}
		w.ID = id
		extra = append(extra, w)
		id++
	}
	for _, w := range extra {
		k := "w" + strconv.Itoa(w.ID)
		if p, ok := places[k]; ok {
			p.Y += last.Y - top
			bottom = max(bottom, p.Y+p.H)
			places[k] = p
		}
	}
	last.Y = bottom
	places["w"+strconv.Itoa(table.ID)] = last
	s.saveWidgets(append(append(ws, extra...), table))
	s.savePlaces(places)
	s.Store.SetSetting("board_v", boardVersion)
}

// boardBefore is the board as it was before migrateBoard.
func (s *Server) boardBefore() ([]Widget, map[string]Place, bool) {
	var c boardCopy
	err := json.Unmarshal([]byte(s.Store.Setting(settingBoardBefore, "")), &c)
	return c.Widgets, c.Places, err == nil
}

// goneWidgets are types an older board or layout file can hold. tidyWidgets turns them into what replaced them.
var goneWidgets = map[string]bool{"pending": true, "bookmarks": true, "check": true}

// tidyWidgets makes Pending updates part of Notifications and Bookmarks part of Apps, and drops the Check for updates
// widget (its button is in the top bar) and exact copies of a widget that may only be on the board once.
func tidyWidgets(ws []Widget) []Widget {
	has := map[string]bool{}
	for _, w := range ws {
		has[w.Type+w.Opt["sys"]] = true
	}
	out := make([]Widget, 0, len(ws))
	for _, w := range ws {
		if to := map[string]string{"pending": "attention", "bookmarks": "apps"}[w.Type]; to != "" {
			if has[to+w.Opt["sys"]] {
				continue
			}
			has[to+w.Opt["sys"]] = true
			w.Type, w.Title = to, ""
		}
		if w.Type != "check" {
			out = append(out, w)
		}
	}
	return dropRepeats(out)
}

func (s *Server) boardLocked() bool { return s.Store.Setting("board_lock", "") == "1" }

// ---- Markdown, a small safe subset: headings, bold, italic, lists and http(s) links. Everything else is text.

func mdLite(src string) []mdBlock {
	var out []mdBlock
	var list *mdBlock
	for _, line := range strings.Split(strings.ReplaceAll(src, "\r", ""), "\n") {
		t := strings.TrimSpace(line)
		switch {
		case t == "":
			list = nil
		case strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* "):
			if list == nil {
				out = append(out, mdBlock{Kind: "ul"})
				list = &out[len(out)-1]
			}
			list.Items = append(list.Items, mdInline(t[2:]))
		case strings.HasPrefix(t, "# "), strings.HasPrefix(t, "## "), strings.HasPrefix(t, "### "):
			list = nil
			n := strings.IndexByte(t, ' ')
			out = append(out, mdBlock{Kind: "h" + strconv.Itoa(n), Items: [][]mdSpan{mdInline(t[n+1:])}})
		default:
			list = nil
			out = append(out, mdBlock{Kind: "p", Items: [][]mdSpan{mdInline(t)}})
		}
	}
	return out
}

type mdBlock struct {
	Kind  string
	Items [][]mdSpan
}

type mdSpan struct {
	Text, URL string
	B, I      bool
}

func mdInline(s string) []mdSpan {
	var out []mdSpan
	b, i := false, false
	for len(s) > 0 {
		switch {
		case strings.HasPrefix(s, "**"):
			b = !b
			s = s[2:]
		case s[0] == '*' || s[0] == '_':
			i = !i
			s = s[1:]
		case s[0] == '[':
			if e := strings.Index(s, "]("); e > 0 {
				if c := strings.IndexByte(s[e:], ')'); c > 0 {
					u := s[e+2 : e+c]
					if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
						out = append(out, mdSpan{Text: s[1:e], URL: u, B: b, I: i})
						s = s[e+c+1:]
						continue
					}
				}
			}
			out = append(out, mdSpan{Text: "[", B: b, I: i})
			s = s[1:]
		default:
			n := strings.IndexAny(s, "*_[")
			if n <= 0 {
				n = len(s)
			}
			out = append(out, mdSpan{Text: s[:n], B: b, I: i})
			s = s[n:]
		}
	}
	return out
}
