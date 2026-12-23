package web

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var tileRe = regexp.MustCompile(`data-i="([aw]\d+)" data-x="(\d+)" data-y="(\d+)" data-w="(\d+)" data-h="(\d+)"`)

// placesOnPage reads the places the edit page puts on each tile.
func placesOnPage(t *testing.T, body string) map[string]Place {
	t.Helper()
	out := map[string]Place{}
	for _, m := range tileRe.FindAllStringSubmatch(body, -1) {
		n := func(s string) int { v, _ := strconv.Atoi(s); return v }
		out[m[1]] = Place{X: n(m[2]), Y: n(m[3]), W: n(m[4]), H: n(m[5])}
	}
	return out
}

func overlaps(ps map[string]Place) (string, string, bool) {
	for a, pa := range ps {
		for b, pb := range ps {
			if a < b && pa.hit(pb) {
				return a, b, true
			}
		}
	}
	return "", "", false
}

// TestCustomiseMoveResizeAddRemoveSurviveReload does what a person does in Customise: moves and resizes
// tiles and saves, adds and removes widgets and changes a widget's size, reloading after each step.
func TestCustomiseMoveResizeAddRemoveSurviveReload(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	_, body, _ := h.get("/?edit=1")
	before := placesOnPage(t, body)
	if len(before) < 3 {
		t.Fatalf("expected the default widgets on the edit page, got %v", before)
	}
	// move one widget to the bottom and resize another, then save the way board.js does
	moved, resized := "", ""
	for k := range before {
		if k == "w5" { // the table of all systems stays at the bottom
			continue
		}
		if moved == "" {
			moved = k
		} else if resized == "" {
			resized = k
		}
	}
	want := map[string]Place{}
	for k, p := range before {
		want[k] = p
	}
	want[moved] = Place{X: 0, Y: 40, W: 4, H: 2}
	want[resized] = Place{X: 6, Y: 30, W: 3, H: 3}
	lay, _ := json.Marshal(want)
	if code, _, _ := h.post("/board/layout", url.Values{"csrf": {tok}, "layout": {string(lay)}}); code != 303 {
		t.Fatalf("save layout: %d", code)
	}
	_, body, _ = h.get("/?edit=1")
	got := placesOnPage(t, body)
	for _, k := range []string{moved, resized} {
		if got[k] != want[k] {
			t.Errorf("%s after reload = %+v, want %+v", k, got[k], want[k])
		}
	}
	if a, b, bad := overlaps(got); bad {
		t.Errorf("%s and %s overlap after reload: %v", a, b, got)
	}
	// the plain overview shows the same places
	_, plain, _ := h.get("/")
	if pp := placesOnPage(t, plain); pp[moved] != want[moved] {
		t.Errorf("overview shows %+v for %s, want %+v", pp[moved], moved, want[moved])
	}

	// add a widget: everything already placed stays put and the new one does not cover anything
	h.post("/board/add", url.Values{"csrf": {tok}, "type": {"note"}})
	_, body, _ = h.get("/?edit=1")
	after := placesOnPage(t, body)
	if len(after) != len(got)+1 {
		t.Fatalf("add: %d tiles, want %d", len(after), len(got)+1)
	}
	for k, p := range got {
		if after[k] != p {
			t.Errorf("adding a widget moved %s from %+v to %+v", k, p, after[k])
		}
	}
	if a, b, bad := overlaps(after); bad {
		t.Errorf("after add, %s and %s overlap", a, b)
	}

	// remove the one that was just moved: the others stay where they were
	id := strings.TrimPrefix(moved, "w")
	h.post("/board/widget/"+id+"/remove", url.Values{"csrf": {tok}})
	_, body, _ = h.get("/?edit=1")
	gone := placesOnPage(t, body)
	if _, still := gone[moved]; still {
		t.Errorf("%s is still on the board after remove", moved)
	}
	for k, p := range after {
		if k != moved && gone[k] != p && k != "w5" { // w5 is the table of all systems, which follows the rest
			t.Errorf("removing %s moved %s from %+v to %+v", moved, k, p, gone[k])
		}
	}
}

// TestUnsavedMovesRideAlongWithOtherEdits: board.js adds the moves that were not saved yet to the form of
// whatever is pressed next (add, remove, widget settings, lock), and the server keeps them.
func TestUnsavedMovesRideAlongWithOtherEdits(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	_, body, _ := h.get("/?edit=1")
	before := placesOnPage(t, body)
	const key, other = "w1", "2" // not w5: the table of all systems always follows the rest
	moved := map[string]Place{}
	for k, p := range before {
		moved[k] = p
	}
	moved[key] = Place{X: 0, Y: 60, W: 5, H: 2}
	lay, _ := json.Marshal(moved)
	post := func(path string, v url.Values) {
		t.Helper()
		v.Set("csrf", tok)
		v.Set("layout", string(lay))
		if code, _, _ := h.post(path, v); code != 303 {
			t.Fatalf("%s: %d", path, code)
		}
	}
	check := func(step string) {
		t.Helper()
		_, body, _ := h.get("/?edit=1")
		if got := placesOnPage(t, body)[key]; got != moved[key] {
			t.Errorf("%s: %s is at %+v, want the unsaved move %+v", step, key, got, moved[key])
		}
	}
	post("/board/add", url.Values{"type": {"note"}})
	check("add")
	post("/board/lock", url.Values{"next": {"/?edit=1"}})
	check("lock")
	post("/board/lock", url.Values{"next": {"/?edit=1"}}) // unlock again
	post("/board/widget/"+other+"/remove", url.Values{})
	check("remove")
}

// A widget saved (or resized) shorter than its content needs is made tall enough, so figures never spill
// out of the box onto the row below.
func TestWidgetsKeepTheirMinimumHeight(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	_, body, _ := h.get("/?edit=1")
	before := placesOnPage(t, body)
	if !strings.Contains(body, `data-minh="2"`) {
		t.Fatalf("widgets should tell board.js their minimum height")
	}
	short := map[string]Place{}
	for k, p := range before {
		p.H = 1
		short[k] = p
	}
	lay, _ := json.Marshal(short)
	if code, _, _ := h.post("/board/layout", url.Values{"csrf": {tok}, "layout": {string(lay)}}); code != 303 {
		t.Fatalf("save: %d", code)
	}
	_, body, _ = h.get("/?edit=1")
	for _, m := range regexp.MustCompile(`class="card wg wg-(\w+)" data-i="(w\d+)" data-x="\d+" data-y="\d+" data-w="\d+" data-h="(\d+)" data-minh="(\d+)"`).FindAllStringSubmatch(body, -1) {
		if m[3] < m[4] {
			t.Errorf("%s is %s rows tall, needs %s", m[1], m[3], m[4])
		}
	}
	if a, b, bad := overlaps(placesOnPage(t, body)); bad {
		t.Errorf("%s and %s overlap after the heights were raised", a, b)
	}
}
