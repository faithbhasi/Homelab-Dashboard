package web

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/faithbhasi/homelab-dashboard/internal/jobs"
)

func between(s, a, b string) string {
	_, s, _ = strings.Cut(s, a)
	s, _, _ = strings.Cut(s, b)
	return s
}

func plain(s string) string {
	return strings.Join(strings.Fields(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(s, " ")), " ")
}

func TestOverviewOrderAndTableLast(t *testing.T) {
	h, _, _ := homelab(t)
	_, body, _ := h.get("/")
	at := -1
	for _, w := range []string{"wg-health", "wg-attention", "wg-apps", "wg-history", "wg-syslist"} {
		i := strings.Index(body, w)
		if i <= at {
			t.Fatalf("%s is missing or out of order", w)
		}
		at = i
	}
	if strings.Contains(body, "wg-check") || !strings.Contains(between(body, `id="pageact"`, "<main"), `action="/scan"`) {
		t.Error("Check for updates sits in the top bar, not in a widget")
	}
	// whatever is saved, the table of all systems stays at the bottom
	b := h.srv.board()
	places := map[string]Place{}
	for i, it := range h.srv.layoutItems(b) {
		places[it.Key] = Place{0, 100 - i*12, 12, 4}
	}
	h.srv.savePlaces(places)
	its := h.srv.layoutItems(b)
	if last := its[len(its)-1]; last.Widget.Type != "syslist" {
		t.Errorf("last is %s", last.Widget.Type)
	}
}

// Every host, VM, LXC and container counts, and each is in one part of the ring only.
func TestHealthCountsEverything(t *testing.T) {
	h, _, _ := homelab(t)
	_, body, _ := h.get("/")
	got := plain(between(body, "wg-health", "</article>"))
	// pve and docker (101): not checked for updates or fine; immich waits; db could not be checked and failed; dns is off, which is no problem
	for _, want := range []string{"7 watched", "2 hosts, 1 VM, 1 LXC, 3 containers", "1 update waiting", "1 problem ", "1 off", "1 check failing", "Next scheduled job"} {
		if !strings.Contains(got, want) {
			t.Errorf("health lacks %q: %s", want, got)
		}
	}
	if !strings.Contains(body, `pathLength="7"`) {
		t.Error("the ring is drawn from the same numbers")
	}
}

func TestNextJobIsTheEarliestArmedOne(t *testing.T) {
	h, _, docker := homelab(t)
	add := func(name string, in time.Duration, st jobs.State, paused bool) {
		if err := h.st.SaveJob(&jobs.Job{Name: name, Kind: jobs.KindDocker, TargetID: docker, State: st, Paused: paused, Next: time.Now().Add(in), When: jobs.When{Mode: jobs.ModeWindow}}); err != nil {
			t.Fatal(err)
		}
	}
	add("paused one", time.Minute, jobs.Armed, true)
	add("old one", time.Minute, jobs.Cancelled, false)
	add("later one", 20*24*time.Hour, jobs.Armed, false)
	add("nearest one", 10*24*time.Hour, jobs.Armed, false)
	_, body, _ := h.get("/")
	got := plain(between(body, "Next scheduled job", "</article>"))
	if !strings.HasPrefix(got, "nearest one "+time.Now().Add(10*24*time.Hour).Format("Mon 2 Jan, 15:04")) {
		t.Errorf("next job: %.120s", got)
	}
}

func TestBookmarksLiveOnTheAppsPage(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	if c, _, loc := h.get("/bookmarks"); c != 303 || loc != "/apps" {
		t.Errorf("the old address: %d %s", c, loc)
	}
	// a layout file from before the merge still holds two lists with ids of their own
	f := `{"lighthouse_layout":1,"apps":[{"id":1,"name":"Plex","url":"http://192.0.2.5"}],"bookmarks":[{"id":1,"name":"Docs","url":"https://example.org","group":"Work"}],
		"widgets":[{"id":1,"type":"check"},{"id":2,"type":"bookmarks"},{"id":3,"type":"note","opt":{"text":"mine"}}],"settings":{"board_v":"2"}}`
	if c, body := h.multipart("/board/import", map[string]string{"csrf": tok}, map[string][]byte{"layout": []byte(f)}); c != 303 {
		t.Fatalf("import: %d %.200s", c, body)
	}
	apps := h.srv.loadApps()
	if len(apps) != 2 || apps[0].Name != "Plex" || apps[1].Name != "Docs" || apps[1].Group != "Work" || apps[0].ID == apps[1].ID {
		t.Fatalf("apps after the import: %+v", apps)
	}
	if ty := types(h.srv.loadWidgets()); strings.Contains(ty, "check") || strings.Contains(ty, "bookmarks") || !strings.Contains(ty, "note") || strings.Count(ty, "apps") != 1 {
		t.Errorf("widgets after the import: %s", ty)
	}
	_, body, _ := h.get("/")
	for _, want := range []string{"Apps and bookmarks", ">Work</h3>", `href="https://example.org" target="_blank" rel="noopener noreferrer"`} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
}

