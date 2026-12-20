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
	if c, _, loc := h.post("/nav", url.Values{"csrf": {tok}, "next": {"/systems?q=a"}}); c != 303 || loc != "/systems?q=a" {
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
	h.post("/settings", url.Values{"csrf": {tok}, "action": {"appearance"}, "theme": {"auto"}, "accent": {"blue"}, "density": {"cozy"}, "navset": {"1"}, "nav": {"rail"}, "navhover": {"1"}})
	_, body, _ := h.get("/settings/appearance")
	if !strings.Contains(body, `data-nav="rail"`) || !strings.Contains(body, `data-navhover="1"`) {
		t.Error("the appearance form did not save the menu choice")
	}
	if c, _, _ := h.post("/settings", url.Values{"csrf": {tok}, "action": {"appearance"}, "theme": {"auto"}, "accent": {"blue"}, "density": {"cozy"}, "navset": {"1"}, "nav": {"sideways"}}); c != 400 {
		t.Errorf("an unknown menu mode must be refused, got %d", c)
	}
	if strings.Contains(body, " style=") || strings.Contains(body, "<script>") {
		t.Error("no inline style or script")
	}
}
