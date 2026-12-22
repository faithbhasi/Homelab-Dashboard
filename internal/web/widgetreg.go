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
	{Key: "health", Label: "Health summary", Desc: "Updates waiting, checks failing and systems watched.", W: 12, H: 2, Figs: []string{"pending", "failing", "watched"}, Prev: "nums", Cat: "Status"},
	{Key: "attention", Label: "Notifications", Desc: "Failed checks, waiting updates and tasks that did not run, each with its next step, and Update now for everything waiting.", W: 8, H: 4, Sys: true, Prev: "list", Cat: "Status"},
	{Key: "check", Label: "Check for updates", Desc: "One button that checks every system now, with when it last ran as small text.", W: 4, H: 1, Prev: "bar", Cat: "Status"},
	{Key: "lhealth", Label: "Lighthouse health", Desc: "Whether Lighthouse itself is healthy: version, how long it has run, the last and next check, alert channels and any alert that could not be sent.", W: 4, H: 3, Prev: "list", Cat: "Status"},
	{Key: "strip", Label: "Systems status strip", Desc: "Every system as one dot: green, amber or red.", W: 6, H: 1, Sys: true, Prev: "dots", Cat: "Status"},
	{Key: "systile", Label: "System tile", Desc: "One system, as on the old overview: status, updates and a link. Adding it makes one for each system.", W: 3, H: 2, Multi: true, Sys: true, Prev: "tile", Cat: "Systems"},
	{Key: "history", Label: "Check history", Desc: "The last 7 nightly checks of every system.", W: 12, H: 3, Prev: "squares", Cat: "Systems"},
	{Key: "historyfull", Label: "Full history", Desc: "30 days of checks and a week of trends for every system.", W: 12, H: 5, Prev: "squares", Cat: "Systems"},
	{Key: "syslist", Label: "Systems list", Desc: "Every system, VM, LXC and container in one list: state, host, CPU, RAM, updates and when it was last checked. Rows open in place and groups collapse.", W: 12, H: 10, Prev: "list", Cat: "Systems"},
	{Key: "containers", Label: "Containers", Desc: "Docker containers with state, CPU and memory.", W: 6, H: 4, Multi: true, Sys: true, Prev: "list", Cat: "Systems"},
	{Key: "guests", Label: "VMs and LXCs", Desc: "Proxmox virtual machines and containers with state, CPU and memory.", W: 6, H: 4, Multi: true, Sys: true, Prev: "list", Cat: "Systems"},
	{Key: "resources", Label: "Resources", Desc: "The containers, VMs and LXCs using the most CPU and memory right now, as bars.", W: 6, H: 4, Sys: true, Prev: "gauge", Cat: "Systems"},
	{Key: "gauges", Label: "Resource gauges", Desc: "CPU, memory and storage per host, with a trend, average and peak over the history you keep (Settings).", W: 6, H: 3, Multi: true, Sys: true, Figs: []string{"cpu", "mem", "disk"}, Prev: "gauge", Cat: "Systems"},
	{Key: "apps", Label: "Apps", Desc: "Your apps in groups, with icon, subtitle and a status dot.", W: 12, H: 3, Prev: "tiles", Cat: "Launcher"},
	{Key: "bookmarks", Label: "Bookmarks", Desc: "Your link lists, grouped.", W: 6, H: 3, Prev: "list", Cat: "Launcher"},
	{Key: "search", Label: "Search box", Desc: "Filters your apps and bookmarks by name.", W: 6, H: 1, Prev: "bar", Cat: "Launcher"},
	{Key: "clock", Label: "Clock and date", Desc: "The time and date, in the time zone you choose.", W: 3, H: 2, Multi: true, Prev: "clock", Cat: "Extras"},
	{Key: "weather", Label: "Weather", Desc: "Temperature and outlook for a place you set.", W: 3, H: 2, Multi: true, Prev: "clock", Cat: "Extras"},
	{Key: "note", Label: "Note", Desc: "A short plain-text note.", W: 3, H: 2, Multi: true, Prev: "text", Cat: "Extras"},
	{Key: "text", Label: "Text or Markdown", Desc: "A note with headings, bold, lists and links.", W: 4, H: 3, Multi: true, Prev: "text", Cat: "Extras"},
}