// The new order replaces a saved board once. What the person added stays, and the old board can be put back.
func TestOldBoardMovesToTheNewOrderAndCanBePutBack(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	h.st.SetSetting("board_v", "2")
	h.st.SetSetting("board_syslist", "1")
	h.st.SetSetting("widgets", `[{"id":1,"type":"note","opt":{"text":"mine"}},{"id":2,"type":"health"},{"id":3,"type":"check"},{"id":4,"type":"bookmarks"},{"id":5,"type":"syslist"},{"id":6,"type":"attention","opt":{"sys":"7"}},{"id":7,"type":"history","title":"Nights"}]`)
	h.st.SetSetting("board_layout", `{"w1":{"x":2,"y":0,"w":4,"h":2},"w2":{"x":0,"y":2,"w":12,"h":2}}`)
	if got := types(h.srv.loadWidgets()); got != "health attention apps history note attention syslist" {
		t.Fatalf("new board: %s", got)
	}
	for _, w := range h.srv.loadWidgets() {
		if (w.Type == "note" && w.Opt["text"] != "mine") || (w.Type == "history" && w.Title != "Nights") {
			t.Errorf("settings of a widget were lost: %+v", w)
		}
	}
	h.srv.saveWidgets([]Widget{{ID: 1, Type: "clock"}})
	if got := types(h.srv.loadWidgets()); got != "clock" {
		t.Fatalf("it must run once: %s", got)
	}
	if _, body, _ := h.get("/?edit=1"); !strings.Contains(body, `value="before"`) {
		t.Error("the board from before the update is not offered")
	}
	h.post("/board/preset", url.Values{"csrf": {tok}, "preset": {"before"}})
	if got := types(h.srv.loadWidgets()); got != "note health apps syslist attention history" {
		t.Errorf("put back: %s", got)
	}
	if p := h.srv.savedPlaces()["w1"]; p != (Place{2, 0, 4, 2}) {
		t.Errorf("place of the note: %+v", p)
	}
	fresh := newHarness(t)
	fresh.signedIn()
	if _, body, _ := fresh.get("/?edit=1"); strings.Contains(body, `value="before"`) {
		t.Error("a new installation has no earlier board")
	}
}

func TestCustomiseHasThreeItemsAndTheRestMoved(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	_, body, _ := h.get("/")
	menu := between(body, `id="editmenu"`, "</div>")
	if got := plain(menu[strings.Index(menu, ">")+1:]); got != "Edit layout Apps and bookmarks Widgets" {
		t.Errorf("Customise: %s", got)
	}
	for from, to := range map[string]string{"/board": "/settings/appearance", "/arrange": "/systems"} {
		if c, _, loc := h.get(from); c != 303 || loc != to {
			t.Errorf("%s: %d %s", from, c, loc)
		}
	}
	if _, body, _ = h.get("/settings/appearance?s=advanced"); !strings.Contains(body, `name="css"`) || !strings.Contains(body, `aria-label="Settings"`) || strings.Contains(body, "/board/import") {
		t.Error("custom CSS is in Settings, Appearance, Advanced")
	}
	if _, body, _ = h.get("/settings/backup"); !strings.Contains(body, `href="/board/export"`) || !strings.Contains(body, `action="/board/import"`) {
		t.Error("export and import are in Settings, Backup")
	}
	if c, body := h.multipart("/board/import", map[string]string{"csrf": h.csrf("/apps")}, map[string][]byte{"layout": []byte("{}")}); c != 400 || !strings.Contains(body, "Nothing was imported") {
		t.Errorf("a bad file: %d", c)
	}
}

