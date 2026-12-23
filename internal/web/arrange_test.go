package web

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestArrangeTiles(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	for _, n := range []string{"Alpha", "Bravo", "Charlie"} {
		h.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"docker"}, "name": {n}, "url": {"http://x:2375"}, "action": {"save"}})
	}
	order := func() string {
		_, body, _ := h.get("/arrange")
		body = body[strings.Index(body, "<main"):] // the jump menu also lists every system
		a, b, c := strings.Index(body, "Alpha"), strings.Index(body, "Bravo"), strings.Index(body, "Charlie")
		switch {
		case a < b && b < c:
			return "ABC"
		case b < a && a < c:
			return "BAC"
		case c < a && a < b:
			return "CAB"
		}
		return "?"
	}
	if got := order(); got != "ABC" {
		t.Fatalf("default order %s", got)
	}
	form := func(act string, hide string) url.Values {
		v := url.Values{"csrf": {tok}, "act": {act}, "cols": {"3"}, "summary": {"1"}}
		for _, id := range []string{"1", "2", "3"} {
			if id != hide {
				v.Set("show_"+id, "1")
			}
			v.Set("size_"+id, "auto")
		}
		return v
	}
	ts, _ := h.st.Targets()
	// move Bravo (id 2) up
	h.post("/arrange", form("up:"+strconv.FormatInt(ts[1].ID, 10), ""))
	if got := order(); got != "BAC" {
		t.Fatalf("after move up: %s", got)
	}
	// hide Charlie; editing the system keeps that choice
	h.post("/arrange", form("save", strconv.FormatInt(ts[2].ID, 10)))
	// the Overview's systems table lists every system on purpose, so the choice is read from the system
	if tg, _ := h.st.Target(ts[2].ID); tg.Config["tile_hide"] != "1" {
		t.Fatal("hidden system still shown")
	}
	h.post("/systems/"+strconv.FormatInt(ts[2].ID, 10), url.Values{"csrf": {tok}, "kind": {"docker"}, "name": {"Charlie"}, "url": {"http://x:2375"}, "action": {"save"}})
	if tg, _ := h.st.Target(ts[2].ID); tg.Config["tile_hide"] != "1" {
		t.Fatal("editing lost the tile settings")
	}
	if _, body, _ := h.get("/systems/" + itoa(ts[0].ID) + "/details"); !strings.Contains(body, "daily at 00:00") {
		t.Fatal("schedule missing")
	}
}

func TestRefreshInterval(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	h.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"docker"}, "name": {"Alpha"}, "url": {"http://x:2375"}, "action": {"save"}})
	if c, _, _ := h.post("/settings", url.Values{"csrf": {tok}, "action": {"general"}, "scan_time": {"00:00"}, "alert_mode": {"daily"}, "weekly_day": {"Monday"}, "arm_hours": {"24"}, "refresh": {"every"}, "every_n": {"2"}, "every_unit": {"hours"}}); c != 303 && c != 302 {
		t.Fatalf("settings status %d", c)
	}
	if h.st.Setting("scan_every", "") != "120" {
		t.Fatalf("scan_every %q", h.st.Setting("scan_every", ""))
	}
	if _, body, _ := h.get("/systems/1/details"); !strings.Contains(body, "every 2 hours") {
		t.Fatal("tile does not say when it refreshes")
	}
	if c, _, _ := h.post("/settings", url.Values{"csrf": {tok}, "action": {"general"}, "scan_time": {"00:00"}, "alert_mode": {"daily"}, "weekly_day": {"Monday"}, "arm_hours": {"24"}, "refresh": {"every"}, "every_n": {"1"}, "every_unit": {"minutes"}}); c != 400 {
		t.Fatalf("1 minute should be refused, got %d", c)
	}
	// own interval and metric choice on the arrange page
	ts, _ := h.st.Targets()
	id := strconv.FormatInt(ts[0].ID, 10)
	h.post("/arrange", url.Values{"csrf": {tok}, "act": {"save"}, "show_" + id: {"1"}, "every_" + id: {"15"}, "unit_" + id: {"minutes"}, "m_cpu_" + id: {"1"}})
	tg, _ := h.st.Target(ts[0].ID)
	if tg.Config["poll_every"] != "15" || tg.Config["tile_cols"] != "cpu" {
		t.Fatalf("config %v", tg.Config)
	}
	if _, body, _ := h.get("/systems/" + id + "/details"); !strings.Contains(body, "every 15 minutes") {
		t.Fatal("own interval not shown")
	}
}
