package web

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestRegistryHasEveryBlockAndSaneSizes(t *testing.T) {
	for _, key := range []string{"health", "attention", "systile", "strip", "history", "historyfull", "containers", "guests", "gauges", "apps", "clock", "weather", "note", "search", "text"} {
		d, ok := widgetDef(key)
		if !ok || d.Label == "" || d.Desc == "" || d.W < 1 || d.W > boardDefCols || d.H < 1 || d.Prev == "" {
			t.Errorf("registry entry %q is missing or incomplete: %+v", key, d)
		}
	}
	for _, p := range presets {
		ws, places := p.build(12)
		for _, w := range ws {
			pl := places["w"+wid(w.ID)]
			if _, ok := widgetDef(w.Type); !ok || pl.X+pl.W > boardDefCols {
				t.Errorf("preset %s has a bad item %+v %+v", p.Key, w, pl)
			}
		}
	}
	if w, h := sizeFor("health", "full", 12); w != 12 || h < 1 {
		t.Errorf("full width: %d x %d", w, h)
	}
}

func wid(n int) string { b, _ := json.Marshal(n); return string(b) }

// A layout saved before every block was a widget keeps its widgets and their places; the old fixed blocks
// appear as widgets above them.
func TestSavedLayoutMigratesAndKeepsItsPlaces(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	h.st.SetSetting("widgets", `[{"id":1,"type":"note","title":"Mine","opt":{"text":"hello"}}]`)
	h.st.SetSetting("board_layout", `{"w1":{"X":2,"Y":1,"W":3,"H":2}}`)
	h.st.SetSetting("board_view", "grid")
	h.st.SetSetting("board_v", "")
	ws := h.srv.loadWidgets()
	var types []string
	for _, w := range ws {
		types = append(types, w.Type)
	}
	for _, want := range []string{"health", "attention", "apps", "history", "note", "syslist"} {
		if !strings.Contains(strings.Join(types, " "), want) {
			t.Errorf("migration lacks a %s widget: %v", want, types)
		}
	}
	if h.st.Setting("board_v", "") != "3" {
		t.Error("migration must mark itself done")
	}
	p := h.srv.savedPlaces()["w6"] // the first five are the new blocks
	if p.X != 2 || p.W != 3 || p.H != 2 || p.Y <= 1 {
		t.Errorf("the saved widget kept its column and size and moved below the new blocks: %+v", p)
	}
	n := len(ws)
	if len(h.srv.loadWidgets()) != n {
		t.Error("migration must run once")
	}
	_, body, _ := h.get("/")
	for _, want := range []string{"Mine", "hello", "wg-health", "wg-attention"} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
	// nothing the layout needs is an inline style or script
	if strings.Contains(body, " style=") || strings.Contains(body, "<script>") {
		t.Error("inline style or script on the overview")
	}
	_ = tok
}

func TestAddSettingsDuplicateRemoveAndPresets(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	h.st.SetSetting("widgets", "[]") // start with an empty board
	h.st.SetSetting("board_layout", "{}")
	post := func(path string, v url.Values) int {
		v.Set("csrf", tok)
		c, _, _ := h.post(path, v)
		return c
	}
	if c := post("/board/add", url.Values{"type": {"nonsense"}}); c != 400 {
		t.Fatalf("unknown type: %d", c)
	}
	post("/board/add", url.Values{"type": {"gauges"}})
	post("/board/add", url.Values{"type": {"gauges"}}) // may be added again
	post("/board/add", url.Values{"type": {"health"}})
	post("/board/add", url.Values{"type": {"health"}}) // a single-use widget is not added twice
	count := func(typ string) int {
		n := 0
		for _, w := range h.srv.loadWidgets() {
			if w.Type == typ {
				n++
			}
		}
		return n
	}
	if count("gauges") != 2 || count("health") != 1 {
		t.Fatalf("gauges %d, health %d", count("gauges"), count("health"))
	}
	id := h.srv.loadWidgets()[0].ID
	ids := wid(id)
	c := post("/board/widget/"+ids, url.Values{"common_" + ids: {"1"}, "title_" + ids: {"Gauges <b>"}, "refresh_" + ids: {"60"}, "figs_" + ids: {"cpu", "bogus"}, "size": {"full"}})
	if c != 303 {
		t.Fatalf("settings: %d", c)
	}
	w := h.srv.loadWidgets()[0]
	if w.Title != "Gauges <b>" || w.Opt["refresh"] != "60" || w.Opt["figs"] != "cpu" || w.Opt["hdr"] != "0" {
		t.Errorf("settings not saved or not validated: %+v", w)
	}
	if p := h.srv.savedPlaces()["w"+ids]; p.W != 12 {
		t.Errorf("Full width preset: %+v", p)
	}
	if c := post("/board/widget/"+ids, url.Values{"common_" + ids: {"1"}, "refresh_" + ids: {"1"}}); c != 303 {
		t.Fatal(c)
	}
	if h.srv.loadWidgets()[0].Opt["refresh"] != "" {
		t.Error("an odd refresh interval must be dropped")
	}
	post("/board/widget/"+ids+"/duplicate", url.Values{})
	if count("gauges") != 3 {
		t.Error("duplicate")
	}
	post("/board/widget/"+ids+"/remove", url.Values{})
	if count("gauges") != 2 {
		t.Error("remove")
	}
	// the page refreshes at the shortest interval a widget asks for
	post("/board/widget/"+wid(h.srv.loadWidgets()[0].ID), url.Values{"common_" + wid(h.srv.loadWidgets()[0].ID): {"1"}, "refresh_" + wid(h.srv.loadWidgets()[0].ID): {"30"}})
	if _, body, _ := h.get("/"); !strings.Contains(body, `http-equiv="refresh" content="30;url=`) {
		t.Error("refresh interval not used")
	}
	// presets replace the widgets
	if c := post("/board/preset", url.Values{"preset": {"wall"}}); c != 303 {
		t.Fatal(c)
	}
	if count("gauges") != 1 || count("strip") != 1 {
		t.Errorf("monitoring wall preset: gauges %d strip %d", count("gauges"), count("strip"))
	}
	if c := post("/board/preset", url.Values{"preset": {"nope"}}); c != 400 {
		t.Errorf("unknown preset: %d", c)
	}
	// every state-changing route needs the CSRF token
	if c, _, _ := h.post("/board/add", url.Values{"type": {"clock"}}); c == 303 {
		t.Error("adding a widget without a token must fail")
	}
}