// Nothing can hide a system any more, so one hidden by an older version is back.
func TestNoSystemStaysHidden(t *testing.T) {
	h, _, docker := homelab(t)
	tg, _ := h.st.Target(docker)
	tg.Config["tile_hide"] = "1"
	h.st.UpdateTarget(docker, tg.Name, tg.Config)
	_, body, _ := h.get("/")
	if !strings.Contains(between(body, `id="jump"`, `id="keys"`), "Docker-VM") || !strings.Contains(between(body, "wg-history", "</article>"), "Docker-VM") || !strings.Contains(between(body, "wg-health", "</article>"), "2 hosts") {
		t.Error("the system is still hidden somewhere")
	}
}

func TestSystemHasItsOwnRefreshInterval(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	v := url.Values{"csrf": {tok}, "kind": {"docker"}, "name": {"Alpha"}, "url": {"http://x:2375"}, "action": {"save"}, "every_n": {"15"}, "every_unit": {"minutes"}}
	h.post("/systems/new", v)
	if _, body, _ := h.get("/systems/1/details"); !strings.Contains(body, "every 15 minutes") {
		t.Fatal("own interval not used")
	}
	if _, body, _ := h.get("/systems/1"); !strings.Contains(body, `name="every_n" inputmode="numeric" size="4" value="15"`) {
		t.Error("the form does not show it")
	}
	v.Set("every_n", "1")
	if c, _, _ := h.post("/systems/1", v); c != 400 {
		t.Errorf("1 minute accepted: %d", c)
	}
	v.Set("every_n", "")
	h.post("/systems/1", v)
	if tg, _ := h.st.Target(1); tg.Config["poll_every"] != "" {
		t.Error("an empty box goes back to the general interval")
	}
}

// A tile says what the systems table says about the same container.
func TestTileCardShowsItsSystem(t *testing.T) {
	h, _, docker := homelab(t)
	h.srv.saveApps([]App{{ID: 1, Name: "Photos", URL: "http://192.0.2.50:1", System: docker, Container: "immich"}, {ID: 2, Name: "Docs", URL: "https://example.org"}})
	_, body, _ := h.get("/")
	tile := between(body, `data-id="1"`, `data-id="2"`)
	for _, want := range []string{"Status Running", "CPU 5%", "Updates 1 available", "Last checked", "Last patched", "Host Docker-VM"} {
		if !strings.Contains(plain(tile), want) {
			t.Errorf("card lacks %q: %s", want, plain(tile))
		}
	}
	if !strings.Contains(tile, `class="dot warn"`) {
		t.Error("the dot follows the container")
	}
	if doc := between(body, `data-id="2"`, "</section>"); strings.Contains(plain(doc), "CPU") || !strings.Contains(plain(doc), "example.org") {
		t.Errorf("a plain link shows its address: %s", plain(doc))
	}
}

func TestFilteredTilesCannotBeRearranged(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	h.srv.saveApps([]App{{ID: 1, Name: "Plex", URL: "http://x"}, {ID: 2, Name: "Docs", URL: "http://y"}})
	if _, body, _ := h.get("/"); !strings.Contains(body, "data-rearrange") || !strings.Contains(body, "/static/apptiles.js") {
		t.Error("tiles can be dragged on the Overview itself")
	}
	if _, body, _ := h.get("/?q=plex"); strings.Contains(body, "data-rearrange") {
		t.Error("the order of a filtered list says nothing about the hidden tiles")
	}
}

func TestExportHasOneListOfApps(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	h.srv.saveApps([]App{{ID: 1, Name: "Plex", URL: "http://x"}})
	_, body, _ := h.get("/board/export")
	var m map[string]json.RawMessage
	json.Unmarshal([]byte(body), &m)
	if m["apps"] == nil || m["bookmarks"] != nil {
		t.Errorf("export keys: %v", m)
	}
}

// The jump menu and the old /history address lead to a place on the Overview, so that place must be there.
func TestOverviewHasTheAnchorsOtherPagesLinkTo(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.st.CreateTarget("NAS", "truenas", map[string]string{"host": "192.0.2.2"})
	_, body, _ := h.get("/")
	for _, id := range []string{"attention", "history"} {
		if n := strings.Count(body, `id="`+id+`"`); n != 1 {
			t.Errorf("the Overview has %d places called %q, want 1", n, id)
		}
	}
}
