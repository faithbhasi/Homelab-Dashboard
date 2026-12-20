package web

import (
	"net/url"
	"strings"
	"testing"
)

func TestGroupedOverviewBookmarksAndFilter(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"Plex"}, "sub_new": {"Media server"}, "url_new": {"http://10.0.0.2:32400"}, "group_new": {"Media"}})
	h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"AdGuard"}, "url_new": {"http://10.0.0.3"}})
	h.post("/bookmarks", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"Proxmox docs"}, "url_new": {"https://pve.proxmox.com/wiki"}, "group_new": {"Docs"}})
	if c, _, _ := h.post("/bookmarks", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"Bad"}, "url_new": {"javascript:alert(1)"}}); c != 400 {
		t.Fatalf("a javascript: bookmark must be refused, got %d", c)
	}
	// per-group columns and tile size are saved with the board settings
	form := url.Values{"csrf": {tok}, "title": {"Lighthouse"}, "cols": {"12"}, "mcols": {"3"}, "opacity": {"100"}, "bg_attach": {"fixed"}, "bg_size": {"cover"}, "bg_repeat": {"no-repeat"},
		"primary_default": {"1"}, "secondary_default": {"1"}, "view": {"groups"}, "gname_0": {"Media"}, "gcols_0": {"3"}, "gsize_0": {"l"}, "gname_1": {"Apps"}, "gcols_1": {"0"}, "gsize_1": {"s"},
		"css": {".app{outline:1px solid red}\n@import url(http://evil.example/x.css);"}}
	if c, body := h.multipart("/board", map[string]string{"csrf": tok, "title": "Lighthouse", "cols": "12", "mcols": "3", "opacity": "100", "bg_attach": "fixed", "bg_size": "cover", "bg_repeat": "no-repeat",
		"primary_default": "1", "secondary_default": "1", "view": "groups", "gname_0": "Media", "gcols_0": "3", "gsize_0": "l", "gname_1": "Apps", "gcols_1": "0", "gsize_1": "s",
		"css": form.Get("css")}, nil); c != 303 && c != 200 {
		t.Fatalf("board save: %d %.200s", c, body)
	}
	_, body, _ := h.get("/")
	for _, want := range []string{`<h3 class="group">Media</h3>`, `class="agrid c3 zl"`, `class="agrid zs"`, "Media server", "Proxmox docs", `<script src="/static/filter.js"`, `id="appfilter"`} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
	_, css, _ := h.get("/board.css")
	if !strings.Contains(css, "outline:1px solid red") || strings.Contains(css, "@import") || strings.Contains(css, "evil.example") {
		t.Errorf("custom CSS wrong:\n%s", css)
	}
	if c, js, _ := h.get("/static/filter.js"); c != 200 || strings.Contains(js, "fetch(") || strings.Contains(js, "XMLHttpRequest") {
		t.Errorf("filter.js: %d", c)
	}
}

func TestLayoutExportImport(t *testing.T) {
	h := newHarness(t)
	tok := h.signedIn()
	h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"Plex"}, "url_new": {"http://10.0.0.2:32400"}, "group_new": {"Media"}})
	h.post("/bookmarks", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {"Docs"}, "url_new": {"https://example.org"}})
	h.post("/widgets", url.Values{"csrf": {tok}, "act": {"save"}, "type_new": {"note"}, "title_new": {"Hi"}, "text_new": {"hello"}})
	h.st.SetSetting("ui_accent", "teal")
	nWidgets := len(h.srv.loadWidgets())
	c, exported, _ := h.get("/board/export")
	if c != 200 || !strings.Contains(exported, `"Plex"`) || !strings.Contains(exported, `"ui_accent": "teal"`) || strings.Contains(exported, "master") {
		t.Fatalf("export: %d\n%s", c, exported)
	}
	// wipe, then bring it back
	h.st.SetSetting("apps", "[]")
	h.st.SetSetting("ui_accent", "pink")
	if c, body := h.multipart("/board/import", map[string]string{"csrf": tok}, map[string][]byte{"layout": []byte(exported)}); c != 303 {
		t.Fatalf("import: %d %.300s", c, body)
	}
	if len(h.srv.loadApps()) != 1 || h.st.Setting("ui_accent", "") != "teal" || len(h.srv.loadBookmarks()) != 1 || len(h.srv.loadWidgets()) != nWidgets {
		t.Fatal("import did not restore the layout")
	}
	// a bad file changes nothing
	bad := strings.Replace(exported, `"ui_accent": "teal"`, `"ui_accent": "x\" onload=\"y"`, 1)
	if c, _ := h.multipart("/board/import", map[string]string{"csrf": tok}, map[string][]byte{"layout": []byte(bad)}); c != 400 {
		t.Fatalf("a bad accent must be refused, got %d", c)
	}
	evil := strings.Replace(exported, `"http://10.0.0.2:32400"`, `"javascript:alert(1)"`, 1)
	if c, _ := h.multipart("/board/import", map[string]string{"csrf": tok}, map[string][]byte{"layout": []byte(evil)}); c != 400 {
		t.Fatalf("a javascript: app must be refused, got %d", c)
	}
	if c, _ := h.multipart("/board/import", map[string]string{"csrf": tok}, map[string][]byte{"layout": []byte(`{"hello":1}`)}); c != 400 {
		t.Fatalf("a foreign file must be refused, got %d", c)
	}
	if h.st.Setting("ui_accent", "") != "teal" || len(h.srv.loadApps()) != 1 {
		t.Fatal("a refused import changed something")
	}
	// no session, no export
	anon := newHarness(t)
	if c, _, _ := anon.get("/board/export"); c == 200 {
		t.Fatal("export must need a session")
	}
}