func TestLockLayoutAndEditMode(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	_, edit, _ := h.get("/?edit=1")
	for _, want := range []string{`id="gallery"`, `popovertarget="gallery"`, `id="presets"`, `Lock layout`, `src="/static/board.js"`, `data-nodrag`, `id="ws-`} {
		if !strings.Contains(edit, want) {
			t.Errorf("edit mode lacks %q", want)
		}
	}
	if strings.Contains(edit, `http-equiv="refresh"`) {
		t.Error("edit mode must not reload the page")
	}
	h.post("/board/lock", url.Values{"csrf": {tok}, "next": {"/?edit=1"}})
	_, edit, _ = h.get("/?edit=1")
	if !strings.Contains(edit, `data-locked="1"`) || !strings.Contains(edit, "Unlock layout") {
		t.Error("lock not shown")
	}
	if c, _, _ := h.post("/board/layout", url.Values{"csrf": {tok}, "layout": {`{"w1":{"X":0,"Y":0,"W":2,"H":2}}`}}); c != 403 {
		t.Errorf("a locked layout must refuse a save, got %d", c)
	}
	h.post("/board/lock", url.Values{"csrf": {tok}, "next": {"/"}})
	if c, _, _ := h.post("/board/layout", url.Values{"csrf": {tok}, "reset": {"1"}}); c != 303 {
		t.Errorf("unlocked save: %d", c)
	}
}

func TestExportImportCarriesNewWidgetsAndSettings(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	h.post("/board/preset", url.Values{"csrf": {tok}, "preset": {"wall"}})
	h.post("/board/lock", url.Values{"csrf": {tok}, "next": {"/"}})
	_, exported, _ := h.get("/board/export")
	var f layoutFile
	if err := json.Unmarshal([]byte(exported), &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Widgets) != len(presets[2].Items) || f.Settings["board_v"] != "3" || f.Settings["board_lock"] != "1" {
		t.Fatalf("export: %d widgets, settings %v", len(f.Widgets), f.Settings)
	}
	h.post("/board/preset", url.Values{"csrf": {tok}, "preset": {"apps"}})
	if c, body := h.multipart("/board/import", map[string]string{"csrf": tok}, map[string][]byte{"layout": []byte(exported)}); c != 303 {
		t.Fatalf("import: %d %.200s", c, body)
	}
	if got := h.srv.loadWidgets(); len(got) != len(f.Widgets) || got[0].Type != f.Widgets[0].Type {
		t.Error("import did not restore the widgets")
	}
	// an unknown widget type or a bad option is refused and changes nothing
	bad := strings.Replace(exported, `"type": "strip"`, `"type": "evil"`, 1)
	if c, _ := h.multipart("/board/import", map[string]string{"csrf": tok}, map[string][]byte{"layout": []byte(bad)}); c != 400 {
		t.Errorf("unknown widget type accepted: %d", c)
	}
	// a file from before the widget board (no board_v) is migrated on first load
	old := layoutFile{Format: layoutVersion, Widgets: []Widget{{ID: 1, Type: "note", Opt: map[string]string{"text": "x"}}}, Settings: map[string]string{"board_view": "grid"}}
	j, _ := json.Marshal(old)
	if c, _ := h.multipart("/board/import", map[string]string{"csrf": tok}, map[string][]byte{"layout": j}); c != 303 {
		t.Fatalf("old import: %d", c)
	}
	var types []string
	for _, w := range h.srv.loadWidgets() {
		types = append(types, w.Type)
	}
	if !strings.Contains(strings.Join(types, " "), "health") || !strings.Contains(strings.Join(types, " "), "note") {
		t.Errorf("old file not migrated: %v", types)
	}
}

