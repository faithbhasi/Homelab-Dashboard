package web

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

// Customise goes straight to edit mode, and everything about the board is done there.
func TestCustomiseOpensEditMode(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	_, body, _ := h.get("/")
	if !strings.Contains(between(body, `id="pageact"`, "<main"), `href="/?edit=1"`) || strings.Contains(body, "editmenu") {
		t.Error("Customise is a link to edit mode, not a menu")
	}
	_, edit, _ := h.get("/?edit=1")
	bar := between(edit, `id="editbar"`, `class="boardwrap"`)
	for _, want := range []string{">Save layout<", ">Cancel<", ">Add widget<", `href="/apps"`, ">Reset to automatic<", `popovertarget="presets"`, ">Lock layout<"} {
		if !strings.Contains(bar, want) {
			t.Errorf("the edit bar lacks %s", want)
		}
	}
	if strings.Contains(edit, `name="size"`) {
		t.Error("the fixed sizes are gone")
	}
	if c, _, loc := h.get("/widgets"); c != 303 || loc != "/?edit=1" {
		t.Errorf("/widgets: %d %s", c, loc)
	}
}

// A board from the 12 column grid keeps its look on the grid of small squares, once, whatever its number of columns was.
func TestOldGridIsScaledToSmallSquares(t *testing.T) {
	for cols, want := range map[string]Place{"": {8, 4, 12, 8}, "24": {4, 4, 6, 8}, "10": {10, 4, 14, 8}} {
		h := newHarness(t)
		h.signedIn()
		h.st.SetSetting("board_v", "3")
		h.st.SetSetting("board_cols", cols)
		h.st.SetSetting("widgets", `[{"id":1,"type":"clock"}]`)
		h.st.SetSetting("board_layout", `{"w1":{"X":2,"Y":1,"W":3,"H":2}}`)
		h.st.SetSetting("board_before", `{"Widgets":[{"id":1,"type":"note"}],"Places":{"w1":{"X":2,"Y":1,"W":3,"H":2}}}`)
		h.srv.loadWidgets()
		h.srv.loadWidgets()
		if p := h.srv.savedPlaces()["w1"]; p != want {
			t.Errorf("%q columns: %+v, want %+v", cols, p, want)
		}
		if _, pl, _ := h.srv.boardBefore(); pl["w1"] != want {
			t.Errorf("%q columns, the earlier board: %+v", cols, pl["w1"])
		}
		// a layout file from before, imported later, does not scale the earlier board a second time
		h.st.SetSetting("board_v", "3")
		h.srv.loadWidgets()
		if _, pl, _ := h.srv.boardBefore(); pl["w1"] != want {
			t.Errorf("%q columns, scaled twice: %+v", cols, pl["w1"])
		}
	}
}

// What is saved in edit mode is what the Overview shows on a computer; until then, and after a reset, it arranges itself.
func TestSavedPlacesAreShownExactly(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	if _, body, _ := h.get("/"); !strings.Contains(body, `class="board fit"`) {
		t.Fatal("a new board arranges itself")
	}
	lay, _ := json.Marshal(map[string]Place{"w1": {X: 5, Y: 2, W: 7, H: 3}, "w2": {X: 30, Y: 0, W: 18, H: 60}})
	h.post("/board/layout", url.Values{"csrf": {tok}, "layout": {string(lay)}})
	_, body, _ := h.get("/")
	if !strings.Contains(body, `class="board fit exact"`) {
		t.Error("a saved board is shown as it was saved")
	}
	_, css, _ := h.get("/board.css")
	if !strings.Contains(css, `.board>[data-i="w1"]{--rh:3;grid-column:6/span 7;grid-row:3/span 3}`) || !strings.Contains(css, "(max-width:999px)") {
		t.Errorf("exact places, and the board that arranges itself only on a narrow window:\n%s", css)
	}
	h.post("/board/layout", url.Values{"csrf": {tok}, "reset": {"1"}})
	if _, body, _ = h.get("/"); strings.Contains(body, "exact") {
		t.Error("Reset to automatic")
	}
}

func TestRemovingAWidgetClosesTheEmptyRows(t *testing.T) {
	got := closeRows(map[string]Place{"w1": {0, 0, 20, 8}, "w3": {0, 20, 48, 5}, "w4": {30, 4, 10, 8}}, Place{20, 0, 20, 20})
	want := map[string]Place{"w1": {0, 0, 20, 8}, "w3": {0, 12, 48, 5}, "w4": {30, 4, 10, 8}}
	for k, p := range want {
		if got[k] != p {
			t.Errorf("%s: %+v, want %+v", k, got[k], p)
		}
	}
}

