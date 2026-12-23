package web

import (
	"strings"
	"testing"
)

// Pages that are only a form open in a popup over the page you are on. Without JavaScript they stay pages
// that work on their own, so the server keeps rendering each one in full and loads one script that does the rest.
func TestPopupScriptAndPagesStillWork(t *testing.T) {
	h, _ := listHarness(t)
	for _, p := range []string{"/", "/systems", "/automation"} {
		_, body, _ := h.get(p)
		if !strings.Contains(body, "/static/popup.js") {
			t.Errorf("%s does not load the popup script", p)
		}
	}
	for _, p := range []string{"/apps", "/bookmarks", "/widgets", "/automation/new", "/systems/new?kind=linux"} {
		code, body, _ := h.get(p)
		if code != 200 || !strings.Contains(body, "<main") || !strings.Contains(body, "<form") {
			t.Errorf("%s is no longer a page that works on its own (%d)", p, code)
		}
	}
	_, js, _ := h.get("/static/popup.js")
	for _, re := range []string{"automation\\/new", "systems\\/new", "apps", "bookmarks", "widgets"} {
		if !strings.Contains(js, re) {
			t.Errorf("popup.js does not open %s", re)
		}
	}
}
