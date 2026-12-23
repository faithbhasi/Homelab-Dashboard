package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestAppLauncher(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer up.Close()
	h := newHarness(t)
	tok := h.signedIn()
	h.post("/systems/new", url.Values{"csrf": {tok}, "kind": {"docker"}, "name": {"Alpha"}, "url": {"http://x:2375"}, "action": {"save"}})
	add := func(name, addr string) int {
		code, _, _ := h.post("/apps", url.Values{"csrf": {tok}, "act": {"save"}, "name_new": {name}, "url_new": {addr}, "icon_new": {"🎬"}, "sys_new": {"1"}, "check_new": {"1"}})
		return code
	}
	if code := add("Evil", "javascript:alert(1)"); code != 400 {
		t.Fatalf("javascript: link accepted, %d", code)
	}
	if code := add("Plex", up.URL); code != 303 {
		t.Fatalf("add app: %d", code)
	}
	add("Dead", "http://127.0.0.1:1")
	_, body, _ := h.get("/")
	for _, want := range []string{`href="` + up.URL + `"`, `rel="noopener noreferrer"`, `class="st up"`, `class="st down"`, "Plex", "🎬"} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
	if !strings.Contains(body, "Patch") {
		t.Errorf("linked system with pending updates should offer Patch")
	}
	_, body, _ = h.get("/?q=ple")
	if strings.Contains(body, ">Dead<") || !strings.Contains(body, ">Plex<") {
		t.Errorf("search should filter tiles")
	}
	h.post("/apps", url.Values{"csrf": {tok}, "act": {"delete:1"}, "name_2": {"Dead"}, "url_2": {"http://127.0.0.1:1"}, "name_1": {"Plex"}, "url_1": {up.URL}})
	if _, body, _ = h.get("/"); strings.Contains(body, ">Plex<") {
		t.Errorf("app not removed")
	}
}

func TestWidgets(t *testing.T) {
	wx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"current":{"temperature_2m":8.5,"weather_code":61},"daily":{"temperature_2m_max":[12.3],"temperature_2m_min":[8.4]}}`)
	}))
	defer wx.Close()
	old := weatherBase
	weatherBase = wx.URL
	defer func() { weatherBase = old }()
	h := newHarness(t)
	tok := h.signedIn()
	post := func(v url.Values) int {
		v.Set("csrf", tok)
		v.Set("act", "save")
		c, _, _ := h.post("/widgets", v)
		return c
	}
	if post(url.Values{"type_new": {"clock"}, "tz_new": {"Not/AZone"}}) != 400 {
		t.Fatal("bad time zone accepted")
	}
	if post(url.Values{"type_new": {"weather"}, "lat_new": {"999"}, "lon_new": {"0"}}) != 400 {
		t.Fatal("bad latitude accepted")
	}
	post(url.Values{"type_new": {"clock"}, "tz_new": {"Europe/London"}})
	post(url.Values{"type_new": {"weather"}, "lat_new": {"51.5"}, "lon_new": {"-0.12"}, "place_new": {"Home"}})
	post(url.Values{"type_new": {"note"}, "text_new": {"<b>hi</b>"}})
	post(url.Values{"type_new": {"history"}, "title_new": {"Check history"}})
	_, body, _ := h.get("/")
	for _, want := range []string{"Check history", "Europe/London", "9°C", "Rain", "&lt;b&gt;hi&lt;/b&gt;", `http-equiv="refresh" content="60;url=`} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
	_, edit, _ := h.get("/?edit=1")
	for _, want := range []string{`href="/widgets"`, `href="/apps"`, `href="/board"`} {
		if !strings.Contains(edit, want) {
			t.Errorf("edit mode lacks %q", want)
		}
	}
	if strings.Contains(body, `<a href="/apps"><svg`) || strings.Contains(body, `<a href="/widgets"><svg`) || strings.Contains(body, `<a href="/board"><svg`) {
		t.Errorf("apps, widgets and board should not be in the sidebar")
	}
	_, wpage, _ := h.get("/widgets")
	if !strings.Contains(wpage, `href="/" aria-current="page"`) {
		t.Errorf("overview should stay lit on the widgets page")
	}
	if code, _, _ := h.get("/widgets"); code != 200 {
		t.Fatalf("widgets page %d", code)
	}
}