// MinH is the fewest rows a widget can have before its content spills out of the box. One-line widgets
// (search, the dot strip, a note or text block, the clock) can be one row; everything with a heading and
// figures or a list needs two.
func (d wdef) MinH() int {
	switch d.Key {
	case "search", "strip", "note", "text", "clock":
		return 1
	}
	return 2
}

// minRows is MinH for a board item: apps are one cell, widgets follow their type.
func minRows(kind, typ string) int {
	if kind != "widget" {
		return 1
	}
	if d, ok := widgetDef(typ); ok {
		return d.MinH()
	}
	return 1
}

func widgetDef(key string) (wdef, bool) {
	for _, d := range widgetDefs {
		if d.Key == key {
			return d, true
		}
	}
	return wdef{}, false
}

// widgetTypes is the list the older Widgets form and the layout import check types against.
var widgetTypes = func() []struct{ Key, Label string } {
	var out []struct{ Key, Label string }
	for _, d := range widgetDefs {
		out = append(out, struct{ Key, Label string }{d.Key, d.Label})
	}
	return out
}()

const maxWidgets = 80

func nextWidgetID(ws []Widget) int {
	n := 1
	for _, x := range ws {
		if x.ID >= n {
			n = x.ID + 1
		}
	}
	return n
}

// ---- presets: a list of widgets with places, for a 12 column grid

type presetItem struct {
	Type       string
	X, Y, W, H int
}

type preset struct {
	Key, Label, Desc string
	Items            []presetItem
}

var presets = []preset{
	{"default", "Default", "Health, notifications, check history and your apps.", []presetItem{
		{"health", 0, 0, 12, 2}, {"attention", 0, 2, 8, 4}, {"check", 8, 2, 4, 1}, {"history", 0, 6, 12, 3}, {"apps", 0, 9, 12, 4}, {"syslist", 0, 13, 12, 10}}},
	{"compact", "Compact", "The same information in less space.", []presetItem{
		{"health", 0, 0, 12, 2}, {"attention", 0, 2, 8, 3}, {"check", 8, 2, 4, 1}, {"strip", 0, 5, 12, 1}, {"apps", 0, 6, 12, 3}}},
	{"wall", "Monitoring wall", "Gauges, containers, VMs and history for a screen on the wall.", []presetItem{
		{"strip", 0, 0, 12, 1}, {"gauges", 0, 1, 6, 4}, {"containers", 6, 1, 6, 4}, {"guests", 0, 5, 6, 4}, {"attention", 6, 5, 6, 4}, {"history", 0, 9, 12, 3}}},
	{"apps", "Apps first", "Search and your apps on top, health below.", []presetItem{
		{"search", 0, 0, 12, 1}, {"apps", 0, 1, 12, 4}, {"health", 0, 5, 12, 2}, {"attention", 0, 7, 12, 3}}},
}

func presetFor(key string) (preset, bool) {
	for _, p := range presets {
		if p.Key == key {
			return p, true
		}
	}
	return preset{}, false
}

// build turns a preset into widgets (ids from 1) and their places.
func (p preset) build() ([]Widget, map[string]Place) {
	var ws []Widget
	pl := map[string]Place{}
	for i, it := range p.Items {
		w := Widget{ID: i + 1, Type: it.Type}
		ws = append(ws, w)
		pl["w"+strconv.Itoa(w.ID)] = Place{it.X, it.Y, it.W, it.H}
	}
	return ws, pl
}

func (s *Server) savePlaces(m map[string]Place) {
	j, _ := json.Marshal(m)
	s.Store.SetSetting("board_layout", string(j))
}

// ---- migration: layouts saved before every block was a widget still load