// Several Apps widgets, each with its own groups. A group is in one of them only; the first without a choice has the rest.
func TestAppsWidgetsShowTheirOwnGroups(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	add := func(name, group string) {
		h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {name}, "url_new": {"http://10.0.0.1"}, "group_new": {group}})
	}
	add("Router", "System")
	add("Films", "Media")
	add("Loose", "")
	h.st.SetSetting("widgets", `[{"id":1,"type":"apps"}]`)
	h.st.SetSetting("board_layout", "{}")
	h.st.SetSetting(settingLastWidget, "1")
	post := func(path string, v url.Values) string {
		v.Set("csrf", tok)
		c, _, loc := h.post(path, v)
		if c != 303 {
			t.Fatalf("%s: %d", path, c)
		}
		return loc
	}
	if loc := post("/board/add", url.Values{"type": {"apps"}}); loc != "/?edit=1&new=w2" {
		t.Errorf("after adding: %s", loc)
	}
	show := func(id string) string {
		_, body, _ := h.get("/")
		return plain(between(body, `data-i="`+id+`"`, "</article>"))
	}
	if got := show("w2"); !strings.Contains(got, "No group to show here") {
		t.Errorf("a second one without a choice says what to do: %s", got)
	}
	post("/board/widget/2", url.Values{"common_2": {"1"}, "hdr_2": {"1"}, "title_2": {"Mine"}, "grp_2": {"System", ""}, "grpnew_2": {"Work"}})
	one, two := show("w1"), show("w2")
	if !strings.Contains(one, "Films") || strings.Contains(one, "Router") || strings.Contains(one, "Loose") {
		t.Errorf("the first has the rest: %s", one)
	}
	for _, w := range []string{"Router", "Loose", "Work"} {
		if !strings.Contains(two, w) {
			t.Errorf("the second lacks %s: %s", w, two)
		}
	}
	// ticking a group in another widget takes it over
	post("/board/widget/1", url.Values{"common_1": {"1"}, "hdr_1": {"1"}, "grp_1": {"System", "Media"}})
	if one, two = show("w1"), show("w2"); !strings.Contains(one, "Router") || strings.Contains(two, "Router") || !strings.Contains(two, "Loose") {
		t.Errorf("taken over: %s / %s", one, two)
	}
	// a copy does not show the same groups twice, and settings survive an export
	post("/board/widget/2/duplicate", url.Values{})
	if got := show("w3"); strings.Contains(got, "Loose") {
		t.Errorf("a copy repeats the tiles: %s", got)
	}
	_, exported, _ := h.get("/board/export")
	if c, _ := h.multipart("/board/import", map[string]string{"csrf": tok}, map[string][]byte{"layout": []byte(exported)}); c != 303 {
		t.Fatalf("import: %d", c)
	}
	if got := show("w2"); !strings.Contains(got, "Work") || !strings.Contains(got, "Loose") {
		t.Errorf("after an import: %s", got)
	}
}

func TestListWidgetsSortAndFilter(t *testing.T) {
	res := []ctrRow{{Name: "b", Status: "running", CPU: 1, Mem: 9}, {Name: "A", Status: "exited", CPU: 0, Mem: 0}, {Name: "c", Status: "running", CPU: 5, Mem: 2}}
	for _, c := range []struct{ sort, show, want string }{
		{"", "", "b A c"}, {"name", "", "A b c"}, {"cpu", "", "c b A"}, {"mem", "", "b c A"}, {"status", "", "A b c"}, {"cpu", "running", "c b"}, {"name", "stopped", "A"},
	} {
		var got []string
		for _, r := range arrangeRows(append([]ctrRow{}, res...), map[string]string{"sort": c.sort, "show": c.show}) {
			got = append(got, r.Name)
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("sort %q show %q: %v, want %s", c.sort, c.show, got, c.want)
		}
	}
	h := newHarness(t)
	tok := h.signedIn()
	h.st.SetSetting("widgets", `[{"id":1,"type":"containers"},{"id":2,"type":"clock"}]`)
	_, body, _ := h.get("/?edit=1")
	if !strings.Contains(body, `name="sort_1"`) || !strings.Contains(body, `name="show_1"`) || strings.Contains(body, `name="sort_2"`) {
		t.Error("only a list can be sorted and filtered")
	}
	h.post("/board/widget/1", url.Values{"csrf": {tok}, "common_1": {"1"}, "sort_1": {"cpu"}, "show_1": {"nonsense"}})
	if o := h.srv.loadWidgets()[0].Opt; o["sort"] != "cpu" || o["show"] != "" {
		t.Errorf("saved %v", o)
	}
}