func TestMarkdownIsEscapedAndLinksAreHTTPOnly(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	h.st.SetSetting("widgets", "[]")
	h.post("/board/add", url.Values{"csrf": {tok}, "type": {"text"}})
	id := wid(h.srv.loadWidgets()[0].ID)
	h.post("/board/widget/"+id, url.Values{"csrf": {tok}, "text_" + id: {"# Title\n**bold** <script>alert(1)</script> [ok](https://example.org) [bad](javascript:alert(1))\n- one\n- two"}})
	_, body, _ := h.get("/")
	for _, want := range []string{"<h3>Title</h3>", "<b>bold</b>", "&lt;script&gt;", `href="https://example.org"`, "<li>one</li>"} {
		if !strings.Contains(body, want) {
			t.Errorf("markdown output lacks %q", want)
		}
	}
	if strings.Contains(body, `href="javascript:`) || strings.Contains(body, "<script>alert") {
		t.Error("unsafe markdown output")
	}
}

func TestOneOfAKindWidgetsAreNotRepeated(t *testing.T) {
	in := []Widget{{ID: 1, Type: "apps"}, {ID: 2, Type: "search"}, {ID: 3, Type: "apps"}, {ID: 4, Type: "clock"}, {ID: 5, Type: "clock"},
		{ID: 6, Type: "attention", Opt: map[string]string{"sys": "1"}}, {ID: 7, Type: "attention", Opt: map[string]string{"sys": "2"}}, {ID: 8, Type: "attention", Opt: map[string]string{"sys": "2"}}}
	out := dropRepeats(in)
	var ids []int
	for _, x := range out {
		ids = append(ids, x.ID)
	}
	if fmt.Sprint(ids) != "[1 2 4 5 6 7]" { // exact copies go; widgets limited to different systems stay
		t.Fatalf("got %v", ids)
	}
	for _, p := range presets {
		seen := map[string]bool{}
		for _, it := range p.Items {
			if d, _ := widgetDef(it.Type); !d.Multi && seen[it.Type] {
				t.Errorf("preset %s has %s twice", p.Key, it.Type)
			}
			seen[it.Type] = true
			if it.Type == "search" && it.H != 1 {
				t.Errorf("preset %s: the search box should be one row high, is %d", p.Key, it.H)
			}
		}
	}
}

func TestPendingUpdatesWidgetMergesIntoNotifications(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.st.SetSetting("board_v", "3")
	h.st.SetSetting("widgets", `[{"id":1,"type":"attention"},{"id":2,"type":"pending"},{"id":3,"type":"pending","opt":{"sys":"7"}},{"id":4,"type":"check"}]`)
	h.st.SetSetting("board_layout", `{"w1":{"x":0,"y":0,"w":7,"h":4},"w2":{"x":7,"y":0,"w":5,"h":2},"w3":{"x":0,"y":4,"w":5,"h":2},"w4":{"x":7,"y":2,"w":5,"h":2}}`)
	ws := h.srv.loadWidgets()
	var types []string
	for _, w := range ws {
		types = append(types, w.Type+":"+w.Opt["sys"])
	}
	if got := strings.Join(types, " "); got != "attention: attention:7" {
		t.Fatalf("widgets after the merge: %s", got)
	}
	pl := h.srv.savedPlaces()
	if _, ok := pl["w2"]; ok {
		t.Error("the merged widget kept its place")
	}
	if p := pl["w3"]; p.W != 5 || p.Y != 4 {
		t.Errorf("a widget that became Notifications lost its place: %+v", p)
	}
	_, body, _ := h.get("/")
	if strings.Contains(body, "Pending updates") || !strings.Contains(body, "Check for updates") || !strings.Contains(body, "Notifications") {
		t.Error("Overview must show Notifications and the Check for updates button, not Pending updates")
	}
}

func TestBoardCSSKeepsEachWidgetWithinItsSetSize(t *testing.T) {
	h := newHarness(t)
	h.login()
	_, css, _ := h.get("/board.css")
	if !strings.Contains(css, "--rh:") {
		t.Fatal("board.css does not say how tall each widget may be")
	}
	_, style, _ := h.get("/static/style.css")
	if !strings.Contains(style, ".board.fit>.wg,.board.fit>.wg-health{min-height:0;max-height:calc(var(--rh") {
		t.Fatal("a widget may grow past its set size")
	}
}
