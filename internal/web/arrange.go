package web

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// Overview tiles are customised with plain forms, because the app serves no script. Each system keeps
// its choices in its config next to "group": tile_order (a number), tile_size and tile_hide.
// The overview as a whole has two settings: ov_cols and ov_summary.
var (
	tileSizes   = []string{"auto", "compact", "wide"}
	overviewCol = []string{"auto", "2", "3", "4"}
	tileKeys    = []string{"tile_order", "tile_size", "tile_hide", "poll_every", "tile_cols"}
)

// The live figures a tile can show, read at each check: CPU, memory, storage and uptime.
var metricNames = []string{"cpu", "mem", "disk", "up"}

func metricOn(list, m string) bool {
	for _, x := range strings.Split(list, ",") {
		if x == m {
			return true
		}
	}
	return false
}

func tileOrder(t map[string]string, id int64) int {
	if n, err := strconv.Atoi(t["tile_order"]); err == nil {
		return n
	}
	return int(id) * 10
}

// sortCards puts cards in the person's chosen order. Systems never arranged keep creation order.
func sortCards(cs []card) {
	sort.SliceStable(cs, func(i, j int) bool {
		a, b := tileOrder(cs[i].T.Config, cs[i].T.ID), tileOrder(cs[j].T.Config, cs[j].T.ID)
		if a != b {
			return a < b
		}
		return cs[i].T.ID < cs[j].T.ID
	})
}

func (s *Server) arrangeForm(w http.ResponseWriter, r *http.Request, ses *Sess) {
	cs, _ := s.cards()
	sortCards(cs)
	every := map[int64][3]any{}
	metrics := map[int64]map[string]bool{}
	for _, c := range cs {
		m := map[string]bool{}
		for _, n := range metricNames {
			m[n] = c.T.Config["tile_cols"] == "" || metricOn(c.T.Config["tile_cols"], n)
		}
		metrics[c.T.ID] = m
		on, n, u := splitEvery(c.T.Config["poll_every"])
		every[c.T.ID] = [3]any{on, n, u}
	}
	s.render(w, r, ses, "arrange", 200, map[string]any{"Every": every, "Metrics": metrics,
		"Title": "Arrange overview", "Cards": cs, "Sizes": tileSizes, "Cols": overviewCol,
		"ColNow": oneOf(s.Store.Setting("ov_cols", "auto"), overviewCol, "auto"), "SummaryOn": s.Store.Setting("ov_summary", "1") != "0",
		"ScanTime": s.Store.Setting("scan_time", "00:00"), "Flash": flashFrom(r),
	})
}

func (s *Server) arrangePost(w http.ResponseWriter, r *http.Request, ses *Sess) {
	cs, err := s.cards()
	if err != nil {
		s.fail(w, r, ses, 500, err.Error())
		return
	}
	sortCards(cs)
	// the list is renumbered 10, 20, 30 ... so a move is a swap of two neighbours
	for i, c := range cs {
		c.T.Config["tile_order"] = strconv.Itoa((i + 1) * 10)
		id := strconv.FormatInt(c.T.ID, 10)
		c.T.Config["tile_size"] = oneOf(r.FormValue("size_"+id), tileSizes, "auto")
		m, err := parseEvery(r.FormValue("every_"+id), r.FormValue("unit_"+id))
		if err != nil {
			s.fail(w, r, ses, 400, c.T.Name+" refresh: "+err.Error()+".")
			return
		}
		if m == 0 {
			delete(c.T.Config, "poll_every")
		} else {
			c.T.Config["poll_every"] = strconv.Itoa(m)
		}
		var picked []string
		for _, m := range metricNames {
			if r.FormValue("m_"+m+"_"+id) == "1" {
				picked = append(picked, m)
			}
		}
		switch len(picked) {
		case len(metricNames):
			delete(c.T.Config, "tile_cols")
		case 0:
			c.T.Config["tile_cols"] = "-"
		default:
			c.T.Config["tile_cols"] = strings.Join(picked, ",")
		}
		if r.FormValue("show_"+id) == "1" {
			delete(c.T.Config, "tile_hide")
		} else {
			c.T.Config["tile_hide"] = "1"
		}
	}
	if act := r.FormValue("act"); strings.Contains(act, ":") {
		dir, ids, _ := strings.Cut(act, ":")
		id, _ := strconv.ParseInt(ids, 10, 64)
		for i := range cs {
			j := i - 1
			if dir == "down" {
				j = i + 1
			}
			if cs[i].T.ID == id && j >= 0 && j < len(cs) && (dir == "up" || dir == "down") {
				cs[i].T.Config["tile_order"], cs[j].T.Config["tile_order"] = cs[j].T.Config["tile_order"], cs[i].T.Config["tile_order"]
				break
			}
		}
	}
	for _, c := range cs {
		if err := s.Store.UpdateTarget(c.T.ID, c.T.Name, c.T.Config); err != nil {
			s.fail(w, r, ses, 500, err.Error())
			return
		}
	}
	s.Store.SetSetting("ov_cols", oneOf(r.FormValue("cols"), overviewCol, "auto"))
	if r.FormValue("summary") == "1" {
		s.Store.SetSetting("ov_summary", "1")
	} else {
		s.Store.SetSetting("ov_summary", "0")
	}
	s.Store.Audit(s.actor(ses), "overview-arranged", "")
	if r.FormValue("act") == "done" {
		redirect(w, r, "/")
		return
	}
	redirect(w, r, "/arrange")
}
