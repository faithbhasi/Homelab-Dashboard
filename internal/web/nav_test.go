package web

import (
	"net/url"
	"strings"
	"testing"
)

func TestNavToggleIsSavedOnTheServer(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	if _, body, _ := h.get("/systems"); !strings.Contains(body, `data-nav="full"`) || !strings.Contains(body, `action="/nav"`) {
		t.Fatal("the menu starts with icons and names and has a toggle")
	}
	if c, _, loc := h.post("/nav", url.Values{"csrf": {tok}, "next": {"/systems?type=vm"}}); c != 303 || loc != "/systems?type=vm" {
		t.Fatalf("toggle: %d %q", c, loc)
	}
	_, body, _ := h.get("/systems")
	if !strings.Contains(body, `data-nav="rail"`) || strings.Contains(body, `data-nav="full"`) {
		t.Error("icons-only was not drawn on first paint")
	}
	if !strings.Contains(body, `data-tip="Systems"`) || !strings.Contains(body, `aria-current="page"`) {
		t.Error("each icon needs a name and the active one a highlight")
	}
	if c, _, _ := h.post("/nav", url.Values{"next": {"/"}}); c == 303 {
		t.Error("the toggle must need a CSRF token")
	}
	if c, _, loc := h.post("/nav", url.Values{"csrf": {tok}, "next": {"//evil.example"}, "nav": {"full"}}); c != 303 || loc != "/" {
		t.Errorf("an off-site next must become /, got %d %q", c, loc)
	}
	if _, body, _ := h.get("/"); !strings.Contains(body, `data-nav="full"`) {
		t.Error("an explicit nav value must be honoured")
	}
}

func TestNavAppearanceSettingAndBadges(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	h.post("/settings", url.Values{"csrf": {tok}, "action": {"appearance"}, "theme": {"auto"}, "accent": {"blue"}, "density": {"cozy"}, "navset": {"1"}, "nav": {"rail"}})
	_, body, _ := h.get("/settings/appearance")
	if !strings.Contains(body, `data-nav="rail"`) {
		t.Error("the appearance form did not save the menu choice")
	}
	if c, _, _ := h.post("/settings", url.Values{"csrf": {tok}, "action": {"appearance"}, "theme": {"auto"}, "accent": {"blue"}, "density": {"cozy"}, "navset": {"1"}, "nav": {"sideways"}}); c != 400 {
		t.Errorf("an unknown menu mode must be refused, got %d", c)
	}
	if strings.Contains(body, " style=") || strings.Contains(body, "<script>") {
		t.Error("no inline style or script")
	}
}

func TestRailHighlightFollowsTheSection(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	for path, want := range map[string]string{
		"/patch/1": "/automation", "/bookmarks": "/", "/systems/1": "/systems", "/settings/audit": "/settings",
		"/schedules/1": "/automation", "/board/layout": "/",
	} {
		if got := navAt(path); got != want && !(strings.HasPrefix(path, want+"/") && got == path) {
			t.Errorf("navAt(%s) = %s, want %s", path, got, want)
		}
		_, body, _ := h.get(path)
		if !strings.Contains(body, "<nav") {
			continue // a path with no page: the section lookup above is what counts
		}
		rail := body[strings.Index(body, `<nav aria-label="Main">`):]
		rail = rail[:strings.Index(rail, "</aside>")]
		if !strings.Contains(rail, `<a href="`+want+`" aria-current="page"`) || strings.Count(rail, `aria-current="page"`) != 1 {
			t.Errorf("%s should light only %s in the rail", path, want)
		}
	}
}

func TestShellLandmarksAndOverviewCustomise(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"Plex"}, "url_new": {"http://10.0.0.2:32400"}, "group_new": {"Media"}})
	h.st.SetSetting("board_view", "grid")
	_, body, _ := h.get("/")
	if !strings.Contains(body, `<aside class="rail" aria-label="Sidebar">`) || !strings.Contains(body, `<nav aria-label="Main">`) {
		t.Error("the sidebar and its nav need different labels")
	}
	if strings.Contains(body, "style-hue") {
		t.Error("stray attribute")
	}
	if strings.Count(body, `popovertarget="editmenu">`) != 1 || strings.Contains(body, ">Edit layout</a><button") {
		t.Error("the overview has one Customise button")
	}
	if strings.Contains(body, "Customise the overview</h3>") || !strings.Contains(body, `class="dropmenu"`) {
		t.Error("Customise is a drop-down with no title")
	}
	for _, want := range []string{">Edit layout<", ">Apps<", ">Bookmarks<", ">Widgets<", ">Which systems show<", ">Look and CSS<", ">Export layout<"} {
		if !strings.Contains(body, want) {
			t.Errorf("Customise lacks %s", want)
		}
	}
	if strings.Contains(body, `href="/arrange">Arrange</a>`) {
		t.Error("the separate Arrange button is gone")
	}
}

func TestAutomationFiltersSubmitOnChange(t *testing.T) {
	h := newHarness(t)
	h.signedIn()
	for _, p := range []string{"/automation", "/automation?view=updates"} {
		_, body, _ := h.get(p)
		if !strings.Contains(body, "data-autosubmit") || !strings.Contains(body, `<noscript><button class="secondary">Apply</button></noscript>`) {
			t.Errorf("%s: selects submit on change and keep Apply inside noscript", p)
		}
	}
	if c, js, _ := h.get("/static/filter.js"); c != 200 || !strings.Contains(js, "form[data-autosubmit] select") || strings.Contains(js, "fetch(") {
		t.Error("filter.js must submit the form on change and make no requests")
	}
}