// migrateBoard runs once. The blocks that used to be fixed on the Overview (health, attention, updates,
// check status, history, the apps) become widgets at the top, and what was saved moves down below them,
// so nothing the person placed is lost or overlapped.
func (s *Server) migrateBoard() {
	defer s.mergeNotifications()
	if s.Store.Setting("board_v", "") == "2" {
		s.pinSystemsTable()
		return
	}
	defer s.pinSystemsTable()
	s.Store.SetSetting("board_v", "2")
	var ws []Widget
	_ = json.Unmarshal([]byte(s.Store.Setting("widgets", "[]")), &ws)
	saved := s.savedPlaces()
	if saved == nil {
		saved = map[string]Place{}
	}
	grid := s.Store.Setting("board_view", "groups") == "grid"
	def, _ := presetFor("default")
	items := append([]presetItem{}, def.Items[:len(def.Items)-1]...) // everything but the apps
	if grid {                                                        // the apps stay as their own tiles, placed where they were
		if s.Store.Setting("board_apptiles", "") == "" {
			s.Store.SetSetting("board_apptiles", "1")
		}
	} else {
		if s.Store.Setting("board_apptiles", "") == "" {
			s.Store.SetSetting("board_apptiles", "0")
		}
		y := def.Items[len(def.Items)-1].Y
		items = append(items, presetItem{"search", 0, y, 12, 1}, presetItem{"apps", 0, y + 1, 12, 3})
		y += 4
		items = append(items, presetItem{"bookmarks", 0, y, 12, 2})
	}
	top := 0
	for _, it := range items {
		if it.Y+it.H > top {
			top = it.Y + it.H
		}
	}
	if len(saved) > 0 {
		for k, p := range saved {
			p.Y += top
			saved[k] = p
		}
	}
	id := nextWidgetID(ws)
	var fresh []Widget
	have := map[string]bool{} // a kind that may only be on the board once is not added again
	for _, x := range ws {
		have[x.Type] = true
	}
	use := items
	for _, it := range use {
		if d, ok := widgetDef(it.Type); ok && !d.Multi && !d.Sys && have[it.Type] {
			continue
		}
		have[it.Type] = true
		fresh = append(fresh, Widget{ID: id, Type: it.Type})
		saved["w"+strconv.Itoa(id)] = Place{it.X, it.Y, it.W, it.H}
		id++
	}
	ws = append(fresh, ws...)
	s.saveWidgets(ws)
	s.savePlaces(saved)
	s.Store.SetSetting("board_view", "grid")
}

// mergeNotifications folds the old Pending updates widget into Notifications (the old Needs attention
// widget, same key). A Pending updates widget for the same system as a Notifications one goes; one
// without a partner becomes Notifications in its place. Places stay as they were, so no layout is lost.
// It is cheap and runs on every load, so an imported layout from before the merge is tidied too.
func (s *Server) mergeNotifications() {
	var ws []Widget
	_ = json.Unmarshal([]byte(s.Store.Setting("widgets", "[]")), &ws)
	has := false
	for _, w := range ws {
		if w.Type == "pending" {
			has = true
		}
	}
	if !has {
		return
	}
	partner := map[string]bool{}
	for _, w := range ws {
		if w.Type == "attention" {
			partner[w.Opt["sys"]] = true
		}
	}
	saved := s.savedPlaces()
	var out []Widget
	for _, w := range ws {
		if w.Type != "pending" {
			out = append(out, w)
			continue
		}
		if partner[w.Opt["sys"]] {
			delete(saved, "w"+strconv.Itoa(w.ID))
			continue
		}
		partner[w.Opt["sys"]] = true
		w.Type = "attention"
		if w.Title == "Pending updates" {
			w.Title = ""
		}
		out = append(out, w)
	}
	s.saveWidgets(out)
	if saved != nil {
		s.savePlaces(saved)
	}
}

// pinSystemsTable runs once (marker board_syslist): every Overview ends with the Systems list, so the
// whole estate is one scroll away. A board that already has one is left alone, and so is a person who
// removes it later, because the marker stays.
func (s *Server) pinSystemsTable() {
	if s.Store.Setting("board_syslist", "") == "1" {
		return
	}
	s.Store.SetSetting("board_syslist", "1")
	var ws []Widget
	_ = json.Unmarshal([]byte(s.Store.Setting("widgets", "[]")), &ws)
	for _, w := range ws {
		if w.Type == "syslist" {
			return
		}
	}
	saved := s.savedPlaces()
	if saved == nil {
		saved = map[string]Place{}
	}
	bottom := 0
	for _, p := range saved {
		if p.Y+p.H > bottom {
			bottom = p.Y + p.H
		}
	}
	id := nextWidgetID(ws)
	ws = append(ws, Widget{ID: id, Type: "syslist"})
	saved["w"+strconv.Itoa(id)] = Place{0, bottom, 12, 10}
	s.saveWidgets(ws)
	s.savePlaces(saved)
}

// appTilesOn says whether apps are also placeable as single tiles (kept for layouts that used the grid view).
func (s *Server) appTilesOn() bool { return s.Store.Setting("board_apptiles", "0") == "1" }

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
