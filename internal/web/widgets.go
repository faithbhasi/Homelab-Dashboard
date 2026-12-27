package web

import (
	"encoding/json"
	"fmt"
	"github.com/faithbhasi/homelab-dashboard/internal/checks"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // so a clock can use any zone inside a minimal container image
)

// Widgets are small panels on the overview next to the app tiles. The list is kept as JSON in the
// "widgets" setting. The page serves no script, so the clock shows the time the page was drawn
// and the overview reloads itself once a minute while a clock is present.
type Widget struct {
	ID    int               `json:"id"`
	Type  string            `json:"type"` // clock, weather, containers, history, note
	Title string            `json:"title,omitempty"`
	Opt   map[string]string `json:"opt,omitempty"`
}

func (s *Server) loadWidgets() []Widget {
	s.migrateBoard()
	var w []Widget
	_ = json.Unmarshal([]byte(s.Store.Setting("widgets", "[]")), &w)
	if out := tidyWidgets(w); types(out) != types(w) {
		s.saveWidgets(out)
		pl := s.savedPlaces()
		for k := range pl { // a later widget could get the id of one that is gone, and its place
			if !slices.ContainsFunc(out, func(x Widget) bool { return k == "w"+strconv.Itoa(x.ID) }) {
				delete(pl, k)
			}
		}
		s.savePlaces(pl)
		return out
	}
	return w
}

func types(ws []Widget) string {
	var out []string
	for _, w := range ws {
		out = append(out, w.Type)
	}
	return strings.Join(out, " ")
}

// dropRepeats removes a widget that is an exact copy (same kind, same settings) of an earlier one when the
// kind may only be on the board once (the Apps widget twice was the bug). A widget of a kind that can be
// limited to one system is kept when its settings differ, because two of those are not copies.
func dropRepeats(ws []Widget) []Widget {
	seen := map[string]bool{}
	out := make([]Widget, 0, len(ws))
	for _, x := range ws {
		if d, ok := widgetDef(x.Type); ok && !d.Multi {
			k, _ := json.Marshal([]any{x.Type, x.Opt})
			if seen[string(k)] {
				continue
			}
			seen[string(k)] = true
		}
		out = append(out, x)
	}
	return out
}

func (s *Server) saveWidgets(w []Widget) error {
	b, _ := json.Marshal(w)
	return s.Store.SetSetting("widgets", string(b))
}

// ---- weather from Open-Meteo, fetched by the server (the page itself loads nothing remote) and cached

var weatherBase = "https://api.open-meteo.com/v1/forecast"

type weather struct {
	Temp, Hi, Lo float64
	Code         int
	At           time.Time
	Err          string
}

var (
	wxMu    sync.Mutex
	wxCache = map[string]*weather{}
	wxBusy  = map[string]bool{}
)

func fetchWeather(lat, lon string) *weather {
	w := &weather{At: time.Now()}
	u := fmt.Sprintf("%s?latitude=%s&longitude=%s&current=temperature_2m,weather_code&daily=temperature_2m_max,temperature_2m_min&timezone=auto&forecast_days=1", weatherBase, lat, lon)
	c := &http.Client{Timeout: 4 * time.Second}
	resp, err := c.Get(u)
	if err != nil {
		w.Err = "Weather service not reachable."
		return w
	}
	defer resp.Body.Close()
	var d struct {
		Current struct {
			T    float64 `json:"temperature_2m"`
			Code int     `json:"weather_code"`
		} `json:"current"`
		Daily struct {
			Max []float64 `json:"temperature_2m_max"`
			Min []float64 `json:"temperature_2m_min"`
		} `json:"daily"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&d) != nil || len(d.Daily.Max) == 0 || len(d.Daily.Min) == 0 {
		w.Err = "Weather service gave no answer."
		return w
	}
	w.Temp, w.Code, w.Hi, w.Lo = d.Current.T, d.Current.Code, d.Daily.Max[0], d.Daily.Min[0]
	return w
}

// weatherFor returns the cached reading. A stale or missing one is refreshed in the background, and
// a first load waits briefly so the tile is not empty.
func weatherFor(lat, lon string) *weather {
	k := lat + "," + lon
	wxMu.Lock()
	w := wxCache[k]
	if (w == nil || time.Since(w.At) > 15*time.Minute) && !wxBusy[k] {
		wxBusy[k] = true
		done := make(chan struct{})
		go func() {
			nw := fetchWeather(lat, lon)
			wxMu.Lock()
			if nw.Err == "" || wxCache[k] == nil {
				wxCache[k] = nw
			}
			wxBusy[k] = false
			wxMu.Unlock()
			close(done)
		}()
		if w == nil {
			wxMu.Unlock()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
			}
			wxMu.Lock()
			w = wxCache[k]
		}
	}
	wxMu.Unlock()
	return w
}

func wxWords(code int) string {
	switch {
	case code == 0:
		return "Clear"
	case code <= 2:
		return "Partly cloudy"
	case code == 3:
		return "Overcast"
	case code == 45 || code == 48:
		return "Fog"
	case code >= 51 && code <= 57:
		return "Drizzle"
	case code >= 61 && code <= 67, code >= 80 && code <= 82:
		return "Rain"
	case code >= 71 && code <= 77, code == 85 || code == 86:
		return "Snow"
	case code >= 95:
		return "Thunderstorm"
	}
	return "Unsettled"
}

// ---- what the overview draws

type ctrRow struct {
	Name, Status, Host string
	CPU                float64
	Mem                int64
}

// statusWord is the state as the containers and guests widgets show it; it is also the colour of the dot.
func statusWord(r checks.Resource) string {
	if r.Failed != "" && r.Status != "running" {
		return "failed"
	}
	return r.Status
}

// quietHead types show no heading unless one is asked for, as they always have.
var quietHead = map[string]bool{"clock": true, "weather": true, "note": true, "text": true, "search": true, "systile": true}

type widgetView struct {
	Widget
	Now     time.Time
	TZ      string
	Place   string
	Temp    string
	Range   string
	Words   string
	Err     string
	Rows    []ctrRow
	Total   int
	Missing bool
	Hist    []histRow
	// the system-backed widgets
	Head     bool
	HeadH    HC
	Figs     map[string]bool
	Ov       *ovData
	Card     *card
	Dots     []dotRow
	Gauge    []gaugeRow
	Top      []topRow
	Stat     []statusSys
	Apps     []appGroup
	Health   *healthView
	MD       []mdBlock
	Q        string
	SL       map[string]any // the systems list widget
	HL       []healthRow    // the Lighthouse health widget
	Def      wdef
	CSRF     string
	EditMode bool // the Overview is being customised or filtered, so tiles stay where they are
}

// histRow is one system's last week of nightly checks, oldest day first, for the history widget.
type histRow struct {
	Name   string
	Latest string
	Class  string
	Days   []histDay
}

type histDay struct{ Class, Title string }

// widgetViews fills every widget. q narrows the apps.
func (s *Server) widgetViews(cs []card, q string) ([]widgetView, bool) {
	var out []widgetView
	clock := false
	groups := s.buildSystems(cs, nil)
	for _, w := range s.loadWidgets() {
		v := widgetView{Widget: w, Q: q}
		def, _ := widgetDef(w.Type)
		v.Def = def
		v.Head = w.Opt["hdr"] != "0"
		if quietHead[w.Type] && w.Title == "" && w.Opt["hdr"] != "1" {
			v.Head = false
		}
		v.Figs = figSet(w, def)
		sys, _ := strconv.ParseInt(w.Opt["sys"], 10, 64)
		if v.Head {
			t := orStr(w.Title, def.Label)
			v.HeadH = hcd(uid(), t, "About", def.Desc, "Refreshes", map[string]string{"": "with the page", "30": "every 30 seconds", "60": "every minute", "300": "every 5 minutes"}[w.Opt["refresh"]])
		}
		switch w.Type {
		case "health":
			v.Health = s.healthView(groups)
		case "attention":
			v.Ov = s.overviewData(cs, sys)
		case "systile":
			for i := range cs {
				if cs[i].T.ID == sys {
					c := cs[i]
					v.Card = &c
				}
			}
		case "strip":
			v.Dots = s.dotRows(cs, sys)
		case "historyfull":
			st := s.statusData()
			v.Stat, _ = st["Systems"].([]statusSys)
		case "guests":
			v.Rows, v.Total = s.guestRows(cs, sys)
		case "resources":
			v.Top = s.topResources(cs, sys, 8)
		case "gauges":
			v.Gauge = s.gauges(cs, sys, v.Figs)
		case "apps":
			v.Apps = s.appTiles(groups, q)
		case "text":
			v.MD = mdLite(w.Opt["text"])
		}
		switch w.Type {
		case "clock":
			clock = true
			loc, err := time.LoadLocation(w.Opt["tz"])
			if err != nil || w.Opt["tz"] == "" {
				loc = time.Local
			}
			v.Now, v.TZ = time.Now().In(loc), loc.String()
		case "weather":
			v.Place = w.Opt["place"]
			lat, lon := w.Opt["lat"], w.Opt["lon"]
			if _, e1 := strconv.ParseFloat(lat, 64); e1 != nil {
				v.Err = "Set a latitude and longitude."
				break
			}
			if _, e2 := strconv.ParseFloat(lon, 64); e2 != nil {
				v.Err = "Set a latitude and longitude."
				break
			}
			x := weatherFor(lat, lon)
			switch {
			case x == nil:
				v.Err = "Loading the weather. Reload in a moment."
			case x.Err != "":
				v.Err = x.Err
			default:
				conv := func(c float64) string { return fmt.Sprintf("%.0f°C", math.Round(c)) }
				if w.Opt["unit"] == "f" {
					conv = func(c float64) string { return fmt.Sprintf("%.0f°F", math.Round(c*9/5+32)) }
				}
				v.Temp, v.Words = conv(x.Temp), wxWords(x.Code)
				v.Range = "↑ " + conv(x.Hi) + "  ↓ " + conv(x.Lo)
			}
		case "lhealth":
			v.HL = s.healthRows()
		case "history":
			v.Hist = s.historyStrip(7)
		case "containers":
			want, _ := strconv.ParseInt(w.Opt["sys"], 10, 64)
			v.Missing = true
			for _, c := range cs {
				if c.T.Kind != "docker" || c.R == nil || (want != 0 && c.T.ID != want) {
					continue
				}
				v.Missing = false
				for _, r := range c.R.Resources {
					v.Total++
					if len(v.Rows) < 12 {
						v.Rows = append(v.Rows, ctrRow{Name: r.Name, Status: statusWord(r), Host: c.T.Name, CPU: r.CPUPct, Mem: r.MemUsed})
					}
				}
			}
		}
		out = append(out, v)
	}
	return out, clock
}

// historyStrip builds the last n days of nightly results for every system.
func (s *Server) historyStrip(n int) []histRow {
	rows, _ := s.Store.History(n)
	ts, _ := s.Store.Targets()
	by := map[int64]map[string]store.HistoryRow{}
	for _, h := range rows {
		if by[h.TargetID] == nil {
			by[h.TargetID] = map[string]store.HistoryRow{}
		}
		by[h.TargetID][h.Day] = h
	}
	today := time.Now()
	var out []histRow
	for _, t := range ts {
		r := histRow{Name: t.Name, Latest: "no data yet"}
		for i := n - 1; i >= 0; i-- {
			day := today.AddDate(0, 0, -i).Format("2006-01-02")
			h, ok := by[t.ID][day]
			d := histDay{Class: "none", Title: day + ": no check"}
			switch {
			case !ok:
			case !h.OK:
				d = histDay{"failed", day + ": check failed"}
			case h.Pending > 0 || h.Available != "":
				c := h.Pending
				if h.Available != "" {
					c++
				}
				d = histDay{"updates", day + ": " + strconv.Itoa(c) + " waiting"}
			default:
				d = histDay{"ok", day + ": up to date"}
			}
			if ok {
				r.Latest, r.Class = d.Title[len(day)+2:], d.Class
			}
			r.Days = append(r.Days, d)
		}
		out = append(out, r)
	}
	return out
}

// ---- manage page

func (s *Server) widgetsForm(w http.ResponseWriter, r *http.Request, ses *Sess) {
	var docker []sysOpt
	cs, _ := s.cards()
	for _, c := range cs {
		if c.T.Kind == "docker" {
			docker = append(docker, sysOpt{c.T.ID, c.T.Name})
		}
	}
	s.render(w, r, ses, "widgets", 200, map[string]any{"Title": "Widgets", "Widgets": s.loadWidgets(), "Types": widgetTypes, "Docker": docker, "Flash": flashFrom(r)})
}

// readWidgetForm reads one widget's fields from a form. p is the suffix of the field names (the widget's
// id, or "new"). It checks every value and returns a message when one is not allowed.
func readWidgetForm(r *http.Request, p string, x Widget, sysOK map[int64]bool) (Widget, string) {
	x.Title = clipRunes(r.FormValue("title_"+p), 40)
	o := map[string]string{}
	switch x.Type {
	case "clock":
		tz := strings.TrimSpace(r.FormValue("tz_" + p))
		if tz != "" {
			if _, err := time.LoadLocation(tz); err != nil {
				return x, "“" + tz + "” is not a time zone name. Use a name such as Europe/London."
			}
			o["tz"] = tz
		}
	case "weather":
		for _, k := range []string{"lat", "lon"} {
			v := strings.TrimSpace(r.FormValue(k + "_" + p))
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || (k == "lat" && (f < -90 || f > 90)) || (k == "lon" && (f < -180 || f > 180)) {
				return x, "The weather widget needs a latitude (-90 to 90) and a longitude (-180 to 180), for example 51.5 and -0.12."
			}
			o[k] = v
		}
		o["place"] = clipRunes(r.FormValue("place_"+p), 40)
		if r.FormValue("unit_"+p) == "f" {
			o["unit"] = "f"
		}
	case "note", "text":
		o["text"] = clipRunes(r.FormValue("text_"+p), 500)
	}
	if def, ok := widgetDef(x.Type); ok && def.Sys {
		if id, _ := strconv.ParseInt(r.FormValue("sys_"+p), 10, 64); id > 0 && (sysOK == nil || sysOK[id]) {
			o["sys"] = strconv.FormatInt(id, 10)
		}
	}
	// header, figures and refresh come from the settings popover; the older Widgets form does not send them
	if r.FormValue("common_"+p) == "1" {
		o["hdr"] = "0"
		if r.FormValue("hdr_"+p) == "1" {
			o["hdr"] = "1"
		}
		if n := r.FormValue("refresh_" + p); n == "30" || n == "60" || n == "300" {
			o["refresh"] = n
		}
		var figs []string
		for _, f := range r.Form["figs_"+p] {
			if def, ok := widgetDef(x.Type); ok {
				for _, k := range def.Figs {
					if k == f {
						figs = append(figs, f)
					}
				}
			}
		}
		if len(figs) > 0 {
			o["figs"] = strings.Join(figs, ",")
		}
	} else {
		for _, k := range []string{"hdr", "refresh", "figs"} {
			if v := x.Opt[k]; v != "" {
				o[k] = v
			}
		}
	}
	x.Opt = o
	return x, ""
}

func (s *Server) widgetsPost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	ws := s.loadWidgets()
	read := func(p string, x Widget) (Widget, string) { return readWidgetForm(r, p, x, nil) }
	for i := range ws {
		if _, sent := r.Form["title_"+strconv.Itoa(ws[i].ID)]; !sent {
			continue // not in this form, keep as it is
		}
		x, msg := read(strconv.Itoa(ws[i].ID), ws[i])
		if msg != "" {
			s.fail(w, r, ses, 400, msg)
			return
		}
		ws[i] = x
	}
	act := r.FormValue("act")
	if t := r.FormValue("type_new"); t != "" {
		ok := false
		for _, k := range widgetTypes {
			ok = ok || k.Key == t
		}
		if !ok {
			s.fail(w, r, ses, 400, "Unknown widget type.")
			return
		}
		next := 1
		for _, x := range ws {
			if x.ID >= next {
				next = x.ID + 1
			}
		}
		x, msg := read("new", Widget{ID: next, Type: t})
		if msg != "" {
			s.fail(w, r, ses, 400, msg)
			return
		}
		ws = append(ws, x)
	}
	if dir, ids, ok := strings.Cut(act, ":"); ok {
		id, _ := strconv.Atoi(ids)
		for i := range ws {
			if ws[i].ID != id {
				continue
			}
			switch dir {
			case "delete":
				ws = append(ws[:i], ws[i+1:]...)
			case "up":
				if i > 0 {
					ws[i], ws[i-1] = ws[i-1], ws[i]
				}
			case "down":
				if i+1 < len(ws) {
					ws[i], ws[i+1] = ws[i+1], ws[i]
				}
			}
			break
		}
	}
	if len(ws) > 30 {
		s.fail(w, r, ses, 400, "That is more than 30 widgets.")
		return
	}
	if err := s.saveWidgets(ws); err != nil {
		s.fail(w, r, ses, 500, err.Error())
		return
	}
	s.Store.Audit(s.actor(ses), "widgets-edited", "")
	if act == "done" {
		redirect(w, r, "/")
		return
	}
	redirect(w, r, "/widgets"+flashParam("saved"))
}
